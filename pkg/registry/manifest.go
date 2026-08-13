package registry

import (
	"crypto/sha256"
	"encoding/hex"
	"sort"
	"strings"
)

// Media types worth naming, because behaviour turns on them.
const (
	MediaTypeOCIIndex     = "application/vnd.oci.image.index.v1+json"
	MediaTypeDockerList   = "application/vnd.docker.distribution.manifest.list.v2+json"
	MediaTypeOCIConfig    = "application/vnd.oci.image.config.v1+json"
	MediaTypeDockerConfig = "application/vnd.docker.container.image.v1+json"
)

// attestationAnnotation marks a BuildKit attestation manifest, which rides in
// an index as a child with no real platform.
const attestationAnnotation = "vnd.docker.reference.type"

// Platform is where an image runs.
type Platform struct {
	OS           string `json:"os"`
	Architecture string `json:"architecture"`
	Variant      string `json:"variant,omitempty"`
}

// String is the `linux/arm64` form everybody writes platforms in.
func (p Platform) String() string {
	said := p.OS + "/" + p.Architecture
	if p.Variant != "" {
		said += "/" + p.Variant
	}
	return said
}

// Real reports whether this is somewhere an image can run. BuildKit gives its
// attestations `unknown/unknown`, which would otherwise read as a platform.
func (p Platform) Real() bool {
	return p.OS != "" && p.OS != "unknown" && p.Architecture != "" && p.Architecture != "unknown"
}

// Descriptor points at a manifest, a config or a layer.
type Descriptor struct {
	MediaType   string            `json:"mediaType"`
	Digest      string            `json:"digest"`
	Size        int64             `json:"size"`
	Platform    *Platform         `json:"platform,omitempty"`
	Annotations map[string]string `json:"annotations,omitempty"`
}

// Attestation reports whether this child is a signature or provenance document
// rather than an image. Both signals are checked: the annotation is what
// BuildKit sets, the platform is what an older builder left behind.
func (d Descriptor) Attestation() bool {
	if d.Annotations[attestationAnnotation] != "" {
		return true
	}
	return d.Platform != nil && !d.Platform.Real()
}

// Manifest is an image manifest and an index in one struct, because the only
// way to know which arrived is to read `mediaType` out of the answer.
type Manifest struct {
	MediaType    string            `json:"mediaType"`
	ArtifactType string            `json:"artifactType,omitempty"`
	Config       Descriptor        `json:"config"`
	Layers       []Descriptor      `json:"layers"`
	Manifests    []Descriptor      `json:"manifests"`
	Annotations  map[string]string `json:"annotations,omitempty"`
	Subject      *Descriptor       `json:"subject,omitempty"`
}

// Index reports whether this manifest points at other manifests.
func (m *Manifest) Index() bool {
	switch m.MediaType {
	case MediaTypeOCIIndex, MediaTypeDockerList:
		return true
	}
	return len(m.Manifests) > 0
}

// Children is the index entries that are images, without the attestations.
func (m *Manifest) Children() []Descriptor {
	var real []Descriptor
	for _, child := range m.Manifests {
		if !child.Attestation() {
			real = append(real, child)
		}
	}
	return real
}

// Attested reports whether a build attestation rides along with the image,
// which is the provenance signal available without a signature service.
func (m *Manifest) Attested() bool {
	for _, child := range m.Manifests {
		if child.Attestation() {
			return true
		}
	}
	return false
}

// Platforms is every platform the index names, in a stable order.
func (m *Manifest) Platforms() []string {
	seen := map[string]bool{}
	var found []string

	for _, child := range m.Children() {
		if child.Platform == nil {
			continue
		}
		named := child.Platform.String()
		if !seen[named] {
			seen[named] = true
			found = append(found, named)
		}
	}
	sort.Strings(found)
	return found
}

// Kind names what this manifest holds, which is not always an image: Helm
// charts, SBOMs and policy bundles all live in registries now.
func (m *Manifest) Kind() string {
	if m.Index() {
		return "image"
	}

	switch declared := firstOf(m.ArtifactType, m.Config.MediaType); declared {
	case MediaTypeOCIConfig, MediaTypeDockerConfig, "":
		return "image"
	default:
		return artifactName(declared)
	}
}

// wellKnown names the artifact types somebody would recognise, because a
// derived name reads as "cncf helm" where a person would say "helm chart".
var wellKnown = map[string]string{
	"application/vnd.cncf.helm.config.v1+json":         "helm chart",
	"application/vnd.dev.cosign.simplesigning.v1+json": "signature",
	"application/vnd.in-toto+json":                     "attestation",
	"application/spdx+json":                            "sbom",
	"application/vnd.cyclonedx+json":                   "sbom",
}

// artifactName turns a media type into something readable, falling back to the
// type with its punctuation removed when nobody has named it.
func artifactName(mediaType string) string {
	if named, found := wellKnown[mediaType]; found {
		return named
	}

	trimmed := strings.TrimPrefix(mediaType, "application/vnd.")
	trimmed = strings.TrimSuffix(trimmed, "+json")

	if cut, _, found := strings.Cut(trimmed, ".config."); found {
		trimmed = cut
	}
	return strings.ReplaceAll(trimmed, ".", " ")
}

// Config is the slice of an image config the catalog wants. It is the only
// place a single-platform image records its architecture or its build time.
type Config struct {
	Created      string `json:"created"`
	Architecture string `json:"architecture"`
	OS           string `json:"os"`
	Variant      string `json:"variant,omitempty"`

	Config struct {
		Labels map[string]string `json:"Labels"`
	} `json:"config"`
}

// Platform is where the image this config describes runs.
func (c *Config) Platform() Platform {
	return Platform{OS: c.OS, Architecture: c.Architecture, Variant: c.Variant}
}

// Label reads one label, tolerating a config with none.
func (c *Config) Label(name string) string {
	if c == nil {
		return ""
	}
	return c.Config.Labels[name]
}

// Digest is the content address of a manifest, for registries that answer
// without the header naming it.
func Digest(body []byte) string {
	sum := sha256.Sum256(body)
	return "sha256:" + hex.EncodeToString(sum[:])
}
