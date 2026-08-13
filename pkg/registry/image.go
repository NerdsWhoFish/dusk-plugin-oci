package registry

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// The OCI annotation keys worth reading. A registry knows nothing about a
// repository beyond what the build wrote into these.
const (
	AnnotationCreated     = "org.opencontainers.image.created"
	AnnotationSource      = "org.opencontainers.image.source"
	AnnotationRevision    = "org.opencontainers.image.revision"
	AnnotationVersion     = "org.opencontainers.image.version"
	AnnotationTitle       = "org.opencontainers.image.title"
	AnnotationDescription = "org.opencontainers.image.description"
	AnnotationLicenses    = "org.opencontainers.image.licenses"
)

// Tag is one tag as the catalog holds it.
type Tag struct {
	Name string

	// Digest is what the tag points at now. The tag moves and this does not,
	// so it is the only stable identity a tag has.
	Digest string

	// Platforms is empty when nothing said, which is not the same as none.
	Platforms []string

	// Size is what the registry stores for this tag, summed over every
	// platform, so it is larger than any one pull transfers. Zero means unread.
	Size int64

	Kind     string
	Attested bool

	// PushedAt comes from a vendor API. The Distribution API has no such field,
	// so it is empty unless one was consulted.
	PushedAt string
}

// Image is one OCI repository as the catalog holds it. The repository is the
// entity, not the tag: see adr/0002.
type Image struct {
	Repository string
	Reference  string

	// Tags are the ones carried, primary first.
	Tags []Tag

	// TagCount is every tag the repository holds, carried or not.
	TagCount int

	Kind        string
	Title       string
	Description string
	Version     string
	Created     string
	Source      string
	Revision    string
	Licenses    string
	Attested    bool

	// Partial is set when something about this repository could not be read,
	// so absence is never reported as emptiness.
	Partial bool
}

// Primary is the tag whose detail the image is described by, which is the
// pinned one when there is one and the highest version otherwise.
func (i *Image) Primary() *Tag {
	if len(i.Tags) == 0 {
		return nil
	}
	return &i.Tags[0]
}

// Platforms is where the primary tag runs, which is the answer to whether an
// image can be pulled on the architecture asking.
func (i *Image) Platforms() []string {
	if primary := i.Primary(); primary != nil {
		return primary.Platforms
	}
	return nil
}

// Capped reports whether tags were left out of the catalog.
func (i *Image) Capped() bool { return i.TagCount > len(i.Tags) }

// Inspect reads one repository: its tags, the ones worth carrying, and full
// detail for the primary one.
func (c *Client) Inspect(ctx context.Context, repository string, limit int, pinned []string) (*Image, error) {
	tags, err := c.Tags(ctx, repository)
	if err != nil {
		return nil, err
	}

	selection := Select(tags, limit, pinned)
	image := &Image{
		Repository: repository,
		Reference:  c.Host + "/" + repository,
		TagCount:   selection.Total,
		Kind:       "image",
	}

	for i, name := range selection.Tags {
		tag, labels, err := c.readTag(ctx, repository, name, i == 0)
		if err != nil {
			image.Partial = true
			continue
		}
		image.Tags = append(image.Tags, *tag)

		if i == 0 {
			image.Kind = tag.Kind
			image.Attested = tag.Attested
			describeFrom(image, labels)
		}
	}
	return image, nil
}

// InspectTag reads one tag in full, which is how anything left out of the
// catalog by the cap is still reachable.
func (c *Client) InspectTag(ctx context.Context, repository, tag string) (*Tag, error) {
	read, _, err := c.readTag(ctx, repository, tag, true)
	return read, err
}

