package registry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/blang/semver"
	p "github.com/pulumi/pulumi-go-provider"
	"github.com/pulumi/pulumi-go-provider/infer"
	"github.com/pulumi/pulumi-go-provider/integration"
	presource "github.com/pulumi/pulumi/sdk/v3/go/common/resource"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Baubap/pulumi-mlflow/provider/client"
)

// promotionFake is a pair of in-memory MLflow servers: a source that is only
// read, and a destination that records what the promotion writes. The artifact
// copy itself is stubbed (copyArtifactsFn) and covered by artifacts_test.go.
type promotionFake struct {
	mu sync.Mutex

	// Source configuration.
	source       string // the source model version's `source`
	loggedModels map[string]string
	params       int
	sourceAuth   []string // Authorization headers the source received

	// What the destination saw.
	destArtifactRoot string
	destCalls        []string
	batches          []map[string]any
	runCreate        map[string]any
	versionCreate    map[string]any
	finished         []string
	deleted          []string

	// Artifact copy stub.
	copies  [][2]string
	copyErr error

	src, dst *httptest.Server
	provider integration.Server
}

const promotionURN = "urn:pulumi:test::test::mlflow:registry:ModelVersionPromotion::fraud-v3"

func newPromotionFake(t *testing.T) *promotionFake {
	t.Helper()
	f := &promotionFake{
		source:           "s3://source-bucket/105/run123/artifacts/model",
		loggedModels:     map[string]string{},
		params:           1,
		destArtifactRoot: "s3://dest-bucket/200",
	}
	base := "/api/2.0/mlflow/"
	body := func(r *http.Request) map[string]any {
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		return b
	}

	srcMux := http.NewServeMux()
	seeAuth := func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			f.mu.Lock()
			f.sourceAuth = append(f.sourceAuth, r.Header.Get("Authorization"))
			f.mu.Unlock()
			next(w, r)
		}
	}
	srcMux.HandleFunc(base+"model-versions/get", seeAuth(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"model_version": map[string]any{
			"name": r.URL.Query().Get("name"), "version": r.URL.Query().Get("version"),
			"source": f.source, "run_id": "run123",
			"tags": []client.KeyValue{{Key: "validated", Value: "true"}},
		}})
	}))
	srcMux.HandleFunc(base+"runs/get", seeAuth(func(w http.ResponseWriter, _ *http.Request) {
		params := make([]client.KeyValue, f.params)
		for i := range params {
			params[i] = client.KeyValue{Key: fmt.Sprintf("p%03d", i), Value: "1"}
		}
		writeJSON(w, map[string]any{"run": map[string]any{
			"info": map[string]any{
				"run_id": "run123", "run_name": "nightly-train", "experiment_id": "105",
				"artifact_uri": "s3://source-bucket/105/run123/artifacts",
			},
			"data": map[string]any{
				"params": params,
				"tags": []client.KeyValue{
					{Key: "team", Value: "ml-platform"},
					{Key: "mlflow.user", Value: "alice"},
					{Key: "mlflow.log-model.history", Value: "[{\"run_id\": \"run123\"}]"},
				},
				"metrics": []map[string]any{
					{"key": "auc", "value": 0.9, "timestamp": 1, "step": 0},
					{"key": "loss", "value": "NaN", "timestamp": 2, "step": 3},
				},
			},
		}})
	}))
	srcMux.HandleFunc(base+"experiments/get", seeAuth(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{"experiment": map[string]any{"experiment_id": "105", "name": "fraud-detection"}})
	}))
	srcMux.HandleFunc(base+"logged-models/", seeAuth(func(w http.ResponseWriter, r *http.Request) {
		uri, ok := f.loggedModels[strings.TrimPrefix(r.URL.Path, base+"logged-models/")]
		if !ok {
			writeErr(w, http.StatusNotFound, "RESOURCE_DOES_NOT_EXIST")
			return
		}
		writeJSON(w, map[string]any{"model": map[string]any{"info": map[string]any{"artifact_uri": uri}}})
	}))
	f.src = httptest.NewServer(srcMux)
	t.Cleanup(f.src.Close)

	dstMux := http.NewServeMux()
	record := func(path string, h func(w http.ResponseWriter, r *http.Request, b map[string]any)) {
		dstMux.HandleFunc(base+path, func(w http.ResponseWriter, r *http.Request) {
			b := body(r)
			f.mu.Lock()
			f.destCalls = append(f.destCalls, path)
			f.mu.Unlock()
			h(w, r, b)
		})
	}
	record("experiments/get-by-name", func(w http.ResponseWriter, _ *http.Request, _ map[string]any) {
		writeErr(w, http.StatusNotFound, "RESOURCE_DOES_NOT_EXIST")
	})
	record("experiments/create", func(w http.ResponseWriter, _ *http.Request, _ map[string]any) {
		writeJSON(w, map[string]any{"experiment_id": "200"})
	})
	record("experiments/get", func(w http.ResponseWriter, _ *http.Request, _ map[string]any) {
		writeJSON(w, map[string]any{"experiment": map[string]any{
			"experiment_id": "200", "name": "fraud-detection", "artifact_location": f.destArtifactRoot,
		}})
	})
	record("runs/create", func(w http.ResponseWriter, _ *http.Request, b map[string]any) {
		f.mu.Lock()
		f.runCreate = b
		f.mu.Unlock()
		writeJSON(w, map[string]any{"run": map[string]any{"info": map[string]any{
			"run_id": "destrun1", "artifact_uri": f.destArtifactRoot + "/destrun1/artifacts",
		}}})
	})
	record("runs/log-batch", func(w http.ResponseWriter, _ *http.Request, b map[string]any) {
		f.mu.Lock()
		f.batches = append(f.batches, b)
		f.mu.Unlock()
		writeJSON(w, map[string]any{})
	})
	record("runs/update", func(w http.ResponseWriter, _ *http.Request, b map[string]any) {
		f.mu.Lock()
		f.finished = append(f.finished, fmt.Sprintf("%v:%v", b["run_id"], b["status"]))
		f.mu.Unlock()
		writeJSON(w, map[string]any{})
	})
	record("runs/delete", func(w http.ResponseWriter, _ *http.Request, b map[string]any) {
		f.mu.Lock()
		f.deleted = append(f.deleted, fmt.Sprint(b["run_id"]))
		f.mu.Unlock()
		writeJSON(w, map[string]any{})
	})
	record("runs/get", func(w http.ResponseWriter, _ *http.Request, _ map[string]any) {
		writeJSON(w, map[string]any{"run": map[string]any{
			"info": map[string]any{"run_id": "destrun1"},
			"data": map[string]any{"tags": []client.KeyValue{
				{Key: tagPromotedFrom, Value: f.src.URL},
				{Key: tagPromotedFromModel, Value: "fraud-detector"},
				{Key: tagPromotedFromVersion, Value: "3"},
			}},
		}})
	})
	record("registered-models/create", func(w http.ResponseWriter, _ *http.Request, _ map[string]any) {
		writeJSON(w, map[string]any{})
	})
	record("model-versions/create", func(w http.ResponseWriter, _ *http.Request, b map[string]any) {
		f.mu.Lock()
		f.versionCreate = b
		f.mu.Unlock()
		writeJSON(w, map[string]any{"model_version": map[string]any{"name": b["name"], "version": "7"}})
	})
	record("model-versions/get", func(w http.ResponseWriter, r *http.Request, _ map[string]any) {
		if r.URL.Query().Get("version") != "7" {
			writeErr(w, http.StatusNotFound, "RESOURCE_DOES_NOT_EXIST")
			return
		}
		writeJSON(w, map[string]any{"model_version": map[string]any{
			"name": r.URL.Query().Get("name"), "version": "7", "status": "READY", "run_id": "destrun1",
			"source": f.destArtifactRoot + "/destrun1/artifacts/model",
		}})
	})
	f.dst = httptest.NewServer(dstMux)
	t.Cleanup(f.dst.Close)

	orig := copyArtifactsFn
	copyArtifactsFn = func(_ context.Context, _, _ *client.Client, src, dst string) (int, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.copies = append(f.copies, [2]string{src, dst})
		return 2, f.copyErr
	}
	t.Cleanup(func() { copyArtifactsFn = orig })

	prov, err := infer.NewProviderBuilder().
		WithConfig(infer.Config(&client.Config{})).
		WithResources(infer.Resource(ModelVersionPromotion{})).
		Build()
	require.NoError(t, err)
	f.provider, err = integration.NewServer(t.Context(), "mlflow", semver.Version{Minor: 1},
		integration.WithProvider(prov))
	require.NoError(t, err)
	require.NoError(t, f.provider.Configure(p.ConfigureRequest{
		Args: propMap(map[string]any{"trackingUri": f.dst.URL}),
	}))
	return f
}

