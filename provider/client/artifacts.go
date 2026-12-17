package client

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
)

// artifactsPrefix is the MLflow proxied-artifact REST route, available when the
// server serves artifacts (the default; off with --no-serve-artifacts). It is
// distinct from the /api/2.0/mlflow prefix used by Do.
const artifactsPrefix = "/api/2.0/mlflow-artifacts/artifacts"

// maxErrorBody bounds how much of a failed response is read into an error.
const maxErrorBody = 64 << 10

// ArtifactFile is one entry returned by the artifact-proxy listing. Path is
// relative to the directory that was listed, as MLflow returns it.
type ArtifactFile struct {
	Path     string `json:"path"`
	IsDir    bool   `json:"is_dir"`
	FileSize int64  `json:"file_size"`
}

// transferClient is the HTTP client for artifact bodies. It shares the API
// client's transport (TLS settings, connection pool) but has no overall timeout:
// a model file can take far longer than an API call to move, and the request
// context still bounds it.
func (c *Client) transferClient() *http.Client {
	return &http.Client{Transport: c.httpClient.Transport}
}

// artifactRequest builds an authenticated request to the artifact proxy. size is
// the body length when known, or -1.
func (c *Client) artifactRequest(
	ctx context.Context, method, path string, query url.Values, body io.Reader, size int64,
) (*http.Request, error) {
	endpoint := c.baseURL + artifactsPrefix
	if path != "" {
		endpoint += "/" + (&url.URL{Path: path}).EscapedPath()
	}
	if len(query) > 0 {
		endpoint += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return nil, err
	}
	if body != nil && size >= 0 {
		req.ContentLength = size
	}
	c.prepare(req)
	return req, nil
}

func artifactError(resp *http.Response) error {
	data, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
	return parseAPIError(resp.StatusCode, data)
}

// ListArtifactsProxy lists the immediate children of dir through the proxy.
// Directories come back with IsDir set; the listing is not recursive.
func (c *Client) ListArtifactsProxy(ctx context.Context, dir string) ([]ArtifactFile, error) {
	q := url.Values{}
	if dir != "" {
		q.Set("path", dir)
	}
	req, err := c.artifactRequest(ctx, http.MethodGet, "", q, nil, -1)
	if err != nil {
		return nil, err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("listing artifacts under %q: %w", dir, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, artifactError(resp)
	}
	var out struct {
		Files []ArtifactFile `json:"files"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("decoding artifact list for %q: %w", dir, err)
	}
	return out.Files, nil
}

// OpenArtifactProxy opens one artifact file for reading through the proxy. The
// caller closes the reader. size is the file's length, or -1 when the server
// does not say.
func (c *Client) OpenArtifactProxy(ctx context.Context, path string) (body io.ReadCloser, size int64, err error) {
	req, err := c.artifactRequest(ctx, http.MethodGet, path, nil, nil, -1)
	if err != nil {
		return nil, 0, err
	}
	resp, err := c.transferClient().Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("downloading artifact %q: %w", path, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		defer func() { _ = resp.Body.Close() }()
		return nil, 0, artifactError(resp)
	}
	return resp.Body, resp.ContentLength, nil
}

// UploadArtifactProxy writes one artifact file through the proxy, streaming it
// from body. size is the body length when known, or -1.
func (c *Client) UploadArtifactProxy(ctx context.Context, path string, body io.Reader, size int64) error {
	req, err := c.artifactRequest(ctx, http.MethodPut, path, nil, body, size)
	if err != nil {
		return err
	}
	resp, err := c.transferClient().Do(req)
	if err != nil {
		return fmt.Errorf("uploading artifact %q: %w", path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return artifactError(resp)
	}
	return nil
}
