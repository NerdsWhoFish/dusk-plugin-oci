package serve_test

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/NerdsWhoFish/dusk-plugin-sdk/conformance"
	duskv1alpha1 "github.com/NerdsWhoFish/dusk-plugin-sdk/gen/dusk/v1alpha1"

	"github.com/NerdsWhoFish/dusk-plugin-oci/internal/serve"
	"github.com/NerdsWhoFish/dusk-plugin-oci/pkg/registry"
)

// A registry with one repository, one index and one attestation child, which is
// the shape every multi-platform build pushes.
const (
	digest = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
	child  = "sha256:2222222222222222222222222222222222222222222222222222222222222222"

	tags = `{"name":"app","tags":["1.0.0","latest","0.9.0","0.8.0"]}`

	index = `{"schemaVersion":2,"mediaType":"application/vnd.oci.image.index.v1+json","manifests":[
      {"mediaType":"application/vnd.oci.image.manifest.v1+json","digest":"` + child + `","size":2747,
       "platform":{"architecture":"arm64","os":"linux"}},
      {"mediaType":"application/vnd.oci.image.manifest.v1+json","digest":"` + child + `x","size":838,
       "annotations":{"vnd.docker.reference.type":"attestation-manifest"},
       "platform":{"architecture":"unknown","os":"unknown"}}]}`

	image = `{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json",
      "config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":"` + child + `","size":100},
      "layers":[{"mediaType":"application/vnd.oci.image.layer.v1.tar+gzip","digest":"` + child + `","size":900}]}`

	config = `{"created":"2026-08-13T12:00:00Z","architecture":"arm64","os":"linux",
      "config":{"Labels":{"org.opencontainers.image.source":"https://github.com/example/app"}}}`
)

func upstream(t *testing.T) *httptest.Server {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/tags/list"):
			_, _ = io.WriteString(w, tags)
		case strings.Contains(r.URL.Path, "/blobs/"):
			_, _ = io.WriteString(w, config)
		case strings.HasSuffix(r.URL.Path, "/manifests/"+child):
			w.Header().Set("Docker-Content-Digest", child)
			_, _ = io.WriteString(w, image)
		case strings.Contains(r.URL.Path, "/manifests/"):
			w.Header().Set("Docker-Content-Digest", digest)
			_, _ = io.WriteString(w, index)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)

	return server
}

