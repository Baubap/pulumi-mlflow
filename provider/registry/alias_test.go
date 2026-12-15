package registry

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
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

// aliasErrServer answers every alias lookup with one fixed MLflow error
// envelope, copied from what a real MLflow 3.18.1 server returns.
func aliasErrServer(t *testing.T, status int, code, message string) integration.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/2.0/mlflow/registered-models/alias", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]string{"error_code": code, "message": message})
	})
	fake := httptest.NewServer(mux)
	t.Cleanup(fake.Close)

	prov, err := infer.NewProviderBuilder().
		WithConfig(infer.Config(&client.Config{})).
		WithResources(Resources()...).
		Build()
	require.NoError(t, err)
	s, err := integration.NewServer(t.Context(), "mlflow", semver.Version{Minor: 1},
		integration.WithProvider(prov))
	require.NoError(t, err)
	require.NoError(t, s.Configure(p.ConfigureRequest{
		Args: propMap(map[string]any{"trackingUri": fake.URL}),
	}))
	return s
}

// TestRegisteredModelAliasReadGone: an alias removed outside Pulumi (or whose
// model was removed) must read back as "gone" so a refresh drops it from state
// instead of failing. MLflow reports a missing alias as INVALID_PARAMETER_VALUE,
// the same code it uses for a malformed alias name, which must stay an error.
func TestRegisteredModelAliasReadGone(t *testing.T) {
	cases := []struct {
		name          string
		status        int
		code, message string
		wantGone      bool
	}{
		{
			name:   "alias deleted, model still exists",
			status: http.StatusBadRequest, code: "INVALID_PARAMETER_VALUE",
			message:  "Registered model alias champion not found.",
			wantGone: true,
		},
		{
			name:   "model deleted",
			status: http.StatusNotFound, code: "RESOURCE_DOES_NOT_EXIST",
			message:  "Registered Model with name=fraud-detector not found",
			wantGone: true,
		},
		{
			name:   "malformed alias name",
			status: http.StatusBadRequest, code: "INVALID_PARAMETER_VALUE",
			message: "Invalid alias name: 'bad alias!'. Names may only contain alphanumerics, " +
				"underscores (_), and dashes (-).",
			wantGone: false,
		},
		{
			name:   "server error",
			status: http.StatusInternalServerError, code: "INTERNAL_ERROR",
			message:  "database is locked",
			wantGone: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := aliasErrServer(t, tc.status, tc.code, tc.message)
			resp, err := s.Read(p.ReadRequest{
				ID:  "fraud-detector/champion",
				Urn: presource.NewURN("test", "test", "", "mlflow:registry:RegisteredModelAlias", "champion"),
				Properties: propMap(map[string]any{
					"modelName": "fraud-detector", "alias": "champion", "version": "1",
				}),
			})
			if tc.wantGone {
				require.NoError(t, err)
				assert.Empty(t, resp.ID, "a missing alias must be reported as deleted")
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.message)
		})
	}
}
