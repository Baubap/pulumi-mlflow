package registry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	p "github.com/pulumi/pulumi-go-provider"
	"github.com/pulumi/pulumi-go-provider/infer"

	"github.com/Baubap/pulumi-mlflow/provider/client"
)

// ModelVersionPromotion copies a model version from one MLflow tracking server
// to another (for example testing to production), together with its artifacts,
// so the destination holds its own copy and no longer depends on the source.
//
// It runs against the destination server (the provider's own connection) and
// reads the source through sourceTrackingUri. Metadata travels over the MLflow
// REST API; artifact files are copied by a backend chosen from the artifact
// URIs (see copyArtifacts).
//
// A promotion is a one-time copy, not a mirror: creating it copies, deleting it
// leaves the destination untouched, and replacing it copies again into a new
// destination version.
type ModelVersionPromotion struct{}

// ModelVersionPromotionArgs are the inputs for a ModelVersionPromotion.
type ModelVersionPromotionArgs struct {
	SourceTrackingUri string  `pulumi:"sourceTrackingUri" provider:"replaceOnChanges"`
	SourceName        string  `pulumi:"sourceName" provider:"replaceOnChanges"`
	SourceVersion     string  `pulumi:"sourceVersion" provider:"replaceOnChanges"`
	DestName          *string `pulumi:"destName,optional" provider:"replaceOnChanges"`
	DestExperiment    *string `pulumi:"destExperiment,optional" provider:"replaceOnChanges"`
	CopyRunData       *bool   `pulumi:"copyRunData,optional"`

	// Credentials for the source server. They are only used while copying, so
	// changing them updates the resource in place and copies nothing.
	SourceToken              *string `pulumi:"sourceToken,optional" provider:"secret"`
	SourceUsername           *string `pulumi:"sourceUsername,optional"`
	SourcePassword           *string `pulumi:"sourcePassword,optional" provider:"secret"`
	SourceInsecureSkipVerify *bool   `pulumi:"sourceInsecureSkipVerify,optional"`
}

// Annotate documents the inputs.
func (a *ModelVersionPromotionArgs) Annotate(an infer.Annotator) {
	an.Describe(&a.SourceTrackingUri, "URL of the MLflow tracking server to copy from, e.g. "+
		"`https://mlflow-test.example.com`. Changing it replaces the resource.")
	an.Describe(&a.SourceName, "Name of the registered model on the source server. Changing it replaces the resource.")
	an.Describe(&a.SourceVersion, "Version of that model to copy. Changing it replaces the resource, which copies "+
		"the new version into a new destination version.")
	an.Describe(&a.DestName, "Name of the registered model on the destination server. Defaults to `sourceName`. "+
		"The model is created if it does not exist. Changing it replaces the resource.")
	an.Describe(&a.DestExperiment, "Name of the destination experiment that holds the run the artifacts are copied "+
		"under. Defaults to the name of the source run's experiment, or `promoted-models` when the source version "+
		"has no run. The experiment is created if it does not exist. Changing it replaces the resource.")
	an.Describe(&a.CopyRunData, "Copy the source run's parameters, latest metric values and tags onto the "+
		"destination run. Defaults to `true`. Tags MLflow sets itself (`mlflow.*`) are not copied.")
	an.Describe(&a.SourceToken, "Bearer token for the source server. Takes precedence over "+
		"`sourceUsername`/`sourcePassword`. Leave all three unset for a source without authentication.")
	an.Describe(&a.SourceUsername, "Username for HTTP basic authentication against the source server.")
	an.Describe(&a.SourcePassword, "Password for HTTP basic authentication against the source server.")
	an.Describe(&a.SourceInsecureSkipVerify, "Skip TLS certificate verification when connecting to the source "+
		"server. Not recommended in production.")
}

// ModelVersionPromotionState is the persisted state for a ModelVersionPromotion.
type ModelVersionPromotionState struct {
	ModelVersionPromotionArgs
	DestVersion string `pulumi:"destVersion"`
	DestRunId   string `pulumi:"destRunId"`
	DestSource  string `pulumi:"destSource"`
}

