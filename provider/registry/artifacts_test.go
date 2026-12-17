package registry

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Baubap/pulumi-mlflow/provider/client"
)

const artifactsRoute = "/api/2.0/mlflow-artifacts/artifacts"

// fakeArtifactProxy is an in-memory MLflow artifact proxy. Like the real one,
// its listing returns each entry's path relative to the directory listed.
type fakeArtifactProxy struct {
	mu    sync.Mutex
	files map[string]string // full path -> content
	srv   *httptest.Server
}

func newFakeArtifactProxy(t *testing.T, files map[string]string) *fakeArtifactProxy {
	t.Helper()
	f := &fakeArtifactProxy{files: map[string]string{}}
	for k, v := range files {
		f.files[k] = v
	}
	mux := http.NewServeMux()
	mux.HandleFunc(artifactsRoute, func(w http.ResponseWriter, r *http.Request) {
		dir := strings.Trim(r.URL.Query().Get("path"), "/")
		f.mu.Lock()
		defer f.mu.Unlock()
		seen := map[string]bool{}
		entries := []client.ArtifactFile{}
		for p, body := range f.files {
			rest := p
			if dir != "" {
				if !strings.HasPrefix(p, dir+"/") {
					continue
				}
				rest = strings.TrimPrefix(p, dir+"/")
			}
			name, _, nested := strings.Cut(rest, "/")
			if seen[name] {
				continue
			}
			seen[name] = true
			if nested {
				entries = append(entries, client.ArtifactFile{Path: name, IsDir: true})
			} else {
				entries = append(entries, client.ArtifactFile{Path: name, FileSize: int64(len(body))})
			}
		}
		sort.Slice(entries, func(i, j int) bool { return entries[i].Path < entries[j].Path })
		_ = json.NewEncoder(w).Encode(map[string]any{"files": entries})
	})
	mux.HandleFunc(artifactsRoute+"/", func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(r.URL.Path, artifactsRoute+"/")
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.Method == http.MethodPut {
			b, _ := io.ReadAll(r.Body)
			f.files[p] = string(b)
			return
		}
		body, ok := f.files[p]
		if !ok {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(body))
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeArtifactProxy) client(t *testing.T) *client.Client {
	t.Helper()
	c, err := client.NewClient(f.srv.URL, "", "", "", false)
	require.NoError(t, err)
	return c
}

func (f *fakeArtifactProxy) snapshot() map[string]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string]string{}
	for k, v := range f.files {
		out[k] = v
	}
	return out
}

// TestCopyArtifactsProxy copies a nested tree between two artifact proxies and
// checks that a sibling directory sharing the model's name prefix stays behind.
func TestCopyArtifactsProxy(t *testing.T) {
	src := newFakeArtifactProxy(t, map[string]string{
		"1/run/artifacts/model/MLmodel":            "flavors: {}\n",
		"1/run/artifacts/model/data/weights.bin":   "\x00\x01\x02",
		"1/run/artifacts/model/data/deep/file.txt": "deep",
		"1/run/artifacts/model_backup/MLmodel":     "must not be copied",
		"1/run/artifacts/other.txt":                "must not be copied",
	})
	dst := newFakeArtifactProxy(t, nil)

	n, err := copyArtifacts(context.Background(), src.client(t), dst.client(t),
		"mlflow-artifacts:/1/run/artifacts/model", "mlflow-artifacts:/9/dest/artifacts/model")
	require.NoError(t, err)
	assert.Equal(t, 3, n)
	assert.Equal(t, map[string]string{
		"9/dest/artifacts/model/MLmodel":            "flavors: {}\n",
		"9/dest/artifacts/model/data/weights.bin":   "\x00\x01\x02",
		"9/dest/artifacts/model/data/deep/file.txt": "deep",
	}, dst.snapshot())
}

func TestCopyArtifactsRejectsWhatItCannotCopy(t *testing.T) {
	src := newFakeArtifactProxy(t, nil)
	dst := newFakeArtifactProxy(t, nil)
	ctx := context.Background()

	_, err := copyArtifacts(ctx, src.client(t), dst.client(t), "mlflow-artifacts:/1/run/artifacts/model",
		"mlflow-artifacts:/9/dest/artifacts/model")
	require.ErrorContains(t, err, "no artifacts found", "an empty source is an error, not an empty copy")

	for _, uri := range []string{"gs://bucket/model", "wasbs://c@a.blob.core.windows.net/model", "/local/path", "file:///tmp/m"} {
		_, err := copyArtifacts(ctx, src.client(t), dst.client(t), uri, "mlflow-artifacts:/9/model")
		require.ErrorContains(t, err, "not supported", uri)
	}
}

func TestS3DirPrefix(t *testing.T) {
	assert.Equal(t, "runs/1/model/", s3DirPrefix("runs/1/model"),
		"the trailing slash keeps runs/1/model_backup out of the listing")
	assert.Equal(t, "", s3DirPrefix(""))

	bucket, key, err := parseS3("s3://models/runs/1/model/")
	require.NoError(t, err)
	assert.Equal(t, "models", bucket)
	assert.Equal(t, "runs/1/model", key)
}

func TestProxyPath(t *testing.T) {
	assert.Equal(t, "1/run/artifacts", proxyPath("mlflow-artifacts:/1/run/artifacts"))
	assert.Equal(t, "1/run/artifacts", proxyPath("mlflow-artifacts://mlflow.example.com:5000/1/run/artifacts/"))
}