func (f *promotionFake) inputs(extra map[string]any) map[string]any {
	in := map[string]any{
		"sourceTrackingUri": f.src.URL,
		"sourceName":        "fraud-detector",
		"sourceVersion":     "3",
	}
	for k, v := range extra {
		in[k] = v
	}
	return in
}

func (f *promotionFake) create(extra map[string]any) (p.CreateResponse, error) {
	return f.provider.Create(p.CreateRequest{
		Urn:        presource.URN(promotionURN),
		Properties: propMap(f.inputs(extra)),
	})
}

func (f *promotionFake) called(path string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.destCalls {
		if c == path {
			n++
		}
	}
	return n
}

// TestModelVersionPromotion drives a promotion end to end over REST and checks
// what lands on the destination.
func TestModelVersionPromotion(t *testing.T) {
	f := newPromotionFake(t)
	f.params = 250 // log-batch takes 100 params per call

	created, err := f.create(map[string]any{"sourceToken": "src-token"})
	require.NoError(t, err)

	assert.Equal(t, "fraud-detector/7", created.ID)
	out := created.Properties
	assert.Equal(t, "7", out.Get("destVersion").AsString())
	assert.Equal(t, "destrun1", out.Get("destRunId").AsString())
	assert.Equal(t, "s3://dest-bucket/200/destrun1/artifacts/model", out.Get("destSource").AsString())

	// The source was read with the source credentials, never the destination's.
	require.NotEmpty(t, f.sourceAuth)
	for _, h := range f.sourceAuth {
		assert.Equal(t, "Bearer src-token", h)
	}

	// The model's directory keeps its path under the destination run.
	assert.Equal(t, [][2]string{{
		"s3://source-bucket/105/run123/artifacts/model",
		"s3://dest-bucket/200/destrun1/artifacts/model",
	}}, f.copies)

	// The run carries the source's name and where it came from, and is closed.
	assert.Equal(t, "nightly-train", f.runCreate["run_name"])
	assert.Equal(t, []string{"destrun1:FINISHED"}, f.finished)
	assert.Empty(t, f.deleted)

	// Run data arrives within the log-batch limits, without MLflow's own tags.
	var params, metrics int
	var tags []string
	for _, b := range f.batches {
		if ps, ok := b["params"].([]any); ok {
			assert.LessOrEqual(t, len(ps), maxParamsTagsPerBatch)
			params += len(ps)
		}
		if ts, ok := b["tags"].([]any); ok {
			for _, tag := range ts {
				tags = append(tags, tag.(map[string]any)["key"].(string))
			}
		}
		if ms, ok := b["metrics"].([]any); ok {
			metrics += len(ms)
			assert.Equal(t, "NaN", ms[1].(map[string]any)["value"], "a NaN metric is passed through as MLflow wrote it")
		}
	}
	assert.Equal(t, 250, params)
	assert.Equal(t, 2, metrics)
	assert.Equal(t, []string{"team"}, tags)

	// The new version points at the copy and links back to the source run.
	assert.Equal(t, "s3://dest-bucket/200/destrun1/artifacts/model", f.versionCreate["source"])
	assert.Equal(t, "destrun1", f.versionCreate["run_id"])
	assert.Equal(t, f.src.URL+"/#/experiments/105/runs/run123", f.versionCreate["run_link"])
}