// Annotate documents the outputs.
func (s *ModelVersionPromotionState) Annotate(an infer.Annotator) {
	an.Describe(&s.DestVersion, "Version number the destination registry gave the copy. Point a "+
		"`RegisteredModelAlias` at it to promote.")
	an.Describe(&s.DestRunId, "ID of the run created on the destination to hold the copied artifacts.")
	an.Describe(&s.DestSource, "Artifact URI of the copied model on the destination.")
}

const modelVersionPromotionDesc = "Copies a model version from one MLflow tracking server to another (for example " +
	"testing to production), **together with its artifacts**, so the destination holds its own copy and deleting " +
	"the source cannot break it.\n\n" +
	"The resource runs against the **destination** server (the provider it is created with) and reads the source " +
	"through `sourceTrackingUri`. On create it reads the source version and its run, creates a run on the " +
	"destination under `destExperiment`, copies parameters, metrics and tags onto it, copies the artifact files, " +
	"and registers a new version of `destName` that points at the copy. The new version number is returned as " +
	"`destVersion`; point a `RegisteredModelAlias` at it to promote.\n\n" +
	"**A promotion is a one-time copy, not a mirror.**\n\n" +
	"- Deleting the resource leaves the destination version, its run and its artifacts in place.\n" +
	"- Replacing it (a change of source, version, `destName` or `destExperiment`) copies again into a **new** " +
	"destination version. The earlier one stays.\n" +
	"- Changing the source credentials or `copyRunData` updates the resource in place and copies nothing.\n" +
	"- Later changes to the source version are not picked up.\n\n" +
	"**Artifact storage.** The copy backend follows the artifact locations MLflow reports:\n\n" +
	"- `s3://` on both servers: objects are copied inside S3 and never pass through the machine running Pulumi. " +
	"That machine needs AWS credentials that can read the source bucket and write the destination one. An object " +
	"larger than 5 GB is rejected.\n" +
	"- `mlflow-artifacts:/` (a server that proxies artifacts, the MLflow default): files are streamed through the " +
	"tracking servers, with no cloud credentials.\n" +
	"- One of each: files are streamed through the machine running Pulumi.\n\n" +
	"Other locations (`gs://`, Azure, local paths) are not supported and fail before anything is created. Versions " +
	"registered from an MLflow 3 logged model (`models:/m-...`) are supported: their files are read from the " +
	"logged model's artifact location.\n\n" +
	"{{% examples %}}\n## Example Usage\n{{% example %}}\n" +
	"{{< chooser language \"typescript,python\" >}}\n" +
	"{{% choosable language typescript %}}\n" +
	"```typescript\nimport * as pulumi from \"@pulumi/pulumi\";\nimport * as mlflow from \"@baubap/mlflow\";\n\n" +
	"const config = new pulumi.Config();\n" +
	"const prod = new mlflow.Provider(\"prod\", { trackingUri: \"https://mlflow-prod.example.com\" });\n\n" +
	"const promoted = new mlflow.registry.ModelVersionPromotion(\"fraud-v3\", {\n" +
	"    sourceTrackingUri: \"https://mlflow-test.example.com\",\n" +
	"    sourceToken: config.requireSecret(\"testToken\"),\n" +
	"    sourceName: \"fraud-detector\",\n    sourceVersion: \"3\",\n}, { provider: prod });\n\n" +
	"new mlflow.registry.RegisteredModelAlias(\"fraud-champion\", {\n" +
	"    modelName: \"fraud-detector\", alias: \"champion\", version: promoted.destVersion,\n" +
	"}, { provider: prod });\n```\n" +
	"{{% /choosable %}}\n" +
	"{{% choosable language python %}}\n" +
	"```python\nimport pulumi\nimport baubap_mlflow as mlflow\n\n" +
	"config = pulumi.Config()\n" +
	"prod = mlflow.Provider(\"prod\", tracking_uri=\"https://mlflow-prod.example.com\")\n\n" +
	"promoted = mlflow.registry.ModelVersionPromotion(\"fraud-v3\",\n" +
	"    source_tracking_uri=\"https://mlflow-test.example.com\",\n" +
	"    source_token=config.require_secret(\"testToken\"),\n" +
	"    source_name=\"fraud-detector\",\n    source_version=\"3\",\n" +
	"    opts=pulumi.ResourceOptions(provider=prod))\n\n" +
	"mlflow.registry.RegisteredModelAlias(\"fraud-champion\",\n" +
	"    model_name=\"fraud-detector\", alias=\"champion\", version=promoted.dest_version,\n" +
	"    opts=pulumi.ResourceOptions(provider=prod))\n```\n" +
	"{{% /choosable %}}\n" +
	"{{< /chooser >}}\n{{% /example %}}\n{{% /examples %}}\n\n" +
	"## Import\n\nA version that was promoted by this resource can be imported by its destination name and " +
	"version. The source is read back from the tags the promotion left on the destination run.\n\n" +
	"```sh\npulumi import mlflow:registry:ModelVersionPromotion fraud-v3 <destName>/<destVersion>\n```"

