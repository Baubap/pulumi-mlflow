package registry

import (
	"context"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"

	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/feature/s3/transfermanager"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/Baubap/pulumi-mlflow/provider/client"
)

const (
	schemeS3    = "s3"
	schemeProxy = "mlflow-artifacts"
	// schemeModels is the "models:/<model_id>" form MLflow 3 gives the source of
	// a version registered from a logged model. It names a LoggedModel, not a
	// storage location, and is resolved before any copy.
	schemeModels = "models"

	// maxS3CopyObject is the largest object S3 copies in one CopyObject call.
	maxS3CopyObject = 5 << 30
)

// copyArtifactsFn is the artifact-copy seam (overridable in tests).
var copyArtifactsFn = copyArtifacts

// copyArtifacts copies every file under srcURI to the same relative path under
// dstURI and returns how many it copied. It picks a backend from the URI
// schemes, as the MLflow client does:
//
//   - s3:// on both sides: server-side CopyObject. The bytes never leave S3, and
//     the process needs credentials that can read the source bucket and write
//     the destination one.
//   - mlflow-artifacts:/ on either side: each file is streamed through that
//     tracking server's artifact API, which needs no cloud credentials. srcClient
//     serves the source side and dstClient the destination.
//
// A source with no files is an error: a model version with no artifacts cannot
// be served, and an empty copy is far more likely a wrong path than intent.
func copyArtifacts(ctx context.Context, srcClient, dstClient *client.Client, srcURI, dstURI string) (int, error) {
	srcScheme, dstScheme := uriScheme(srcURI), uriScheme(dstURI)
	if err := checkCopySchemes(srcScheme, dstScheme); err != nil {
		return 0, err
	}

	var s3c *s3.Client
	if srcScheme == schemeS3 || dstScheme == schemeS3 {
		c, err := newS3Client(ctx)
		if err != nil {
			return 0, err
		}
		s3c = c
	}

	files, err := listArtifactFiles(ctx, srcClient, s3c, srcURI)
	if err != nil {
		return 0, err
	}
	if len(files) == 0 {
		return 0, fmt.Errorf("no artifacts found under %s", srcURI)
	}
	for _, f := range files {
		if srcScheme == schemeS3 && dstScheme == schemeS3 {
			err = copyS3Object(ctx, s3c, srcURI, dstURI, f)
		} else {
			err = streamArtifact(ctx, srcClient, dstClient, s3c, srcURI, dstURI, f)
		}
		if err != nil {
			return 0, err
		}
	}
	return len(files), nil
}

// checkCopySchemes reports whether artifacts can be copied between the two
// URI schemes, so a promotion can fail before it creates anything.
func checkCopySchemes(srcScheme, dstScheme string) error {
	for _, s := range []string{srcScheme, dstScheme} {
		if s != schemeS3 && s != schemeProxy {
			return fmt.Errorf("artifact copy from %q to %q is not supported: only s3:// and mlflow-artifacts:/ "+
				"artifact locations can be copied", srcScheme+":", dstScheme+":")
		}
	}
	return nil
}

func uriScheme(uri string) string {
	if i := strings.IndexByte(uri, ':'); i > 0 {
		return uri[:i]
	}
	return ""
}

// artifactFile is one file to copy: its path relative to the artifact root, and
// its size when the listing gives one (-1 otherwise).
type artifactFile struct {
	rel  string
	size int64
}

func joinKey(base, rel string) string {
	base = strings.TrimSuffix(base, "/")
	if rel == "" {
		return base
	}
	if base == "" {
		return rel
	}
	return base + "/" + rel
}

func listArtifactFiles(ctx context.Context, cl *client.Client, s3c *s3.Client, srcURI string) ([]artifactFile, error) {
	if uriScheme(srcURI) == schemeS3 {
		return listS3Files(ctx, s3c, srcURI)
	}
	return listProxyFiles(ctx, cl, proxyPath(srcURI))
}

// streamArtifact copies one file through this process without holding it in
// memory, for any pair of backends that is not S3 to S3.
func streamArtifact(
	ctx context.Context, srcClient, dstClient *client.Client, s3c *s3.Client, srcURI, dstURI string, f artifactFile,
) error {
	var (
		body io.ReadCloser
		size int64
		err  error
	)
	if uriScheme(srcURI) == schemeS3 {
		body, size, err = openS3Object(ctx, s3c, srcURI, f.rel)
	} else {
		body, size, err = srcClient.OpenArtifactProxy(ctx, joinKey(proxyPath(srcURI), f.rel))
	}
	if err != nil {
		return err
	}
	defer func() { _ = body.Close() }()
	if size < 0 {
		size = f.size
	}

	if uriScheme(dstURI) == schemeS3 {
		return uploadS3Object(ctx, s3c, dstURI, f.rel, body)
	}
	return dstClient.UploadArtifactProxy(ctx, joinKey(proxyPath(dstURI), f.rel), body, size)
}

// ---- mlflow-artifacts:/ (proxied) backend -----------------------------------

// proxyPath returns the path of an mlflow-artifacts:/ URI relative to the
// server's artifact root, dropping the scheme and any host.
func proxyPath(uri string) string {
	u, err := url.Parse(uri)
	if err != nil {
		return strings.Trim(strings.TrimPrefix(uri, schemeProxy+":"), "/")
	}
	return strings.Trim(u.Path, "/")
}