// TestModelVersionPromotionLoggedModel: MLflow 3 registers a version from a
// logged model with the source "models:/<model_id>". The files then live at the
// logged model's artifact location, not under the run.
func TestModelVersionPromotionLoggedModel(t *testing.T) {
	f := newPromotionFake(t)
	f.source = "models:/m-0123abcd"
	f.loggedModels["m-0123abcd"] = "mlflow-artifacts:/105/models/m-0123abcd/artifacts"
	f.destArtifactRoot = "mlflow-artifacts:/200"

	created, err := f.create(nil)
	require.NoError(t, err)
	assert.Equal(t, [][2]string{{
		"mlflow-artifacts:/105/models/m-0123abcd/artifacts",
		"mlflow-artifacts:/200/destrun1/artifacts/model",
	}}, f.copies)
	assert.Equal(t, "mlflow-artifacts:/200/destrun1/artifacts/model", created.Properties.Get("destSource").AsString())

	f.source = "models:/m-missing"
	_, err = f.create(nil)
	require.ErrorContains(t, err, "logged model m-missing")
}

// TestModelVersionPromotionFailureLeavesNoRun: a promotion that fails after
// creating the destination run removes it, so retries do not pile runs up, and
// registers nothing.
func TestModelVersionPromotionFailureLeavesNoRun(t *testing.T) {
	f := newPromotionFake(t)
	f.copyErr = errors.New("access denied")

	_, err := f.create(nil)
	require.ErrorContains(t, err, "access denied")
	assert.Equal(t, []string{"destrun1"}, f.deleted)
	assert.Empty(t, f.finished)
	assert.Zero(t, f.called("model-versions/create"))
}

// TestModelVersionPromotionUnsupportedStore: an artifact location the provider
// cannot copy fails before a run is created on the destination.
func TestModelVersionPromotionUnsupportedStore(t *testing.T) {
	f := newPromotionFake(t)
	f.source = "gs://source-bucket/105/run123/artifacts/model"

	_, err := f.create(nil)
	require.ErrorContains(t, err, "not supported")
	assert.Zero(t, f.called("runs/create"))
	assert.Empty(t, f.copies)
}