// Tags the promotion leaves on the destination run. They record where the copy
// came from, and are what an import reads the inputs back from.
const (
	tagPromotedFrom        = "promoted_from"
	tagPromotedFromModel   = "promoted_from_model"
	tagPromotedFromVersion = "promoted_from_version"
)

// defaultPromotionExperiment holds promoted runs whose source version has no run.
const defaultPromotionExperiment = "promoted-models"

// Annotate places the resource in the "registry" module.
func (r *ModelVersionPromotion) Annotate(a infer.Annotator) {
	a.SetToken("registry", "ModelVersionPromotion")
	a.Describe(r, modelVersionPromotionDesc)
}

func promotionID(destName, destVersion string) string { return destName + "/" + destVersion }

func (a ModelVersionPromotionArgs) destName() string {
	if d := deref(a.DestName); d != "" {
		return d
	}
	return a.SourceName
}

func (a ModelVersionPromotionArgs) sourceClient() (*client.Client, error) {
	insecure := a.SourceInsecureSkipVerify != nil && *a.SourceInsecureSkipVerify
	c, err := client.NewClient(a.SourceTrackingUri, deref(a.SourceUsername), deref(a.SourcePassword),
		deref(a.SourceToken), insecure)
	if err != nil {
		return nil, fmt.Errorf("source server: %w", err)
	}
	return c, nil
}

