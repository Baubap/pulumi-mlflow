//go:build e2e

package e2e

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
	"testing"

	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/blang/semver"
	p "github.com/pulumi/pulumi-go-provider"
	presource "github.com/pulumi/pulumi/sdk/v3/go/common/resource"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Baubap/pulumi-mlflow/provider/client"
)

// Files of the model every promotion test copies. The nested path exercises
// directory recursion.
var promotionModelFiles = map[string]string{
	"MLmodel":          "flavors: {}\n",
	"data/weights.bin": "\x00\x01\x02\x03weights",
}

// promotionServers returns the tracking servers `make promotion-up` starts, or
// skips the test when they are not configured.
func promotionServers(t *testing.T) (s3Source, s3Dest, proxySource, proxyDest string) {
	t.Helper()
	get := func(name string) string { return strings.TrimSpace(os.Getenv(name)) }
	s3Source, s3Dest = get("MLFLOW_PROMOTION_S3_SOURCE_URI"), get("MLFLOW_PROMOTION_S3_DEST_URI")
	proxySource, proxyDest = get("MLFLOW_PROMOTION_PROXY_SOURCE_URI"), get("MLFLOW_PROMOTION_PROXY_DEST_URI")
	if s3Source == "" || s3Dest == "" || proxySource == "" || proxyDest == "" {
		t.Skip("promotion servers not configured; run `make promotion-up && make test_e2e_promotion`")
	}
	return s3Source, s3Dest, proxySource, proxyDest
}

// TestModelVersionPromotion copies a model version, with real artifact files,
// between real MLflow servers over every pair of artifact backends, and checks
// what is on the destination afterwards.
func TestModelVersionPromotion(t *testing.T) {
	s3Source, s3Dest, proxySource, proxyDest := promotionServers(t)
	store := newArtifactStore(t)
	store.ensureBuckets("mlflow-src", "mlflow-dst")

	pairs := []struct{ name, source, dest string }{
		{"s3 to s3", s3Source, s3Dest},
		{"proxy to proxy", proxySource, proxyDest},
		{"s3 to proxy", s3Source, proxyDest},
		{"proxy to s3", proxySource, s3Dest},
	}
	for _, pair := range pairs {
		t.Run(pair.name, func(t *testing.T) {
			t.Run("version logged under a run", func(t *testing.T) {
				runPromotion(t, store, pair.source, pair.dest, false)
			})
			t.Run("version of an MLflow 3 logged model", func(t *testing.T) {
				v, _ := newE2EClient(t, pair.source).ServerVersion(context.Background())
				if sv, err := semver.ParseTolerant(v); err != nil || sv.Major < 3 {
					t.Skipf("MLflow %s has no logged models", v)
				}
				runPromotion(t, store, pair.source, pair.dest, true)
			})
		})
	}
}

