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
