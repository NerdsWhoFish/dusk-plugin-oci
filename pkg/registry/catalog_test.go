package registry_test

import (
	"context"
	"net/url"
	"strings"
	"testing"

	duskv1alpha1 "github.com/NerdsWhoFish/dusk-plugin-sdk/gen/dusk/v1alpha1"

	"github.com/NerdsWhoFish/dusk-plugin-oci/pkg/registry"
)

func client(t *testing.T, running *fake) *registry.Client {
	t.Helper()

	server := running.serve(t)
	host, err := url.Parse(server.URL)
	if err != nil {
		t.Fatalf("parse the fake registry's address: %v", err)
	}

	return &registry.Client{
		Host: host.Host, Scheme: "http", Namespace: "example",
		HTTP: server.Client(),
	}
}

func read(t *testing.T, running *fake) *duskv1alpha1.IngestBatch {
	t.Helper()

	batch, err := client(t, running).Batch(context.Background())
	if err != nil {
		t.Fatalf("read the fake registry: %v", err)
	}
	return batch
}

func find(t *testing.T, batch *duskv1alpha1.IngestBatch, ref string) *duskv1alpha1.Entity {
	t.Helper()

	for _, entity := range batch.GetEntities() {
		if entity.GetRef() == ref {
			return entity
		}
	}

	var refs []string
	for _, entity := range batch.GetEntities() {
		refs = append(refs, entity.GetRef())
	}
	t.Fatalf("no entity %q in the batch, which holds %v", ref, refs)
	return nil
}

func TestBatchEmitsARepositoryRatherThanATag(t *testing.T) {
	batch := read(t, &fake{})

	kinds := map[string]int{}
	for _, entity := range batch.GetEntities() {
		kinds[entity.GetKind()]++
	}

	// Two repositories and one registry. Seven tags on `app` alone would be
	// seven more entities if a tag were a thing rather than a pointer.
	want := map[string]int{registry.KindImage: 2, registry.KindRegistry: 1}
	for kind, count := range want {
		if kinds[kind] != count {
			t.Errorf("emitted %d %s entities, want %d", kinds[kind], kind, count)
		}
	}
	if len(batch.GetEntities()) != 3 {
		t.Errorf("emitted %d entities from a registry with 8 tags, want 3", len(batch.GetEntities()))
	}
}

func TestBatchCarriesWhatTheImageIs(t *testing.T) {
	batch := read(t, &fake{})
	attributes := find(t, batch, "image:example/app").GetAttributes().AsMap()

	cases := map[string]any{
		"repository": "app",
		"tag":        "latest",
		"digest":     indexDigest,
		"tag_count":  float64(7),
		"tags":       "latest, 1.10.0, 1.9.0, 1.4.0, 1.2.0",
		"capped":     true,
		"artifact":   "image",
		"attested":   true,
		"source":     "https://github.com/example/app",
		"revision":   "e3ae41f26126993169b033979a2f22591fbc1e1c",
		"created":    "2026-08-13T12:01:12Z",
		"licenses":   "Apache-2.0",
	}

	for name, want := range cases {
		if got := attributes[name]; got != want {
			t.Errorf("%s = %v, want %v", name, got, want)
		}
	}
}

func TestBatchLeavesAttestationsOutOfThePlatforms(t *testing.T) {
	batch := read(t, &fake{})
	attributes := find(t, batch, "image:example/app").GetAttributes().AsMap()

	if got := attributes["platforms"]; got != "linux/amd64, linux/arm64" {
		t.Errorf("platforms = %v, want the two real ones without the attestation", got)
	}
	if attributes["attested"] != true {
		t.Error("dropped the attestation from the platforms without recording that there was one")
	}
}

func TestBatchWeighsEveryPlatformOfTheTagItDescribes(t *testing.T) {
	batch := read(t, &fake{})
	attributes := find(t, batch, "image:example/app").GetAttributes().AsMap()

	// Two platforms, each a 4098 byte config and 8388902 bytes of layers.
	if got := attributes["size_bytes"]; got != float64(2*(4098+8000000+388902)) {
		t.Errorf("size_bytes = %v, want both platforms added up", got)
	}
	if got := attributes["size"]; got != "16 MiB" {
		t.Errorf("size = %v, want 16 MiB", got)
	}
}