func runPromotion(t *testing.T, store *artifactStore, sourceURI, destURI string, loggedModel bool) {
	ctx := context.Background()
	src, dst := newE2EClient(t, sourceURI), newE2EClient(t, destURI)

	// --- Arrange: a run with data and a registered version on the source ---
	expName := uniq("promo-exp")
	var exp struct {
		ExperimentID string `json:"experiment_id"`
	}
	require.NoError(t, src.Do(ctx, "POST", "experiments/create", nil, map[string]any{"name": expName}, &exp))

	var run struct {
		Run struct {
			Info struct {
				RunID       string `json:"run_id"`
				ArtifactURI string `json:"artifact_uri"`
			} `json:"info"`
		} `json:"run"`
	}
	require.NoError(t, src.Do(ctx, "POST", "runs/create", nil,
		map[string]any{"experiment_id": exp.ExperimentID, "run_name": "nightly-train"}, &run))
	runID, runArtifacts := run.Run.Info.RunID, strings.TrimRight(run.Run.Info.ArtifactURI, "/")
	require.NotEmpty(t, runArtifacts)

	// 150 params: more than the 100 one log-batch call accepts.
	const paramCount = 150
	for start := 0; start < paramCount; start += 100 {
		var params []client.KeyValue
		for i := start; i < min(start+100, paramCount); i++ {
			params = append(params, client.KeyValue{Key: fmt.Sprintf("p%03d", i), Value: "1"})
		}
		require.NoError(t, src.Do(ctx, "POST", "runs/log-batch", nil, map[string]any{"run_id": runID, "params": params}, nil))
	}
	require.NoError(t, src.Do(ctx, "POST", "runs/log-batch", nil, map[string]any{
		"run_id":  runID,
		"metrics": []map[string]any{{"key": "auc", "value": 0.91, "timestamp": 1, "step": 0}},
		"tags":    []client.KeyValue{{Key: "team", Value: "ml-platform"}, {Key: "mlflow.source.name", Value: "train.py"}},
	}, nil))

	model := uniq("promo-model")
	require.NoError(t, src.Do(ctx, "POST", "registered-models/create", nil, map[string]any{"name": model}, nil))
	versionBody := map[string]any{"name": model, "run_id": runID}

	modelRoot := runArtifacts + "/model"
	if loggedModel {
		var lm struct {
			Model struct {
				Info struct {
					ModelID     string `json:"model_id"`
					ArtifactURI string `json:"artifact_uri"`
				} `json:"info"`
			} `json:"model"`
		}
		require.NoError(t, src.Do(ctx, "POST", "logged-models", nil,
			map[string]any{"experiment_id": exp.ExperimentID, "name": "model", "source_run_id": runID}, &lm))
		modelRoot = strings.TrimRight(lm.Model.Info.ArtifactURI, "/")
		versionBody["source"] = "models:/" + lm.Model.Info.ModelID
		versionBody["model_id"] = lm.Model.Info.ModelID
	} else {
		versionBody["source"] = modelRoot
		// A sibling that shares the model directory's name as a prefix. A copy
		// that lists "…/model" without a trailing slash drags it along.
		store.put(src, runArtifacts+"/model_backup/MLmodel", "must not be copied")
	}
	for rel, body := range promotionModelFiles {
		store.put(src, modelRoot+"/"+rel, body)
	}

	var mv struct {
		ModelVersion struct {
			Version string `json:"version"`
		} `json:"model_version"`
	}
	require.NoError(t, src.Do(ctx, "POST", "model-versions/create", nil, versionBody, &mv))
	require.NotEmpty(t, mv.ModelVersion.Version)

	// --- Act: promote through the provider, configured against the destination ---
	server := newE2EServer(t, destURI)
	urn := presource.NewURN("e2e", "e2e", "", "mlflow:registry:ModelVersionPromotion", "promo")
	inputs := propMap(map[string]any{
		"sourceTrackingUri": sourceURI,
		"sourceName":        model,
		"sourceVersion":     mv.ModelVersion.Version,
	})
	created, err := server.Create(p.CreateRequest{Urn: urn, Properties: inputs})
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = dst.Do(context.Background(), "DELETE", "registered-models/delete", url.Values{"name": {model}},
			map[string]any{"name": model}, nil)
	})

	destVersion := created.Properties.Get("destVersion").AsString()
	destRunID := created.Properties.Get("destRunId").AsString()
	destSource := created.Properties.Get("destSource").AsString()
	require.NotEmpty(t, destVersion)
	assert.Equal(t, model+"/"+destVersion, created.ID)

	// --- Assert: the files are on the destination, and only the model's ---
	for rel, want := range promotionModelFiles {
		got, ok := store.get(dst, destSource+"/"+rel)
		require.True(t, ok, "%s was not copied to %s", rel, destSource)
		assert.Equal(t, want, got, rel)
	}
	destRunArtifacts := strings.TrimSuffix(destSource, "/model")
	for _, stray := range []string{destSource + "/_backup/MLmodel", destRunArtifacts + "/model_backup/MLmodel"} {
		_, ok := store.get(dst, stray)
		assert.False(t, ok, "the sibling directory leaked into the copy at %s", stray)
	}

	// The destination run is closed, named after the source run, carries its
	// data, and records where the copy came from.
	var destRun struct {
		Run struct {
			Info struct {
				Status  string `json:"status"`
				RunName string `json:"run_name"`
			} `json:"info"`
			Data struct {
				Params  []client.KeyValue `json:"params"`
				Tags    []client.KeyValue `json:"tags"`
				Metrics []struct {
					Key string `json:"key"`
				} `json:"metrics"`
			} `json:"data"`
		} `json:"run"`
	}
	require.NoError(t, dst.Do(ctx, "GET", "runs/get", url.Values{"run_id": {destRunID}}, nil, &destRun))
	assert.Equal(t, "FINISHED", destRun.Run.Info.Status)
	assert.Equal(t, "nightly-train", destRun.Run.Info.RunName)
	assert.Len(t, destRun.Run.Data.Params, paramCount)
	require.Len(t, destRun.Run.Data.Metrics, 1)
	tags := client.KVToMap(destRun.Run.Data.Tags)
	assert.Equal(t, "ml-platform", tags["team"])
	assert.Equal(t, sourceURI, tags["promoted_from"])
	assert.Equal(t, model, tags["promoted_from_model"])
	assert.Equal(t, mv.ModelVersion.Version, tags["promoted_from_version"])
	assert.NotEqual(t, "train.py", tags["mlflow.source.name"], "MLflow's own tags describe the source run and stay there")

	// The destination version points at the copy.
	var destMv struct {
		ModelVersion struct {
			Source string `json:"source"`
			RunID  string `json:"run_id"`
			Status string `json:"status"`
		} `json:"model_version"`
	}
	getDestVersion := func() error {
		return dst.Do(ctx, "GET", "model-versions/get", url.Values{"name": {model}, "version": {destVersion}}, nil, &destMv)
	}
	require.NoError(t, getDestVersion())
	assert.Equal(t, destSource, destMv.ModelVersion.Source)
	assert.Equal(t, destRunID, destMv.ModelVersion.RunID)
	assert.Equal(t, "READY", destMv.ModelVersion.Status)

	// Refresh keeps it, and an import rebuilds the inputs from the run's tags.
	refreshed, err := server.Read(p.ReadRequest{ID: created.ID, Urn: urn, Properties: created.Properties, Inputs: inputs})
	require.NoError(t, err)
	assert.Equal(t, created.ID, refreshed.ID)

	imported, err := server.Read(p.ReadRequest{ID: created.ID, Urn: urn})
	require.NoError(t, err)
	require.Equal(t, created.ID, imported.ID)
	assert.Equal(t, sourceURI, imported.Inputs.Get("sourceTrackingUri").AsString())
	assert.Equal(t, model, imported.Inputs.Get("sourceName").AsString())
	assert.Equal(t, mv.ModelVersion.Version, imported.Inputs.Get("sourceVersion").AsString())
	assert.Equal(t, destSource, imported.Properties.Get("destSource").AsString())

	// Deleting the promotion leaves the destination version in place.
	require.NoError(t, server.Delete(p.DeleteRequest{ID: created.ID, Urn: urn, Properties: created.Properties}))
	require.NoError(t, getDestVersion(), "destroying a promotion must not delete the promoted version")
}