// listProxyFiles lists every file under root, recursively. The proxy returns
// each entry's path relative to the directory listed, so directories are walked
// by joining them back onto their parent.
func listProxyFiles(ctx context.Context, cl *client.Client, root string) ([]artifactFile, error) {
	var files []artifactFile
	var walk func(rel string) error
	walk = func(rel string) error {
		entries, err := cl.ListArtifactsProxy(ctx, joinKey(root, rel))
		if err != nil {
			return err
		}
		for _, e := range entries {
			child := joinKey(rel, strings.Trim(e.Path, "/"))
			if e.IsDir {
				if err := walk(child); err != nil {
					return err
				}
				continue
			}
			files = append(files, artifactFile{rel: child, size: e.FileSize})
		}
		return nil
	}
	if err := walk(""); err != nil {
		return nil, err
	}
	return files, nil
}

// ---- s3:// backend -----------------------------------------------------------

func newS3Client(ctx context.Context) (*s3.Client, error) {
	cfg, err := awsconfig.LoadDefaultConfig(ctx)
	if err != nil {
		return nil, fmt.Errorf("loading AWS configuration for the s3:// artifact copy: %w", err)
	}
	// AWS_ENDPOINT_URL_S3 is honored by LoadDefaultConfig. S3-compatible stores
	// such as MinIO also need path-style addressing, which AWS_S3_FORCE_PATH_STYLE
	// turns on. It has no effect on real S3 unless set.
	return s3.NewFromConfig(cfg, func(o *s3.Options) {
		if os.Getenv("AWS_S3_FORCE_PATH_STYLE") == "true" {
			o.UsePathStyle = true
		}
	}), nil
}

// parseS3 splits an s3://bucket/key URI into bucket and key.
func parseS3(uri string) (bucket, key string, err error) {
	u, err := url.Parse(uri)
	if err != nil || u.Scheme != schemeS3 || u.Host == "" {
		return "", "", fmt.Errorf("invalid s3 URI %q", uri)
	}
	return u.Host, strings.Trim(u.Path, "/"), nil
}

// s3DirPrefix is the listing prefix for the "directory" key. The trailing slash
// matters: without it "runs/1/model" would also match "runs/1/model_backup/...".
func s3DirPrefix(key string) string {
	if key == "" {
		return ""
	}
	return key + "/"
}

func listS3Files(ctx context.Context, s3c *s3.Client, srcURI string) ([]artifactFile, error) {
	bucket, key, err := parseS3(srcURI)
	if err != nil {
		return nil, err
	}
	prefix := s3DirPrefix(key)
	var files []artifactFile
	paginator := s3.NewListObjectsV2Paginator(s3c, &s3.ListObjectsV2Input{Bucket: &bucket, Prefix: &prefix})
	for paginator.HasMorePages() {
		page, err := paginator.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("listing s3://%s/%s: %w", bucket, prefix, err)
		}
		for _, obj := range page.Contents {
			if obj.Key == nil {
				continue
			}
			rel := strings.TrimPrefix(*obj.Key, prefix)
			if rel == "" || strings.HasSuffix(rel, "/") {
				continue // the "directory" placeholder objects some tools create
			}
			size := int64(-1)
			if obj.Size != nil {
				size = *obj.Size
			}
			files = append(files, artifactFile{rel: rel, size: size})
		}
	}
	return files, nil
}

// copyS3Object copies one object server-side.
func copyS3Object(ctx context.Context, s3c *s3.Client, srcURI, dstURI string, f artifactFile) error {
	srcBucket, srcKey, err := parseS3(srcURI)
	if err != nil {
		return err
	}
	dstBucket, dstKey, err := parseS3(dstURI)
	if err != nil {
		return err
	}
	from, to := joinKey(srcKey, f.rel), joinKey(dstKey, f.rel)
	if f.size > maxS3CopyObject {
		return fmt.Errorf("s3://%s/%s is %d bytes: objects larger than 5 GB cannot be copied between s3:// "+
			"locations yet", srcBucket, from, f.size)
	}
	copySource := (&url.URL{Path: srcBucket + "/" + from}).EscapedPath()
	if _, err := s3c.CopyObject(ctx, &s3.CopyObjectInput{
		Bucket: &dstBucket, Key: &to, CopySource: &copySource,
	}); err != nil {
		return fmt.Errorf("copying s3://%s/%s to s3://%s/%s: %w", srcBucket, from, dstBucket, to, err)
	}
	return nil
}

func openS3Object(ctx context.Context, s3c *s3.Client, uri, rel string) (io.ReadCloser, int64, error) {
	bucket, key, err := parseS3(uri)
	if err != nil {
		return nil, 0, err
	}
	key = joinKey(key, rel)
	out, err := s3c.GetObject(ctx, &s3.GetObjectInput{Bucket: &bucket, Key: &key})
	if err != nil {
		return nil, 0, fmt.Errorf("reading s3://%s/%s: %w", bucket, key, err)
	}
	size := int64(-1)
	if out.ContentLength != nil {
		size = *out.ContentLength
	}
	return out.Body, size, nil
}

// uploadS3Object streams body to S3 in parts, so a large file is never held in
// memory whole.
func uploadS3Object(ctx context.Context, s3c *s3.Client, uri, rel string, body io.Reader) error {
	bucket, key, err := parseS3(uri)
	if err != nil {
		return err
	}
	key = joinKey(key, rel)
	if _, err := transfermanager.New(s3c).UploadObject(ctx, &transfermanager.UploadObjectInput{
		Bucket: &bucket, Key: &key, Body: body,
	}); err != nil {
		return fmt.Errorf("writing s3://%s/%s: %w", bucket, key, err)
	}
	return nil
}
