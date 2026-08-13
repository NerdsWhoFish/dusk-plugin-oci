package registry_test

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/NerdsWhoFish/dusk-plugin-oci/pkg/registry"
)

// TestLive reads a real registry, because auth, tag ordering and the shape of
// an index all vary by vendor and no fake proves any of them.
func TestLive(t *testing.T) {
	host := os.Getenv("OCI_REGISTRY")
	if host == "" {
		t.Skip("set OCI_REGISTRY to read a real registry")
	}

	client := &registry.Client{
		Host:     host,
		Scheme:   os.Getenv("OCI_SCHEME"),
		Username: os.Getenv("OCI_USERNAME"),
		Password: os.Getenv("OCI_PASSWORD"),
		Observed: split(os.Getenv("OCI_REPOSITORIES")),
	}
	if os.Getenv("OCI_VENDOR") == "harbor" {
		client.Vendor = &registry.HarborAPI{Client: client}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	batch, err := client.Batch(ctx)
	if err != nil {
		t.Fatalf("read %s: %v", host, err)
	}

	if len(batch.GetEntities()) == 0 {
		t.Fatalf("read %s and found nothing at all", host)
	}

	for _, entity := range batch.GetEntities() {
		t.Logf("%s %s", entity.GetRef(), entity.GetTitle())
		for name, value := range entity.GetAttributes().AsMap() {
			t.Logf("    %s = %v", name, value)
		}
	}
	for _, relation := range batch.GetRelations() {
		t.Logf("%s %s %s", relation.GetFrom(), relation.GetType(), relation.GetTo())
	}
	t.Logf("%d entities, %d relations, partial %v",
		len(batch.GetEntities()), len(batch.GetRelations()), batch.GetPartial())

	inspectPastTheCap(ctx, t, client)
}

// inspectPastTheCap reads a tag the batch deliberately left out, which is the
// action that makes the cap defensible rather than lossy.
func inspectPastTheCap(ctx context.Context, t *testing.T, client *registry.Client) {
	t.Helper()

	repositories, err := client.Repositories(ctx, client.Observed)
	if err != nil || len(repositories) == 0 {
		t.Fatalf("list the repositories: %v", err)
	}

	first := repositories[0]
	tags, err := client.Tags(ctx, first)
	if err != nil || len(tags) == 0 {
		t.Fatalf("list the tags of %s: %v", first, err)
	}

	oldest := tags[len(tags)-1]
	read, err := client.InspectTag(ctx, first, oldest)
	if err != nil {
		t.Fatalf("inspect %s:%s: %v", first, oldest, err)
	}
	t.Logf("inspected %s:%s of %d tags: %s %v %s",
		first, oldest, len(tags), read.Digest, read.Platforms, registry.Human(read.Size))
}

func split(value string) []string {
	var out []string
	for _, part := range strings.Split(value, ",") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}