// Create copies the source version, with its artifacts, to the destination.
func (ModelVersionPromotion) Create(
	ctx context.Context, req infer.CreateRequest[ModelVersionPromotionArgs],
) (resp infer.CreateResponse[ModelVersionPromotionState], err error) {
	in := req.Inputs
	if req.DryRun {
		return infer.CreateResponse[ModelVersionPromotionState]{
			Output: ModelVersionPromotionState{ModelVersionPromotionArgs: in},
		}, nil
	}
	fail := func(format string, args ...any) (infer.CreateResponse[ModelVersionPromotionState], error) {
		return infer.CreateResponse[ModelVersionPromotionState]{}, fmt.Errorf(format, args...)
	}

	dst := infer.GetConfig[client.Config](ctx).Client()
	src, err := in.sourceClient()
	if err != nil {
		return fail("%w", err)
	}

	// 1. Read the source: the version, where its files live, and its run.
	srcMv, err := getModelVersion(ctx, src, in.SourceName, in.SourceVersion)
	if err != nil {
		return fail("reading source model version %s/%s: %w", in.SourceName, in.SourceVersion, err)
	}
	srcArtifacts, err := sourceArtifactURI(ctx, src, srcMv)
	if err != nil {
		return fail("locating the artifacts of %s/%s: %w", in.SourceName, in.SourceVersion, err)
	}
	var srcRun *runDTO
	if srcMv.RunID != "" {
		srcRun, err = getRun(ctx, src, srcMv.RunID)
		if err != nil && !errors.Is(err, client.ErrNotFound) {
			return fail("reading source run %s: %w", srcMv.RunID, err)
		}
	}

	// 2. Resolve the destination experiment, and check the artifacts can be
	//    copied between the two stores before creating a run.
	destExpName := defaultPromotionExperiment
	if name := deref(in.DestExperiment); name != "" {
		destExpName = name
	} else if srcRun != nil {
		if exp, err := getExperiment(ctx, src, srcRun.Info.ExperimentID); err == nil && exp.Name != "" {
			destExpName = exp.Name
		}
	}
	destExp, err := getOrCreateExperiment(ctx, dst, destExpName)
	if err != nil {
		return fail("destination experiment %q: %w", destExpName, err)
	}
	if destExp.ArtifactLocation != "" {
		if err := checkCopySchemes(uriScheme(srcArtifacts), uriScheme(destExp.ArtifactLocation)); err != nil {
			return fail("%w", err)
		}
	}

	// 3. Create the destination run. From here on a failure removes it again, so
	//    a retry does not pile up half-made runs.
	runTags := map[string]string{
		tagPromotedFrom:        in.SourceTrackingUri,
		tagPromotedFromModel:   in.SourceName,
		tagPromotedFromVersion: in.SourceVersion,
	}
	runName := ""
	if srcRun != nil {
		runName = srcRun.Info.RunName
	}
	destRun, err := createRun(ctx, dst, destExp.ExperimentID, runName, runTags)
	if err != nil {
		return fail("creating destination run: %w", err)
	}
	destRunID := destRun.Info.RunID
	defer func() {
		if err != nil {
			discardRun(dst, destRunID)
		}
	}()

	if (in.CopyRunData == nil || *in.CopyRunData) && srcRun != nil {
		if err = logRunData(ctx, dst, destRunID, srcRun.Data); err != nil {
			return fail("copying run data: %w", err)
		}
	}

	// 4. Copy the files under the destination run, keeping the model's path
	//    inside the run (for example ".../artifacts/model").
	destSource := joinKey(destRun.Info.ArtifactURI, modelSubPath(srcMv, srcRun))
	n, err := copyArtifactsFn(ctx, src, dst, srcArtifacts, destSource)
	if err != nil {
		return fail("copying artifacts from %s to %s: %w", srcArtifacts, destSource, err)
	}
	p.GetLogger(ctx).Infof("copied %d artifact files to %s", n, destSource)
	if err = finishRun(ctx, dst, destRunID); err != nil {
		return fail("finishing destination run %s: %w", destRunID, err)
	}

	// 5. Register the copy as a new version of the destination model.
	destName := in.destName()
	if err = ensureRegisteredModel(ctx, dst, destName); err != nil {
		return fail("destination registered model %q: %w", destName, err)
	}
	created, err := createModelVersion(ctx, dst, destName, destSource, destRunID, sourceRunLink(in, srcRun), srcMv.Tags)
	if err != nil {
		return fail("creating destination model version: %w", err)
	}
	destMv, err := waitModelVersionReady(ctx, dst, destName, created.Version)
	if err != nil {
		return fail("waiting for destination model version %s/%s: %w", destName, created.Version, err)
	}

	return infer.CreateResponse[ModelVersionPromotionState]{
		ID: promotionID(destName, destMv.Version),
		Output: ModelVersionPromotionState{
			ModelVersionPromotionArgs: in,
			DestVersion:               destMv.Version,
			DestRunId:                 destRunID,
			DestSource:                destSource,
		},
	}, nil
}

