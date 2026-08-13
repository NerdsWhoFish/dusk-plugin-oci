package registry

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"google.golang.org/protobuf/types/known/structpb"

	duskv1alpha1 "github.com/NerdsWhoFish/dusk-plugin-sdk/gen/dusk/v1alpha1"
)

// SchemaVersion is the entity schema this package emits.
const SchemaVersion = "v1alpha1"

// The kinds this package emits. A repository is the entity and a tag is not,
// which is the decision adr/0002 exists to explain.
const (
	KindRegistry = "image_registry"
	KindImage    = "image"
)

// Batch reads every repository this client observes. One that cannot be read
// is skipped and the batch marked partial, never dropped silently.
func (c *Client) Batch(ctx context.Context) (*duskv1alpha1.IngestBatch, error) {
	repositories, err := c.Repositories(ctx, c.Observed)
	if err != nil {
		return nil, err
	}

	batch := &duskv1alpha1.IngestBatch{SchemaVersion: SchemaVersion}
	registryRef := c.ref(KindRegistry, c.Host)
	observed := 0

	for _, repository := range repositories {
		image, err := c.Inspect(ctx, repository, c.TagLimit, c.Pinned)
		if err != nil {
			batch.Partial = true
			continue
		}
		if image.Partial {
			batch.Partial = true
		}
		c.enrich(ctx, image)
		observed++

		ref := c.ref(KindImage, repository)
		batch.Entities = append(batch.Entities, imageEntity(c, ref, image))
		batch.Relations = append(batch.Relations, &duskv1alpha1.Relation{
			From: ref, To: registryRef, Type: "hosted_on",
		})
	}

	batch.Entities = append(batch.Entities, c.registryEntity(registryRef, len(repositories), observed))
	sortBatch(batch)
	return batch, nil
}

// enrich asks the vendor API for what the Distribution API has no field for. A
// failure is silent: the catalog is still correct without it.
func (c *Client) enrich(ctx context.Context, image *Image) {
	if c.Vendor == nil {
		return
	}

	facts, err := c.Vendor.Facts(ctx, image.Repository)
	if err != nil {
		return
	}
	for i := range image.Tags {
		known, found := facts[image.Tags[i].Name]
		if !found {
			continue
		}
		image.Tags[i].PushedAt = known.PushedAt
		if image.Tags[i].Size == 0 {
			image.Tags[i].Size = known.Size
		}
	}
}

func (c *Client) ref(kind, name string) string {
	return kind + ":" + c.Namespaced() + "/" + Slug(name)
}

func (c *Client) registryEntity(ref string, listed, observed int) *duskv1alpha1.Entity {
	api := "OCI Distribution"
	if c.Vendor != nil {
		api = "OCI Distribution and " + c.Vendor.Name()
	}

	discovery := "named in the configuration"
	if len(c.Observed) == 0 {
		discovery = "listed by the registry"
	}

	return &duskv1alpha1.Entity{
		Ref: ref, Kind: KindRegistry, Namespace: c.Namespaced(), Name: Slug(c.Host),
		Title: c.Host,
		Description: fmt.Sprintf("Container registry at %s, %d repositories %s. Observed by Dusk.",
			c.Host, listed, discovery),
		Attributes: attributes(map[string]any{
			"host":         c.Host,
			"api":          api,
			"repositories": float64(observed),
			"discovery":    discovery,
			"anonymous":    c.Username == "" && c.Password == "",
		}),
	}
}

func imageEntity(c *Client, ref string, image *Image) *duskv1alpha1.Entity {
	fields := map[string]any{
		"registry":   c.Host,
		"repository": image.Repository,
		"reference":  image.Reference,
		"artifact":   image.Kind,
		"tag_count":  float64(image.TagCount),
		"tags":       strings.Join(names(image.Tags), ", "),
		"capped":     image.Capped(),
		"attested":   image.Attested,
		"tag_detail": detail(image.Tags),
	}

	if primary := image.Primary(); primary != nil {
		fields["tag"] = primary.Name
		fields["digest"] = primary.Digest
		put(fields, "platforms", strings.Join(primary.Platforms, ", "))
		put(fields, "pushed", primary.PushedAt)

		if primary.Size > 0 {
			fields["size"] = Human(primary.Size)
			fields["size_bytes"] = float64(primary.Size)
		}
	}

	put(fields, "created", image.Created)
	put(fields, "version", image.Version)
	put(fields, "source", image.Source)
	put(fields, "revision", image.Revision)
	put(fields, "licenses", image.Licenses)

	return &duskv1alpha1.Entity{
		Ref: ref, Kind: KindImage, Namespace: c.Namespaced(), Name: Slug(image.Repository),
		Title:       image.Reference,
		Description: describe(image),
		Attributes:  attributes(fields),
	}
}

func describe(image *Image) string {
	said := image.Description
	if said == "" {
		said = strings.ToUpper(image.Kind[:1]) + image.Kind[1:] + " " + image.Reference
	}
	said = strings.TrimSuffix(said, ".")

	if platforms := image.Platforms(); len(platforms) > 0 {
		said += ". Built for " + strings.Join(platforms, " and ")
	}
	if image.Capped() {
		said += fmt.Sprintf(". %d of %d tags carried", len(image.Tags), image.TagCount)
	}
	return said + ". Observed by Dusk."
}

// detail is every carried tag, for anything reading the entity rather than
// looking at it. The flat attributes describe the primary tag alone.
func detail(tags []Tag) []any {
	out := make([]any, 0, len(tags))
	for _, tag := range tags {
		fields := map[string]any{"tag": tag.Name, "digest": tag.Digest}
		put(fields, "platforms", strings.Join(tag.Platforms, ", "))
		put(fields, "pushed", tag.PushedAt)

		if tag.Size > 0 {
			fields["size"] = Human(tag.Size)
		}
		out = append(out, fields)
	}
	return out
}

func names(tags []Tag) []string {
	out := make([]string, 0, len(tags))
	for _, tag := range tags {
		out = append(out, tag.Name)
	}
	return out
}

// put leaves a key out rather than writing an empty one, so a view showing
// what is known does not fill with blanks.
func put(fields map[string]any, name, value string) {
	if value != "" {
		fields[name] = value
	}
}

func attributes(fields map[string]any) *structpb.Struct {
	built, err := structpb.NewStruct(fields)
	if err != nil {
		return nil
	}
	return built
}

// sortBatch keeps a batch stable, so a diff between runs shows what changed
// rather than what happened to be iterated first.
func sortBatch(batch *duskv1alpha1.IngestBatch) {
	sort.Slice(batch.Entities, func(i, j int) bool {
		return batch.Entities[i].GetRef() < batch.Entities[j].GetRef()
	})
	sort.Slice(batch.Relations, func(i, j int) bool {
		left, right := batch.Relations[i], batch.Relations[j]
		if left.GetFrom() != right.GetFrom() {
			return left.GetFrom() < right.GetFrom()
		}
		return left.GetTo() < right.GetTo()
	})
}