func dial(t *testing.T) duskv1alpha1.PluginServiceClient {
	t.Helper()

	fake := upstream(t)
	host := strings.TrimPrefix(fake.URL, "http://")

	// Not t.TempDir: on macOS its path alone is most of the ~104 byte limit a
	// unix socket address has.
	dir, err := os.MkdirTemp("/tmp", "dpo")
	if err != nil {
		t.Fatalf("temp dir: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	socket := filepath.Join(dir, "s")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}

	server := grpc.NewServer()
	duskv1alpha1.RegisterPluginServiceServer(server, &serve.Server{
		Version: "test",
		Connect: func(settings serve.Settings) *registry.Client {
			opened := serve.Open(settings)
			opened.Host = host
			opened.Scheme = "http"
			opened.HTTP = fake.Client()
			return opened
		},
	})
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)

	conn, err := grpc.NewClient("unix://"+socket, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	return duskv1alpha1.NewPluginServiceClient(conn)
}

func settings(t *testing.T) *structpb.Struct {
	t.Helper()

	built, err := structpb.NewStruct(map[string]any{
		"registry":     "registry.example.com",
		"repositories": "app",
		"namespace":    "example",
		"tag_limit":    float64(2),
	})
	if err != nil {
		t.Fatalf("build the configuration: %v", err)
	}
	return built
}

func described(t *testing.T) *duskv1alpha1.DescribeResponse {
	t.Helper()

	answer, err := dial(t).Describe(context.Background(), &duskv1alpha1.DescribeRequest{})
	if err != nil {
		t.Fatalf("describe: %v", err)
	}
	return answer
}

func TestDescribeConforms(t *testing.T) {
	result := conformance.ValidateDescribe(described(t))
	for _, violation := range result.Violations {
		t.Errorf("%s: %s", violation.Path, violation.Message)
	}
}

func TestDescribeDeclaresOnlyReads(t *testing.T) {
	actions := described(t).GetActions()
	if len(actions) == 0 {
		t.Fatal("declared no actions at all")
	}

	for _, action := range actions {
		if action.GetClass() != duskv1alpha1.ActionClass_ACTION_CLASS_READ_ONLY {
			t.Errorf("%s is class %v, and this plugin observes only: see adr/0003",
				action.GetName(), action.GetClass())
		}
	}
}

func TestDescribeKeepsTheCredentialSensitive(t *testing.T) {
	for _, field := range described(t).GetConfigFields() {
		if field.GetName() == "password" && !field.GetSensitive() {
			t.Error("the password is not marked sensitive, so it would be readable")
		}
	}
}

func TestDescribeQueuesConfigurationsSharingARegistry(t *testing.T) {
	budget := described(t).GetBudget()

	if got := budget.GetKeyFields(); len(got) != 1 || got[0] != "registry" {
		t.Errorf("budget keys are %v, want the registry host", got)
	}
	if budget.GetMaxConcurrent() != 1 {
		t.Errorf("allows %d concurrent runs against one registry, want 1", budget.GetMaxConcurrent())
	}
}

func TestIngestEmitsTheRepositoryAndItsRegistry(t *testing.T) {
	batch := ingest(t)

	kinds := map[string]int{}
	for _, entity := range batch.GetEntities() {
		kinds[entity.GetKind()]++
	}
	if kinds[registry.KindImage] != 1 || kinds[registry.KindRegistry] != 1 {
		t.Fatalf("emitted %v, want one image and one registry", kinds)
	}

	for _, entity := range batch.GetEntities() {
		if entity.GetKind() != registry.KindImage {
			continue
		}

		attributes := entity.GetAttributes().AsMap()
		if got := attributes["tags"]; got != "latest, 1.0.0" {
			t.Errorf("carried %v, want the pinned tag and the highest version", got)
		}
		if got := attributes["tag_count"]; got != float64(4) {
			t.Errorf("reported %v tags in the repository, want 4", got)
		}
		if got := attributes["platforms"]; got != "linux/arm64" {
			t.Errorf("platforms = %v, want the attestation left out", got)
		}
	}
}

func TestIngestSurvivesARegistryThatAnswersNothing(t *testing.T) {
	stream, err := dial(t).Ingest(context.Background(), &duskv1alpha1.IngestRequest{
		Config: &structpb.Struct{},
	})
	if err != nil {
		t.Fatalf("ingest: %v", err)
	}
	if _, err := stream.Recv(); err == nil {
		t.Error("an unconfigured registry ingested successfully")
	}
}

func TestInvokeListsTagsPastTheCap(t *testing.T) {
	answer, err := dial(t).Invoke(context.Background(), &duskv1alpha1.InvokeRequest{
		Ref:    "image:example/app",
		Action: "list_tags",
		Config: settings(t),
	})
	if err != nil {
		t.Fatalf("invoke list_tags: %v", err)
	}
	if !answer.GetOk() {
		t.Fatalf("list_tags refused: %s", answer.GetMessage())
	}

	listed := answer.GetDetail().AsMap()
	if got := listed["total"]; got != float64(4) {
		t.Errorf("listed %v tags, want all 4 rather than the 2 carried", got)
	}
	if len(answer.GetChanged()) != 0 {
		t.Error("a read reported that it changed something")
	}
}

func TestInvokeInspectsATagTheCatalogDoesNotCarry(t *testing.T) {
	answer, err := dial(t).Invoke(context.Background(), &duskv1alpha1.InvokeRequest{
		Ref:    "image:example/app",
		Action: "inspect_tag",
		Params: params(t, map[string]any{"tag": "0.8.0"}),
		Config: settings(t),
	})
	if err != nil {
		t.Fatalf("invoke inspect_tag: %v", err)
	}
	if !answer.GetOk() {
		t.Fatalf("inspect_tag refused: %s", answer.GetMessage())
	}

	read := answer.GetDetail().AsMap()
	if got := read["digest"]; got != digest {
		t.Errorf("digest = %v, want %v", got, digest)
	}
	if got := read["platforms"]; got != "linux/arm64" {
		t.Errorf("platforms = %v, want linux/arm64", got)
	}
}

func TestInvokeRefusesAnActionItDoesNotHave(t *testing.T) {
	_, err := dial(t).Invoke(context.Background(), &duskv1alpha1.InvokeRequest{
		Ref:    "image:example/app",
		Action: "delete_tag",
		Config: settings(t),
	})
	if err == nil {
		t.Fatal("ran an action this plugin does not declare")
	}
	if !strings.Contains(err.Error(), "delete_tag") {
		t.Errorf("the refusal does not name the action: %v", err)
	}
}

func TestDryRunSaysNothingChanges(t *testing.T) {
	answer, err := dial(t).DryRun(context.Background(), &duskv1alpha1.DryRunRequest{
		Ref:    "image:example/app",
		Action: "inspect_tag",
		Params: params(t, map[string]any{"tag": "1.0.0"}),
		Config: settings(t),
	})
	if err != nil {
		t.Fatalf("dry run: %v", err)
	}
	if !answer.GetSupported() {
		t.Fatalf("dry run is unsupported: %s", answer.GetSummary())
	}
	if !strings.Contains(answer.GetSummary(), "Nothing changes") {
		t.Errorf("the preview of a read does not say it changes nothing: %q", answer.GetSummary())
	}
}

func TestValidateConfigNamesTheMissingField(t *testing.T) {
	answer, err := dial(t).ValidateConfig(context.Background(), &duskv1alpha1.ValidateConfigRequest{
		Config: &structpb.Struct{},
	})
	if err != nil {
		t.Fatalf("validate: %v", err)
	}
	if answer.GetOk() {
		t.Fatal("an empty configuration validated")
	}
	if _, named := answer.GetFieldErrors()["registry"]; !named {
		t.Errorf("did not attribute the failure to the registry field: %v", answer.GetFieldErrors())
	}
}

func TestValidateConfigReachesTheRegistry(t *testing.T) {
	answer, err := dial(t).ValidateConfig(context.Background(), &duskv1alpha1.ValidateConfigRequest{
		Config: settings(t),
	})
	if err != nil {
		t.Fatalf("validate: %v", err)
	}
	if !answer.GetOk() {
		t.Fatalf("a working configuration failed validation: %s", answer.GetMessage())
	}
}

func ingest(t *testing.T) *duskv1alpha1.IngestBatch {
	t.Helper()

	stream, err := dial(t).Ingest(context.Background(), &duskv1alpha1.IngestRequest{Config: settings(t)})
	if err != nil {
		t.Fatalf("ingest: %v", err)
	}

	answer, err := stream.Recv()
	if err != nil {
		t.Fatalf("receive the batch: %v", err)
	}
	return answer.GetBatch()
}

func params(t *testing.T, fields map[string]any) *structpb.Struct {
	t.Helper()

	built, err := structpb.NewStruct(fields)
	if err != nil {
		t.Fatalf("build the params: %v", err)
	}
	return built
}