// TestModelVersionPromotionUnsupportedSource: a source the provider cannot copy
// fails before it creates a run on the destination.
func TestModelVersionPromotionUnsupportedSource(t *testing.T) {
	_, _, proxySource, proxyDest := promotionServers(t)
	ctx := context.Background()
	src, dst := newE2EClient(t, proxySource), newE2EClient(t, proxyDest)

	model := uniq("promo-unsupported")
	require.NoError(t, src.Do(ctx, "POST", "registered-models/create", nil, map[string]any{"name": model}, nil))
	require.NoError(t, src.Do(ctx, "POST", "model-versions/create", nil,
		map[string]any{"name": model, "source": "gs://some-bucket/model"}, nil))

	server := newE2EServer(t, proxyDest)
	destExperiment := uniq("promo-unsupported-exp")
	_, err := server.Create(p.CreateRequest{
		Urn: presource.NewURN("e2e", "e2e", "", "mlflow:registry:ModelVersionPromotion", "promo"),
		Properties: propMap(map[string]any{
			"sourceTrackingUri": proxySource, "sourceName": model, "sourceVersion": "1",
			"destExperiment": destExperiment,
		}),
	})
	require.ErrorContains(t, err, "not supported")

	// No run, and no model, were left behind on the destination.
	var exp struct {
		Experiment struct {
			ExperimentID string `json:"experiment_id"`
		} `json:"experiment"`
	}
	require.NoError(t, dst.Do(ctx, "GET", "experiments/get-by-name",
		url.Values{"experiment_name": {destExperiment}}, nil, &exp))
	var runs struct {
		Runs []any `json:"runs"`
	}
	require.NoError(t, dst.Do(ctx, "POST", "runs/search", nil,
		map[string]any{"experiment_ids": []string{exp.Experiment.ExperimentID}, "max_results": 10}, &runs))
	assert.Empty(t, runs.Runs, "no run may be created for a promotion that cannot copy its artifacts")
	err = dst.Do(ctx, "GET", "registered-models/get", url.Values{"name": {model}}, nil, nil)
	assert.ErrorIs(t, err, client.ErrNotFound)
}