// readTag costs one request when shallow, and a request per platform plus a
// config blob when deep.
func (c *Client) readTag(ctx context.Context, repository, name string, deep bool) (*Tag, map[string]string, error) {
	manifest, digest, err := c.Manifest(ctx, repository, name)
	if err != nil {
		return nil, nil, err
	}

	tag := &Tag{
		Name:      name,
		Digest:    digest,
		Kind:      manifest.Kind(),
		Attested:  manifest.Attested(),
		Platforms: manifest.Platforms(),
	}
	labels := manifest.Annotations

	if !manifest.Index() {
		tag.Size = weigh(manifest)

		// A single-platform image records its architecture nowhere but its
		// config. Anything else keeps chart metadata there, not an image
		// config, so reading it would be a wasted request and a wrong parse.
		if manifest.Kind() == "image" {
			config, err := c.Config(ctx, repository, manifest.Config.Digest)
			if err == nil {
				if platform := config.Platform(); platform.Real() {
					tag.Platforms = []string{platform.String()}
				}
				labels = merged(labels, config.Config.Labels, map[string]string{AnnotationCreated: config.Created})
			}
		}
		return tag, labels, nil
	}

	if !deep {
		return tag, labels, nil
	}

	// The size in an index entry is the size of that child's manifest, not of
	// the image, so the real number costs one request per platform.
	for i, child := range manifest.Children() {
		childManifest, _, err := c.Manifest(ctx, repository, child.Digest)
		if err != nil {
			continue
		}
		tag.Size += weigh(childManifest)

		if i == 0 {
			config, err := c.Config(ctx, repository, childManifest.Config.Digest)
			if err == nil {
				labels = merged(labels, childManifest.Annotations, config.Config.Labels,
					map[string]string{AnnotationCreated: config.Created})
			}
		}
	}
	return tag, labels, nil
}

// weigh is the compressed bytes a manifest names, which is what the registry
// stores rather than what the image expands to on disk.
func weigh(manifest *Manifest) int64 {
	total := manifest.Config.Size
	for _, layer := range manifest.Layers {
		total += layer.Size
	}
	return total
}

// merged reads earlier maps first, so a manifest annotation beats the same key
// buried in a config label.
func merged(sources ...map[string]string) map[string]string {
	out := map[string]string{}
	for i := len(sources) - 1; i >= 0; i-- {
		for name, value := range sources[i] {
			if value != "" {
				out[name] = value
			}
		}
	}
	return out
}

func describeFrom(image *Image, labels map[string]string) {
	image.Title = labels[AnnotationTitle]
	image.Description = labels[AnnotationDescription]
	image.Version = labels[AnnotationVersion]
	image.Created = labels[AnnotationCreated]
	image.Source = labels[AnnotationSource]
	image.Revision = labels[AnnotationRevision]
	image.Licenses = labels[AnnotationLicenses]
}

// Find is the repository a ref names. A ref carries a slug rather than a
// repository path, because a path has slashes and a ref has one already.
func (c *Client) Find(ctx context.Context, ref string) (string, error) {
	_, name, found := strings.Cut(ref, "/")
	if !found || name == "" {
		return "", fmt.Errorf("%q does not name an image", ref)
	}

	repositories, err := c.Repositories(ctx, c.Observed)
	if err != nil {
		return "", err
	}
	for _, repository := range repositories {
		if Slug(repository) == name {
			return repository, nil
		}
	}
	return "", fmt.Errorf("%s holds no repository called %q", c.Host, name)
}

// Repositories is what a configuration observes: the named ones, or every one
// the registry lists when none were named.
func (c *Client) Repositories(ctx context.Context, named []string) ([]string, error) {
	if len(named) > 0 {
		return named, nil
	}

	found, err := c.Catalog(ctx)
	if err != nil {
		return nil, err
	}
	sort.Strings(found)
	return found, nil
}

// Human is a byte count somebody can read at a glance, which is what a size is
// for in a catalog.
func Human(bytes int64) string {
	const unit = 1024
	if bytes < unit {
		return strconv.FormatInt(bytes, 10) + " B"
	}

	value, exponent := float64(bytes), 0
	for value >= unit && exponent < 4 {
		value /= unit
		exponent++
	}

	said := strconv.FormatFloat(value, 'f', 1, 64)
	said = strings.TrimSuffix(said, ".0")
	return said + " " + []string{"B", "KiB", "MiB", "GiB", "TiB"}[exponent]
}
