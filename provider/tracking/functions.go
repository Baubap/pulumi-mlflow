package tracking

import (
	"context"
	"fmt"
	"net/http"
	"net/url"

	"github.com/pulumi/pulumi-go-provider/infer"

	"github.com/Baubap/pulumi-mlflow/provider/client"
)

// ExperimentResult is the shape returned by the experiment data-source functions.
type ExperimentResult struct {
	// Server-assigned unique identifier of the experiment.
	ExperimentID string `pulumi:"experimentId"`
	// Name of the experiment.
	Name string `pulumi:"name"`
	// Artifact storage location of the experiment.
	ArtifactLocation string `pulumi:"artifactLocation"`
	// Lifecycle stage: "active" or "deleted".
	LifecycleStage string `pulumi:"lifecycleStage"`
	// Key/value tags attached to the experiment.
	Tags map[string]string `pulumi:"tags"`
}

func resultFromDTO(d *experimentDTO) ExperimentResult {
	return ExperimentResult{
		ExperimentID:     d.ExperimentID,
		Name:             d.Name,
		ArtifactLocation: d.ArtifactLocation,
		LifecycleStage:   d.LifecycleStage,
		Tags:             client.KVToMap(d.Tags),
	}
}

// GetExperiment looks up an experiment by its ID.
type GetExperiment struct{}

// GetExperimentArgs are the inputs to getExperiment.
type GetExperimentArgs struct {
	// ID of the experiment to look up.
	ExperimentID string `pulumi:"experimentId"`
}

// Annotate names the function getExperiment in the "index" module.
func (g *GetExperiment) Annotate(a infer.Annotator) {
	a.SetToken("index", "getExperiment")
	a.Describe(g, getExperimentDesc)
}

// Invoke resolves the experiment by ID.
func (GetExperiment) Invoke(
	ctx context.Context, req infer.FunctionRequest[GetExperimentArgs],
) (infer.FunctionResponse[ExperimentResult], error) {
	cl := infer.GetConfig[client.Config](ctx).Client()
	dto, err := fetchExperiment(ctx, cl, req.Input.ExperimentID)
	if err != nil {
		return infer.FunctionResponse[ExperimentResult]{}, err
	}
	return infer.FunctionResponse[ExperimentResult]{Output: resultFromDTO(dto)}, nil
}

// GetExperimentByName looks up an experiment by its name.
type GetExperimentByName struct{}

// GetExperimentByNameArgs are the inputs to getExperimentByName.
type GetExperimentByNameArgs struct {
	// Name of the experiment to look up.
	Name string `pulumi:"name"`
}

// Annotate names the function getExperimentByName in the "index" module.
func (g *GetExperimentByName) Annotate(a infer.Annotator) {
	a.SetToken("index", "getExperimentByName")
	a.Describe(g, getExperimentByNameDesc)
}

// Invoke resolves the experiment by name.
func (GetExperimentByName) Invoke(
	ctx context.Context, req infer.FunctionRequest[GetExperimentByNameArgs],
) (infer.FunctionResponse[ExperimentResult], error) {
	cl := infer.GetConfig[client.Config](ctx).Client()
	q := url.Values{}
	q.Set("experiment_name", req.Input.Name)
	var resp struct {
		Experiment experimentDTO `json:"experiment"`
	}
	if err := cl.Do(ctx, http.MethodGet, "experiments/get-by-name", q, nil, &resp); err != nil {
		return infer.FunctionResponse[ExperimentResult]{}, err
	}
	return infer.FunctionResponse[ExperimentResult]{Output: resultFromDTO(&resp.Experiment)}, nil
}

// SearchExperiments searches experiments with an optional filter.
type SearchExperiments struct{}

// SearchExperimentsArgs are the inputs to searchExperiments.
type SearchExperimentsArgs struct {
	// MLflow filter expression, e.g. `tags.team = "ml"`. Empty returns all.
	Filter *string `pulumi:"filter,optional"`
	// Maximum number of experiments to return. Unset returns every match.
	MaxResults *int `pulumi:"maxResults,optional"`
}

// SearchExperimentsResult is the output of searchExperiments.
type SearchExperimentsResult struct {
	// The experiments matching the search.
	Experiments []ExperimentResult `pulumi:"experiments"`
}

// Annotate names the function searchExperiments in the "index" module.
func (g *SearchExperiments) Annotate(a infer.Annotator) {
	a.SetToken("index", "searchExperiments")
	a.Describe(g, searchExperimentsDesc)
}

// searchPageSize is how many experiments one experiments/search call asks for.
const searchPageSize = 1000

// Invoke runs the experiment search.
func (SearchExperiments) Invoke(
	ctx context.Context, req infer.FunctionRequest[SearchExperimentsArgs],
) (infer.FunctionResponse[SearchExperimentsResult], error) {
	cl := infer.GetConfig[client.Config](ctx).Client()
	body := map[string]any{}
	if req.Input.Filter != nil && *req.Input.Filter != "" {
		body["filter"] = *req.Input.Filter
	}
	// MLflow requires max_results on this endpoint (a missing value is read as
	// 0 and rejected), so the provider always sends one and follows the page
	// tokens: every match when maxResults is unset, at most maxResults otherwise.
	limit := 0 // 0: no limit
	if req.Input.MaxResults != nil {
		if limit = *req.Input.MaxResults; limit < 1 {
			return infer.FunctionResponse[SearchExperimentsResult]{},
				fmt.Errorf("maxResults must be a positive integer, got %d", limit)
		}
	}
	out := SearchExperimentsResult{Experiments: []ExperimentResult{}}
	for limit == 0 || len(out.Experiments) < limit {
		page := searchPageSize
		if limit > 0 && limit-len(out.Experiments) < page {
			page = limit - len(out.Experiments)
		}
		body["max_results"] = page
		var resp struct {
			Experiments   []experimentDTO `json:"experiments"`
			NextPageToken string          `json:"next_page_token"`
		}
		if err := cl.Do(ctx, http.MethodPost, "experiments/search", nil, body, &resp); err != nil {
			return infer.FunctionResponse[SearchExperimentsResult]{}, err
		}
		for i := range resp.Experiments {
			out.Experiments = append(out.Experiments, resultFromDTO(&resp.Experiments[i]))
		}
		if resp.NextPageToken == "" {
			break
		}
		body["page_token"] = resp.NextPageToken
	}
	return infer.FunctionResponse[SearchExperimentsResult]{Output: out}, nil
}
