//go:build e2e

// Package e2e drives the MLflow provider against one or more REAL MLflow
// tracking servers (not the hermetic httptest fakes used by the per-module unit
// tests). It runs the full resource lifecycle (create → update → delete) through
// the provider's in-process gRPC server, so it needs no generated SDKs or Pulumi
// CLI — only reachable MLflow server(s).
//
// It is parametrizable over any number of servers and versions:
//   - MLFLOW_TRACKING_URIS  comma-separated list of tracking server URIs; every
//     scenario runs against each, as a named subtest.
//   - MLFLOW_TRACKING_URI   single-server fallback when URIS is unset.
//
// Optional auth (applied to all servers): MLFLOW_TRACKING_USERNAME/PASSWORD/TOKEN.
// Tests skip when no URI is configured.
//
// Local: make mlflow-up && make test_e2e && make mlflow-down
// Both majors: make test_matrix   |   Many servers: MLFLOW_TRACKING_URIS=a,b,c make test_e2e
package e2e

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/blang/semver"
	p "github.com/pulumi/pulumi-go-provider"
	"github.com/pulumi/pulumi-go-provider/integration"
	presource "github.com/pulumi/pulumi/sdk/v3/go/common/resource"
	"github.com/pulumi/pulumi/sdk/v3/go/property"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	mlflow "github.com/Baubap/pulumi-mlflow/provider"
	"github.com/Baubap/pulumi-mlflow/provider/client"
)

// serverURIs returns the configured tracking server URIs (MLFLOW_TRACKING_URIS,
// comma-separated) or the single MLFLOW_TRACKING_URI fallback.
func serverURIs() []string {
	if v := strings.TrimSpace(os.Getenv("MLFLOW_TRACKING_URIS")); v != "" {
		var out []string
		for _, u := range strings.Split(v, ",") {
			if u = strings.TrimSpace(u); u != "" {
				out = append(out, u)
			}
		}
		return out
	}
	if v := strings.TrimSpace(os.Getenv("MLFLOW_TRACKING_URI")); v != "" {
		return []string{v}
	}
	return nil
}

// forEachServer runs body against every configured server as a named subtest,
// logging each server's reported version. Skips when none are configured.
//
// It deliberately never prints the raw tracking URI: this suite can run against
// internal servers (multi-server mode) and its output may land in CI logs, so
// servers are identified by index and an opaque hash, never by hostname.
func forEachServer(t *testing.T, body func(t *testing.T, uri string)) {
	t.Helper()
	uris := serverURIs()
	if len(uris) == 0 {
		t.Skip("no MLflow server configured; set MLFLOW_TRACKING_URI(S) (or `make mlflow-up`)")
	}
	for i, uri := range uris {
		i, uri := i, uri
		t.Run(subtestName(i), func(t *testing.T) {
			if v, err := newE2EClient(t, uri).ServerVersion(context.Background()); err == nil && v != "" {
				t.Logf("MLflow server #%d (%s) reports version %s", i, uriHash(uri), v)
			}
			body(t, uri)
		})
	}
}

func subtestName(i int) string { return fmt.Sprintf("server-%d", i) }

// uriHash is a short, non-reversible identifier for a tracking URI, so
// multi-server runs stay distinguishable in logs without publishing the
// server's address.
func uriHash(uri string) string {
	sum := sha256.Sum256([]byte(uri))
	return hex.EncodeToString(sum[:])[:8]
}

func propMap(m map[string]any) property.Map {
	return presource.FromResourcePropertyMap(presource.NewPropertyMapFromMap(m))
}

// uniq returns a collision-resistant name so repeated/parallel runs against the
// same server don't clash and leftover state can't fail a later run.
func uniq(prefix string) string {
	return fmt.Sprintf("pulumi-e2e-%s-%d", prefix, time.Now().UnixNano())
}

func authEnv() (username, password, token string) {
	return os.Getenv("MLFLOW_TRACKING_USERNAME"),
		os.Getenv("MLFLOW_TRACKING_PASSWORD"),
		os.Getenv("MLFLOW_TRACKING_TOKEN")
}

// newE2EServer builds the full provider and configures it against uri.
func newE2EServer(t *testing.T, uri string) integration.Server {
	t.Helper()
	s, err := integration.NewServer(t.Context(), "mlflow", semver.Version{Minor: 1},
		integration.WithProvider(mlflow.Provider()))
	require.NoError(t, err)

	user, pass, token := authEnv()
	args := map[string]any{"trackingUri": uri}
	if user != "" {
		args["username"] = user
	}
	if pass != "" {
		args["password"] = pass
	}
	if token != "" {
		args["token"] = token
	}
	require.NoError(t, s.Configure(p.ConfigureRequest{Args: propMap(args)}))
	return s
}