// Read confirms the promoted version still exists on the destination. With no
// saved state (an import) it rebuilds the inputs from the tags the promotion
// left on the destination run.
func (ModelVersionPromotion) Read(
	ctx context.Context, req infer.ReadRequest[ModelVersionPromotionArgs, ModelVersionPromotionState],
) (infer.ReadResponse[ModelVersionPromotionArgs, ModelVersionPromotionState], error) {
	type response = infer.ReadResponse[ModelVersionPromotionArgs, ModelVersionPromotionState]
	dst := infer.GetConfig[client.Config](ctx).Client()
	st := req.State

	destName, destVersion := st.destName(), st.DestVersion
	importing := destVersion == ""
	if importing {
		var ok bool
		if destName, destVersion, ok = parseModelVersionID(req.ID); !ok {
			return response{}, fmt.Errorf("invalid promotion id %q, want <destName>/<destVersion>", req.ID)
		}
	}

	mv, err := getModelVersion(ctx, dst, destName, destVersion)
	if err != nil {
		if errors.Is(err, client.ErrNotFound) {
			return response{}, nil
		}
		return response{}, err
	}
	if !importing {
		return response{ID: req.ID, Inputs: req.Inputs, State: st}, nil
	}

	// Import: the destination run records where the copy came from.
	if mv.RunID == "" {
		return response{}, fmt.Errorf("model version %s/%s has no run: it was not created by a "+
			"ModelVersionPromotion", destName, destVersion)
	}
	run, err := getRun(ctx, dst, mv.RunID)
	if err != nil {
		return response{}, fmt.Errorf("reading destination run %s: %w", mv.RunID, err)
	}
	tags := client.KVToMap(run.Data.Tags)
	in := ModelVersionPromotionArgs{
		SourceTrackingUri: tags[tagPromotedFrom],
		SourceName:        tags[tagPromotedFromModel],
		SourceVersion:     tags[tagPromotedFromVersion],
	}
	if in.SourceTrackingUri == "" || in.SourceName == "" || in.SourceVersion == "" {
		return response{}, fmt.Errorf("run %s of model version %s/%s has no %s tags: it was not created by a "+
			"ModelVersionPromotion", mv.RunID, destName, destVersion, tagPromotedFrom)
	}
	if destName != in.SourceName {
		in.DestName = &destName
	}
	return response{
		ID:     promotionID(destName, destVersion),
		Inputs: in,
		State: ModelVersionPromotionState{
			ModelVersionPromotionArgs: in,
			DestVersion:               mv.Version,
			DestRunId:                 mv.RunID,
			DestSource:                mv.Source,
		},
	}, nil
}

// Update records inputs that do not identify the copy: the source credentials
// and copyRunData. Nothing is copied again. Without it every change would be a
// replacement, and rotating a token would promote the model a second time.
func (ModelVersionPromotion) Update(
	_ context.Context, req infer.UpdateRequest[ModelVersionPromotionArgs, ModelVersionPromotionState],
) (infer.UpdateResponse[ModelVersionPromotionState], error) {
	state := req.State
	state.ModelVersionPromotionArgs = req.Inputs
	return infer.UpdateResponse[ModelVersionPromotionState]{Output: state}, nil
}

// Delete is a no-op: the promoted version, its run and its artifacts stay on the
// destination on purpose. Destroying a promotion must not delete production.
func (ModelVersionPromotion) Delete(
	_ context.Context, _ infer.DeleteRequest[ModelVersionPromotionState],
) (infer.DeleteResponse, error) {
	return infer.DeleteResponse{}, nil
}

// sourceArtifactURI returns where the source version's files are stored. That
// is its `source`, except for a version registered from an MLflow 3 logged
// model, whose source is "models:/<model_id>": there the files live at the
// logged model's artifact location.
func sourceArtifactURI(ctx context.Context, src *client.Client, mv *modelVersionDTO) (string, error) {
	if uriScheme(mv.Source) != schemeModels {
		return mv.Source, nil
	}
	modelID := strings.Trim(strings.TrimPrefix(mv.Source, schemeModels+":"), "/")
	if modelID == "" || strings.Contains(modelID, "/") {
		return "", fmt.Errorf("source %q is not a logged model reference (models:/<model_id>)", mv.Source)
	}
	var resp struct {
		Model struct {
			Info struct {
				ArtifactURI string `json:"artifact_uri"`
			} `json:"info"`
		} `json:"model"`
	}
	if err := src.Do(ctx, http.MethodGet, "logged-models/"+url.PathEscape(modelID), nil, nil, &resp); err != nil {
		return "", fmt.Errorf("reading logged model %s: %w", modelID, err)
	}
	if resp.Model.Info.ArtifactURI == "" {
		return "", fmt.Errorf("logged model %s has no artifact location", modelID)
	}
	return resp.Model.Info.ArtifactURI, nil
}