// TestModelVersionPromotionUpdateCopiesNothing: rotating the source token or
// flipping copyRunData must not promote the model a second time.
func TestModelVersionPromotionUpdateCopiesNothing(t *testing.T) {
	f := newPromotionFake(t)
	created, err := f.create(map[string]any{"sourceToken": "old"})
	require.NoError(t, err)
	olds := propMap(f.inputs(map[string]any{"sourceToken": "old"}))
	news := propMap(f.inputs(map[string]any{"sourceToken": "new", "copyRunData": false}))

	diff, err := f.provider.Diff(p.DiffRequest{
		ID: created.ID, Urn: presource.URN(promotionURN), State: created.Properties, OldInputs: olds, Inputs: news,
	})
	require.NoError(t, err)
	assert.True(t, diff.HasChanges)
	assert.False(t, diff.DeleteBeforeReplace)
	for k, d := range diff.DetailedDiff {
		assert.Contains(t, []p.DiffKind{p.Add, p.Update, p.Delete}, d.Kind, "%s must not replace the resource", k)
	}

	updated, err := f.provider.Update(p.UpdateRequest{
		ID: created.ID, Urn: presource.URN(promotionURN), State: created.Properties, OldInputs: olds, Inputs: news,
	})
	require.NoError(t, err)
	assert.Equal(t, "7", updated.Properties.Get("destVersion").AsString())
	assert.Len(t, f.copies, 1, "no second copy")
	assert.Equal(t, 1, f.called("runs/create"), "no second run")

	// A new source version, on the other hand, is a replacement.
	diff, err = f.provider.Diff(p.DiffRequest{
		ID: created.ID, Urn: presource.URN(promotionURN), State: created.Properties, OldInputs: olds,
		Inputs: propMap(f.inputs(map[string]any{"sourceToken": "old", "sourceVersion": "4"})),
	})
	require.NoError(t, err)
	assert.Equal(t, p.UpdateReplace, diff.DetailedDiff["sourceVersion"].Kind)
}

// TestModelVersionPromotionRead covers refresh (the destination version is
// still there, or gone) and import (inputs rebuilt from the run's tags).
func TestModelVersionPromotionRead(t *testing.T) {
	f := newPromotionFake(t)
	created, err := f.create(nil)
	require.NoError(t, err)
	urn := presource.URN(promotionURN)

	refreshed, err := f.provider.Read(p.ReadRequest{ID: created.ID, Urn: urn, Properties: created.Properties})
	require.NoError(t, err)
	assert.Equal(t, created.ID, refreshed.ID)

	imported, err := f.provider.Read(p.ReadRequest{ID: "fraud-detector/7", Urn: urn})
	require.NoError(t, err)
	assert.Equal(t, "fraud-detector/7", imported.ID)
	assert.Equal(t, f.src.URL, imported.Inputs.Get("sourceTrackingUri").AsString())
	assert.Equal(t, "fraud-detector", imported.Inputs.Get("sourceName").AsString())
	assert.Equal(t, "3", imported.Inputs.Get("sourceVersion").AsString())
	_, hasDestName := imported.Inputs.GetOk("destName")
	assert.False(t, hasDestName, "destName equal to sourceName is the default, not an input")
	assert.Equal(t, "destrun1", imported.Properties.Get("destRunId").AsString())

	gone, err := f.provider.Read(p.ReadRequest{ID: "fraud-detector/99", Urn: urn})
	require.NoError(t, err)
	assert.Empty(t, gone.ID, "a destination version that no longer exists is reported as deleted")

	_, err = f.provider.Read(p.ReadRequest{ID: "no-slash", Urn: urn})
	require.ErrorContains(t, err, "invalid promotion id")
}

func TestModelSubPath(t *testing.T) {
	run := &runDTO{Info: runInfoDTO{ArtifactURI: "s3://b/105/run123/artifacts"}}
	for source, want := range map[string]string{
		"s3://b/105/run123/artifacts/model":          "model",
		"s3://b/105/run123/artifacts/nested/sklearn": "nested/sklearn",
		"s3://b/105/run123/artifacts":                "model", // the run root itself
		"s3://b/105/run123/artifacts_other/model":    "model", // not under this run
		"models:/m-0123abcd":                         "model",
	} {
		assert.Equal(t, want, modelSubPath(&modelVersionDTO{Source: source}, run), source)
	}
	assert.Equal(t, "model", modelSubPath(&modelVersionDTO{Source: "s3://b/x/model"}, nil))
}