// newE2EClient returns a raw MLflow REST client for arranging prerequisites
// (e.g. the parent registered model a ModelVersion needs) and cleanup.
func newE2EClient(t *testing.T, uri string) *client.Client {
	t.Helper()
	user, pass, token := authEnv()
	c, err := client.NewClient(uri, user, pass, token, false)
	require.NoError(t, err)
	return c
}

func createModel(t *testing.T, c *client.Client, name string) {
	t.Helper()
	require.NoError(t, c.Do(context.Background(), "POST", "registered-models/create", nil,
		map[string]any{"name": name}, nil))
	t.Cleanup(func() {
		_ = c.Do(context.Background(), "DELETE", "registered-models/delete",
			url.Values{"name": {name}}, nil, nil)
	})
}

// TestExperimentLifecycle: create → rename + retag → delete, per server.
func TestExperimentLifecycle(t *testing.T) {
	forEachServer(t, func(t *testing.T, uri string) {
		server := newE2EServer(t, uri)
		name := uniq("exp")
		integration.LifeCycleTest{
			Resource: "mlflow:index:Experiment",
			Create: integration.Operation{
				Inputs: propMap(map[string]any{
					"name": name,
					"tags": map[string]any{"team": "ml-platform"},
				}),
				Hook: func(_, output property.Map) {
					assert.NotEmpty(t, output.Get("experimentId").AsString())
					assert.Equal(t, "active", output.Get("lifecycleStage").AsString())
				},
			},
			Updates: []integration.Operation{{
				Inputs: propMap(map[string]any{
					"name": name + "-renamed",
					"tags": map[string]any{"team": "ml-platform", "env": "e2e"},
				}),
				Hook: func(_, output property.Map) {
					assert.Equal(t, name+"-renamed", output.Get("name").AsString())
				},
			}},
		}.Run(t, server)
	})
}

// TestRegisteredModelLifecycle: create → update description + tags → delete.
func TestRegisteredModelLifecycle(t *testing.T) {
	forEachServer(t, func(t *testing.T, uri string) {
		server := newE2EServer(t, uri)
		name := uniq("model")
		integration.LifeCycleTest{
			Resource: "mlflow:registry:RegisteredModel",
			Create: integration.Operation{
				Inputs: propMap(map[string]any{
					"name":        name,
					"description": "first",
					"tags":        map[string]any{"owner": "ml-platform"},
				}),
				Hook: func(_, output property.Map) {
					assert.Equal(t, name, output.Get("name").AsString())
					assert.Equal(t, "first", output.Get("description").AsString())
				},
			},
			Updates: []integration.Operation{{
				Inputs: propMap(map[string]any{
					"name":        name,
					"description": "second",
					"tags":        map[string]any{"owner": "ml-platform", "env": "e2e"},
				}),
				Hook: func(_, output property.Map) {
					assert.Equal(t, "second", output.Get("description").AsString())
				},
			}},
		}.Run(t, server)
	})
}

// TestModelVersionCreate: arrange a parent model via the client, then create a
// model version through the provider and assert it becomes READY.
func TestModelVersionCreate(t *testing.T) {
	forEachServer(t, func(t *testing.T, uri string) {
		server := newE2EServer(t, uri)
		model := uniq("mv-model")
		createModel(t, newE2EClient(t, uri), model)
		integration.LifeCycleTest{
			Resource: "mlflow:registry:ModelVersion",
			Create: integration.Operation{
				Inputs: propMap(map[string]any{
					"name":        model,
					"source":      "s3://pulumi-e2e/model",
					"description": "e2e version",
				}),
				Hook: func(_, output property.Map) {
					assert.Equal(t, "1", output.Get("version").AsString())
					assert.Equal(t, "READY", output.Get("status").AsString())
				},
			},
		}.Run(t, server)
	})
}