// modelSubPath is the model's directory under the destination run's artifact
// root: the same path it had under the source run when it lived there, and
// "model" otherwise.
func modelSubPath(mv *modelVersionDTO, run *runDTO) string {
	if run != nil && run.Info.ArtifactURI != "" {
		root := strings.TrimRight(run.Info.ArtifactURI, "/") + "/"
		if rel := strings.Trim(strings.TrimPrefix(mv.Source, root), "/"); rel != "" && strings.HasPrefix(mv.Source, root) {
			return rel
		}
	}
	return "model"
}

// sourceRunLink is a link to the source run in the source server's UI, or ""
// when the source version has no run.
func sourceRunLink(in ModelVersionPromotionArgs, run *runDTO) string {
	if run == nil || run.Info.RunID == "" {
		return ""
	}
	return strings.TrimRight(in.SourceTrackingUri, "/") +
		"/#/experiments/" + run.Info.ExperimentID + "/runs/" + run.Info.RunID
}

// ---- MLflow REST helpers used by the promotion --------------------------------

// log-batch limits (mlflow/utils/validation.py): at most 100 params and 100
// tags per call, 1000 metrics, and 1000 entities in total.
const (
	maxParamsTagsPerBatch = 100
	maxMetricsPerBatch    = 1000
)

type runInfoDTO struct {
	RunID        string `json:"run_id"`
	RunName      string `json:"run_name"`
	ExperimentID string `json:"experiment_id"`
	ArtifactURI  string `json:"artifact_uri"`
	Status       string `json:"status"`
}

// metricDTO keeps the value as raw JSON: MLflow writes NaN and the infinities as
// strings ("NaN", "Infinity"), which a float64 cannot decode, and accepts the
// same form back.
type metricDTO struct {
	Key       string          `json:"key"`
	Value     json.RawMessage `json:"value"`
	Timestamp int64           `json:"timestamp"`
	Step      int64           `json:"step"`
}

type runDataDTO struct {
	Metrics []metricDTO       `json:"metrics"`
	Params  []client.KeyValue `json:"params"`
	Tags    []client.KeyValue `json:"tags"`
}

type runDTO struct {
	Info runInfoDTO `json:"info"`
	Data runDataDTO `json:"data"`
}

type promotionExperimentDTO struct {
	ExperimentID     string `json:"experiment_id"`
	Name             string `json:"name"`
	ArtifactLocation string `json:"artifact_location"`
	LifecycleStage   string `json:"lifecycle_stage"`
}

func getRun(ctx context.Context, api *client.Client, runID string) (*runDTO, error) {
	q := url.Values{"run_id": {runID}}
	var resp struct {
		Run runDTO `json:"run"`
	}
	if err := api.Do(ctx, http.MethodGet, "runs/get", q, nil, &resp); err != nil {
		return nil, err
	}
	return &resp.Run, nil
}

func getExperiment(ctx context.Context, api *client.Client, experimentID string) (*promotionExperimentDTO, error) {
	q := url.Values{"experiment_id": {experimentID}}
	var resp struct {
		Experiment promotionExperimentDTO `json:"experiment"`
	}
	if err := api.Do(ctx, http.MethodGet, "experiments/get", q, nil, &resp); err != nil {
		return nil, err
	}
	return &resp.Experiment, nil
}

// getOrCreateExperiment returns the active experiment called name, creating it
// when there is none.
func getOrCreateExperiment(ctx context.Context, api *client.Client, name string) (*promotionExperimentDTO, error) {
	q := url.Values{"experiment_name": {name}}
	var got struct {
		Experiment promotionExperimentDTO `json:"experiment"`
	}
	err := api.Do(ctx, http.MethodGet, "experiments/get-by-name", q, nil, &got)
	switch {
	case err == nil && got.Experiment.LifecycleStage == "deleted":
		return nil, fmt.Errorf("it exists but is deleted; restore it or choose another destExperiment")
	case err == nil && got.Experiment.ExperimentID != "":
		return &got.Experiment, nil
	case err != nil && !errors.Is(err, client.ErrNotFound):
		return nil, err
	}
	var created struct {
		ExperimentID string `json:"experiment_id"`
	}
	if err := api.Do(ctx, http.MethodPost, "experiments/create", nil, map[string]any{"name": name}, &created); err != nil {
		return nil, err
	}
	return getExperiment(ctx, api, created.ExperimentID)
}