func TestBatchKnowsAChartIsNotAnImage(t *testing.T) {
	batch := read(t, &fake{})
	attributes := find(t, batch, "image:example/chart").GetAttributes().AsMap()

	if got := attributes["artifact"]; got != "helm chart" {
		t.Errorf("artifact = %v, want helm chart", got)
	}
	if _, claimed := attributes["platforms"]; claimed {
		t.Error("claimed a platform for a Helm chart, which runs nowhere")
	}
	// A chart annotates its manifest; only reading the config blob would miss
	// this entirely.
	if got := attributes["created"]; got != "2026-08-13T04:17:38Z" {
		t.Errorf("created = %v, want the manifest annotation", got)
	}
}

func TestBatchRelatesEveryImageToItsRegistry(t *testing.T) {
	batch := read(t, &fake{})

	want := map[string]bool{"image:example/app": false, "image:example/chart": false}
	for _, relation := range batch.GetRelations() {
		if relation.GetType() != "hosted_on" {
			t.Errorf("emitted a %q relation, want only hosted_on", relation.GetType())
			continue
		}
		if !strings.HasPrefix(relation.GetTo(), registry.KindRegistry+":") {
			t.Errorf("%s points at %q, which is not a registry", relation.GetFrom(), relation.GetTo())
		}
		want[relation.GetFrom()] = true
	}

	for ref, related := range want {
		if !related {
			t.Errorf("%s is hosted nowhere", ref)
		}
	}
}

// TestADR0011_ABrokenRepositoryDoesNotEmptyTheCatalog is the rule a failing
// ingester must never break: not being able to look is not the same as it not
// being there.
func TestADR0011_ABrokenRepositoryDoesNotEmptyTheCatalog(t *testing.T) {
	batch := read(t, &fake{broken: "app"})

	if !batch.GetPartial() {
		t.Error("a repository that could not be read left the batch marked complete")
	}
	find(t, batch, "image:example/chart")

	for _, entity := range batch.GetEntities() {
		if entity.GetRef() == "image:example/app" {
			t.Error("emitted an entity for a repository that could not be read")
		}
	}
}

func TestBatchCostDoesNotGrowWithTheTagCount(t *testing.T) {
	running := &fake{}
	read(t, running)

	// One token, two catalog pages, two tag lists, and per repository the
	// manifests of the carried tags plus the deep read of the primary one.
	// Nothing here scales with the seven tags `app` holds.
	if running.reads > 20 {
		t.Errorf("made %d requests to read two repositories, which is more than the tags it carried", running.reads)
	}
}

func TestBatchIsStableAcrossRuns(t *testing.T) {
	running := &fake{}
	server := client(t, running)

	first, err := server.Batch(context.Background())
	if err != nil {
		t.Fatalf("read the fake registry: %v", err)
	}
	again, err := server.Batch(context.Background())
	if err != nil {
		t.Fatalf("read the fake registry again: %v", err)
	}

	for i := range first.GetEntities() {
		left, right := first.GetEntities()[i].GetRef(), again.GetEntities()[i].GetRef()
		if left != right {
			t.Fatalf("entity %d was %s and then %s", i, left, right)
		}
	}
}

func TestHumanReadsAsASize(t *testing.T) {
	cases := map[int64]string{
		0:          "0 B",
		512:        "512 B",
		1024:       "1 KiB",
		1536:       "1.5 KiB",
		18479968:   "17.6 MiB",
		1073741824: "1 GiB",
	}

	for bytes, want := range cases {
		if got := registry.Human(bytes); got != want {
			t.Errorf("Human(%d) = %q, want %q", bytes, got, want)
		}
	}
}

func TestFindResolvesARefBackToItsRepository(t *testing.T) {
	server := client(t, &fake{})

	repository, err := server.Find(context.Background(), "image:example/app")
	if err != nil {
		t.Fatalf("find the repository behind a ref: %v", err)
	}
	if repository != "app" {
		t.Errorf("resolved to %q, want app", repository)
	}

	if _, err := server.Find(context.Background(), "image:example/absent"); err == nil {
		t.Error("resolved a ref the registry has no repository for")
	}
}