// artifactStore reads and writes artifact files by URI for the tests, through
// S3 for s3:// and through a tracking server's artifact proxy otherwise.
type artifactStore struct {
	t   *testing.T
	s3c *s3.Client
}

func newArtifactStore(t *testing.T) *artifactStore {
	t.Helper()
	cfg, err := awsconfig.LoadDefaultConfig(context.Background())
	require.NoError(t, err)
	return &artifactStore{t: t, s3c: s3.NewFromConfig(cfg, func(o *s3.Options) { o.UsePathStyle = true })}
}

func (a *artifactStore) ensureBuckets(names ...string) {
	a.t.Helper()
	for _, name := range names {
		_, err := a.s3c.CreateBucket(context.Background(), &s3.CreateBucketInput{Bucket: &name})
		var owned *s3types.BucketAlreadyOwnedByYou
		var exists *s3types.BucketAlreadyExists
		if err != nil && !errors.As(err, &owned) && !errors.As(err, &exists) {
			require.NoError(a.t, err)
		}
	}
}

func (a *artifactStore) split(uri string) (scheme, host, path string) {
	a.t.Helper()
	u, err := url.Parse(uri)
	require.NoError(a.t, err)
	return u.Scheme, u.Host, strings.TrimPrefix(u.Path, "/")
}

func (a *artifactStore) put(cl *client.Client, uri, body string) {
	a.t.Helper()
	scheme, bucket, key := a.split(uri)
	if scheme == "s3" {
		_, err := a.s3c.PutObject(context.Background(),
			&s3.PutObjectInput{Bucket: &bucket, Key: &key, Body: strings.NewReader(body)})
		require.NoError(a.t, err)
		return
	}
	require.NoError(a.t, cl.UploadArtifactProxy(context.Background(), key, strings.NewReader(body), int64(len(body))))
}

func (a *artifactStore) get(cl *client.Client, uri string) (string, bool) {
	a.t.Helper()
	scheme, bucket, key := a.split(uri)
	var body io.ReadCloser
	if scheme == "s3" {
		out, err := a.s3c.GetObject(context.Background(), &s3.GetObjectInput{Bucket: &bucket, Key: &key})
		if err != nil {
			return "", false
		}
		body = out.Body
	} else {
		r, _, err := cl.OpenArtifactProxy(context.Background(), key)
		if err != nil {
			return "", false
		}
		body = r
	}
	defer func() { _ = body.Close() }()
	data, err := io.ReadAll(body)
	require.NoError(a.t, err)
	return string(data), true
}