// TestRegisteredModelAlias: arrange model + two versions via the client, then
// manage an alias through the provider (create → repoint version → delete).
func TestRegisteredModelAlias(t *testing.T) {
	forEachServer(t, func(t *testing.T, uri string) {
		server := newE2EServer(t, uri)
		c := newE2EClient(t, uri)
		model := uniq("alias-model")
		createModel(t, c, model)
		for i := 0; i < 2; i++ {
			require.NoError(t, c.Do(context.Background(), "POST", "model-versions/create", nil,
				map[string]any{"name": model, "source": "s3://pulumi-e2e/alias"}, nil))
		}
		integration.LifeCycleTest{
			Resource: "mlflow:registry:RegisteredModelAlias",
			Create: integration.Operation{
				Inputs: propMap(map[string]any{
					"modelName": model, "alias": "champion", "version": "1",
				}),
				Hook: func(_, output property.Map) {
					assert.Equal(t, "1", output.Get("version").AsString())
				},
			},
			Updates: []integration.Operation{{
				Inputs: propMap(map[string]any{
					"modelName": model, "alias": "champion", "version": "2",
				}),
				Hook: func(_, output property.Map) {
					assert.Equal(t, "2", output.Get("version").AsString())
				},
			}},
		}.Run(t, server)
	})
}

// TestRegisteredModelAliasDeletedOutOfBand: an alias removed outside Pulumi
// (the UI, a deployment pipeline) must read back as gone, so `pulumi refresh`
// drops it from state and the next `pulumi up` re-creates it. MLflow answers a
// missing alias with INVALID_PARAMETER_VALUE rather than RESOURCE_DOES_NOT_EXIST.
func TestRegisteredModelAliasDeletedOutOfBand(t *testing.T) {
	forEachServer(t, func(t *testing.T, uri string) {
		server := newE2EServer(t, uri)
		c := newE2EClient(t, uri)
		ctx := context.Background()
		model := uniq("alias-gone")
		createModel(t, c, model)
		require.NoError(t, c.Do(ctx, "POST", "model-versions/create", nil,
			map[string]any{"name": model, "source": "s3://pulumi-e2e/alias"}, nil))

		urn := presource.NewURN("e2e", "e2e", "", "mlflow:registry:RegisteredModelAlias", "champion")
		state := propMap(map[string]any{"modelName": model, "alias": "champion", "version": "1"})
		created, err := server.Create(p.CreateRequest{Urn: urn, Properties: state})
		require.NoError(t, err)

		present, err := server.Read(p.ReadRequest{ID: created.ID, Urn: urn, Properties: state})
		require.NoError(t, err)
		require.Equal(t, created.ID, present.ID, "an existing alias must read back")

		require.NoError(t, c.Do(ctx, "DELETE", "registered-models/alias",
			url.Values{"name": {model}, "alias": {"champion"}},
			map[string]any{"name": model, "alias": "champion"}, nil))

		gone, err := server.Read(p.ReadRequest{ID: created.ID, Urn: urn, Properties: state})
		require.NoError(t, err, "a refresh after an out-of-band delete must not fail")
		assert.Empty(t, gone.ID, "the alias must be reported as deleted")
	})
}

// TestExperimentDeletedOutOfBand: MLflow soft-deletes experiments, so a deleted
// one is still returned by experiments/get (lifecycle_stage "deleted"). A
// refresh must report it as gone rather than keep a resource every later write
// would fail on.
func TestExperimentDeletedOutOfBand(t *testing.T) {
	forEachServer(t, func(t *testing.T, uri string) {
		server := newE2EServer(t, uri)
		c := newE2EClient(t, uri)
		ctx := context.Background()

		urn := presource.NewURN("e2e", "e2e", "", "mlflow:index:Experiment", "exp")
		inputs := propMap(map[string]any{"name": uniq("exp-gone")})
		created, err := server.Create(p.CreateRequest{Urn: urn, Properties: inputs})
		require.NoError(t, err)

		present, err := server.Read(p.ReadRequest{ID: created.ID, Urn: urn, Properties: created.Properties, Inputs: inputs})
		require.NoError(t, err)
		require.Equal(t, created.ID, present.ID, "an active experiment must read back")

		require.NoError(t, c.Do(ctx, "POST", "experiments/delete", nil,
			map[string]any{"experiment_id": created.ID}, nil))

		gone, err := server.Read(p.ReadRequest{ID: created.ID, Urn: urn, Properties: created.Properties, Inputs: inputs})
		require.NoError(t, err)
		assert.Empty(t, gone.ID, "a soft-deleted experiment must be reported as deleted")
	})
}