func createRun(
	ctx context.Context, api *client.Client, experimentID, runName string, tags map[string]string,
) (*runDTO, error) {
	body := map[string]any{"experiment_id": experimentID, "start_time": time.Now().UnixMilli()}
	if runName != "" {
		body["run_name"] = runName
	}
	if len(tags) > 0 {
		body["tags"] = client.TagsToKV(tags)
	}
	var resp struct {
		Run runDTO `json:"run"`
	}
	if err := api.Do(ctx, http.MethodPost, "runs/create", nil, body, &resp); err != nil {
		return nil, err
	}
	return &resp.Run, nil
}

// finishRun closes the destination run. A run left open shows as still running
// in the MLflow UI forever.
func finishRun(ctx context.Context, api *client.Client, runID string) error {
	return api.Do(ctx, http.MethodPost, "runs/update", nil,
		map[string]any{"run_id": runID, "status": "FINISHED", "end_time": time.Now().UnixMilli()}, nil)
}

// discardRun removes a destination run whose promotion failed. It is best
// effort and uses its own context, since the failure may be a cancelled one.
// Files already copied under the run are not removed.
func discardRun(api *client.Client, runID string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_ = api.Do(ctx, http.MethodPost, "runs/delete", nil, map[string]any{"run_id": runID}, nil)
}

// logRunData copies params, the latest value of each metric, and user tags onto
// a run, in batches within the log-batch limits. MLflow's own tags (mlflow.*)
// describe the source run (its user, source file, logged models) and are left
// out: on the destination they would point at things that are not there.
func logRunData(ctx context.Context, api *client.Client, runID string, data runDataDTO) error {
	var tags []client.KeyValue
	for _, t := range data.Tags {
		if !strings.HasPrefix(t.Key, "mlflow.") {
			tags = append(tags, t)
		}
	}
	send := func(field string, items any) error {
		return api.Do(ctx, http.MethodPost, "runs/log-batch", nil, map[string]any{"run_id": runID, field: items}, nil)
	}
	for i := 0; i < len(data.Params); i += maxParamsTagsPerBatch {
		if err := send("params", data.Params[i:min(i+maxParamsTagsPerBatch, len(data.Params))]); err != nil {
			return err
		}
	}
	for i := 0; i < len(tags); i += maxParamsTagsPerBatch {
		if err := send("tags", tags[i:min(i+maxParamsTagsPerBatch, len(tags))]); err != nil {
			return err
		}
	}
	for i := 0; i < len(data.Metrics); i += maxMetricsPerBatch {
		if err := send("metrics", data.Metrics[i:min(i+maxMetricsPerBatch, len(data.Metrics))]); err != nil {
			return err
		}
	}
	return nil
}

func ensureRegisteredModel(ctx context.Context, api *client.Client, name string) error {
	err := api.Do(ctx, http.MethodPost, "registered-models/create", nil, map[string]any{"name": name}, nil)
	if err != nil && errors.Is(err, client.ErrAlreadyExists) {
		return nil
	}
	return err
}

func createModelVersion(
	ctx context.Context, api *client.Client, name, source, runID, runLink string, tags []client.KeyValue,
) (*modelVersionDTO, error) {
	body := map[string]any{"name": name, "source": source}
	if runID != "" {
		body["run_id"] = runID
	}
	if runLink != "" {
		body["run_link"] = runLink
	}
	if len(tags) > 0 {
		body["tags"] = tags
	}
	var resp struct {
		ModelVersion modelVersionDTO `json:"model_version"`
	}
	if err := api.Do(ctx, http.MethodPost, "model-versions/create", nil, body, &resp); err != nil {
		return nil, err
	}
	return &resp.ModelVersion, nil
}