// TestSearchExperimentsWithoutMaxResults: experiments/search rejects a request
// with no max_results, so the function must supply one and page through the
// results itself.
func TestSearchExperimentsWithoutMaxResults(t *testing.T) {
	forEachServer(t, func(t *testing.T, uri string) {
		server := newE2EServer(t, uri)
		c := newE2EClient(t, uri)
		ctx := context.Background()
		prefix := uniq("search")
		for i := 0; i < 3; i++ {
			var created struct {
				ID string `json:"experiment_id"`
			}
			require.NoError(t, c.Do(ctx, "POST", "experiments/create", nil,
				map[string]any{"name": fmt.Sprintf("%s-%d", prefix, i)}, &created))
			id := created.ID
			t.Cleanup(func() {
				_ = c.Do(context.Background(), "POST", "experiments/delete", nil,
					map[string]any{"experiment_id": id}, nil)
			})
		}
		filter := fmt.Sprintf("name LIKE '%s-%%'", prefix)

		all, err := server.Invoke(p.InvokeRequest{
			Token: "mlflow:index:searchExperiments",
			Args:  propMap(map[string]any{"filter": filter}),
		})
		require.NoError(t, err)
		require.Empty(t, all.Failures)
		assert.Equal(t, 3, all.Return.Get("experiments").AsArray().Len(), "unset maxResults returns every match")

		capped, err := server.Invoke(p.InvokeRequest{
			Token: "mlflow:index:searchExperiments",
			Args:  propMap(map[string]any{"filter": filter, "maxResults": 2}),
		})
		require.NoError(t, err)
		assert.Equal(t, 2, capped.Return.Get("experiments").AsArray().Len(), "maxResults caps the result")
	})
}

// TestModelVersionDefaultStageIsNotAnInput: every model version starts in the
// stage "None". Reading that default back as an input would show a diff on every
// refresh and after every import of a version whose program sets no stage.
func TestModelVersionDefaultStageIsNotAnInput(t *testing.T) {
	forEachServer(t, func(t *testing.T, uri string) {
		server := newE2EServer(t, uri)
		c := newE2EClient(t, uri)
		model := uniq("stage-model")
		createModel(t, c, model)

		urn := presource.NewURN("e2e", "e2e", "", "mlflow:registry:ModelVersion", "v1")
		inputs := propMap(map[string]any{"name": model, "source": "s3://pulumi-e2e/model"})
		created, err := server.Create(p.CreateRequest{Urn: urn, Properties: inputs})
		require.NoError(t, err)

		for name, req := range map[string]p.ReadRequest{
			"refresh": {ID: created.ID, Urn: urn, Properties: created.Properties, Inputs: inputs},
			"import":  {ID: created.ID, Urn: urn},
		} {
			read, err := server.Read(req)
			require.NoError(t, err, name)
			require.Equal(t, created.ID, read.ID, name)
			_, hasStage := read.Inputs.GetOk("stage")
			assert.False(t, hasStage, "%s: the default stage must not become an input", name)
		}
	})
}

// TestExperimentTagRemoval: dropping a tag from the program deletes it on the
// server where MLflow has the endpoint (3.2 and later). Older servers have none,
// so the update must still succeed and leave the tag in place.
func TestExperimentTagRemoval(t *testing.T) {
	forEachServer(t, func(t *testing.T, uri string) {
		server := newE2EServer(t, uri)
		c := newE2EClient(t, uri)
		ctx := context.Background()
		name := uniq("exp-tags")

		urn := presource.NewURN("e2e", "e2e", "", "mlflow:index:Experiment", "exp")
		before := propMap(map[string]any{"name": name, "tags": map[string]any{"keep": "1", "drop": "1"}})
		after := propMap(map[string]any{"name": name, "tags": map[string]any{"keep": "1"}})
		created, err := server.Create(p.CreateRequest{Urn: urn, Properties: before})
		require.NoError(t, err)
		t.Cleanup(func() {
			_ = c.Do(context.Background(), "POST", "experiments/delete", nil,
				map[string]any{"experiment_id": created.ID}, nil)
		})

		_, err = server.Update(p.UpdateRequest{
			ID: created.ID, Urn: urn, State: created.Properties, Inputs: after, OldInputs: before,
		})
		require.NoError(t, err, "removing a tag must not fail on any server version")

		var got struct {
			Experiment struct {
				Tags []client.KeyValue `json:"tags"`
			} `json:"experiment"`
		}
		require.NoError(t, c.Do(ctx, "GET", "experiments/get",
			url.Values{"experiment_id": {created.ID}}, nil, &got))
		tags := client.KVToMap(got.Experiment.Tags)
		assert.Equal(t, "1", tags["keep"])

		version, _ := c.ServerVersion(ctx)
		v, perr := semver.ParseTolerant(version)
		require.NoError(t, perr, "server version %q", version)
		_, dropped := tags["drop"]
		if v.GTE(semver.MustParse("3.2.0")) {
			assert.False(t, dropped, "MLflow %s has delete-experiment-tag: the tag must be gone", version)
		} else {
			assert.True(t, dropped, "MLflow %s has no delete-experiment-tag: the tag stays", version)
		}
	})
}
