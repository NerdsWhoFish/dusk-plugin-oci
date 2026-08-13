package registry_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The digests the fake answers to. Shaped like real ones so nothing depends on
// their length being wrong.
const (
	indexDigest  = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
	amd64Digest  = "sha256:2222222222222222222222222222222222222222222222222222222222222222"
	arm64Digest  = "sha256:3333333333333333333333333333333333333333333333333333333333333333"
	attestDigest = "sha256:4444444444444444444444444444444444444444444444444444444444444444"
	configDigest = "sha256:5555555555555555555555555555555555555555555555555555555555555555"
	chartDigest  = "sha256:6666666666666666666666666666666666666666666666666666666666666666"
)

// index carries an attestation child alongside two real platforms, which is
// what every BuildKit build pushes and what a naive reader calls a platform.
const index = `{
  "schemaVersion": 2,
  "mediaType": "application/vnd.oci.image.index.v1+json",
  "manifests": [
    {"mediaType":"application/vnd.oci.image.manifest.v1+json","digest":"` + amd64Digest + `","size":2747,
     "platform":{"architecture":"amd64","os":"linux"}},
    {"mediaType":"application/vnd.oci.image.manifest.v1+json","digest":"` + arm64Digest + `","size":2747,
     "platform":{"architecture":"arm64","os":"linux"}},
    {"mediaType":"application/vnd.oci.image.manifest.v1+json","digest":"` + attestDigest + `","size":838,
     "annotations":{"vnd.docker.reference.type":"attestation-manifest","vnd.docker.reference.digest":"` + amd64Digest + `"},
     "platform":{"architecture":"unknown","os":"unknown"}}
  ]
}`

const imageManifest = `{
  "schemaVersion": 2,
  "mediaType": "application/vnd.oci.image.manifest.v1+json",
  "config": {"mediaType":"application/vnd.oci.image.config.v1+json","digest":"` + configDigest + `","size":4098},
  "layers": [
    {"mediaType":"application/vnd.oci.image.layer.v1.tar+gzip","digest":"` + amd64Digest + `","size":8000000},
    {"mediaType":"application/vnd.oci.image.layer.v1.tar+gzip","digest":"` + arm64Digest + `","size":388902}
  ]
}`

// imageConfig keeps its labels where a container image does, which is inside
// the config blob rather than on the manifest.
const imageConfig = `{
  "created": "2026-08-13T12:01:12Z",
  "architecture": "arm64",
  "os": "linux",
  "config": {"Labels": {
    "org.opencontainers.image.source": "https://github.com/example/app",
    "org.opencontainers.image.revision": "e3ae41f26126993169b033979a2f22591fbc1e1c",
    "org.opencontainers.image.description": "An example service",
    "org.opencontainers.image.version": "1.4.0",
    "org.opencontainers.image.licenses": "Apache-2.0"
  }}
}`

// chartManifest keeps its annotations on the manifest, which is where a Helm
// chart puts them and where a container image puts nothing.
const chartManifest = `{
  "schemaVersion": 2,
  "mediaType": "application/vnd.oci.image.manifest.v1+json",
  "config": {"mediaType":"application/vnd.cncf.helm.config.v1+json","digest":"` + chartDigest + `","size":393},
  "layers": [{"mediaType":"application/vnd.cncf.helm.chart.content.v1.tar+gzip","digest":"` + chartDigest + `","size":4890}],
  "annotations": {
    "org.opencontainers.image.created": "2026-08-13T04:17:38Z",
    "org.opencontainers.image.description": "The example chart",
    "org.opencontainers.image.version": "0.1.2"
  }
}`

// fake answers like a registry that authenticates with a bearer challenge,
// paginates its catalog and returns tags in no useful order.
type fake struct {
	// broken names a repository whose tag list fails, for proving that one bad
	// repository leaves the rest of the batch intact and marks it partial.
	broken string

	// reads counts every request, because the point of capping tags is the
	// request count and a test that does not check it proves nothing.
	reads int
}

func (f *fake) serve(t *testing.T) *httptest.Server {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.reads++

		if r.URL.Path == "/token" {
			write(w, "application/json", `{"token":"issued"}`)
			return
		}
		if r.Header.Get("Authorization") != "Bearer issued" {
			w.Header().Set("Www-Authenticate", `Bearer realm="http://`+r.Host+`/token",service="fake",scope="repository:a:pull,push"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}

		switch {
		case r.URL.Path == "/v2/_catalog":
			f.catalog(w, r)
		case strings.HasSuffix(r.URL.Path, "/tags/list"):
			f.tags(w, r)
		case strings.Contains(r.URL.Path, "/manifests/"):
			f.manifest(w, r)
		case strings.Contains(r.URL.Path, "/blobs/"):
			// A chart keeps chart metadata where an image keeps a config, so
			// the fake answers with what each actually holds.
			if strings.HasPrefix(r.URL.Path, "/v2/chart/") {
				write(w, "application/json", `{"name":"example","version":"0.1.2"}`)
				return
			}
			write(w, "application/json", imageConfig)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)

	return server
}

func (f *fake) catalog(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("last") == "" {
		w.Header().Set("Link", `</v2/_catalog?last=app&n=200>; rel="next"`)
		write(w, "application/json", `{"repositories":["app"]}`)
		return
	}
	write(w, "application/json", `{"repositories":["chart"]}`)
}

func (f *fake) tags(w http.ResponseWriter, r *http.Request) {
	repository := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v2/"), "/tags/list")
	if repository == f.broken {
		w.WriteHeader(http.StatusInternalServerError)
		write(w, "application/json", `{"errors":[{"code":"UNKNOWN","message":"the database is on fire"}]}`)
		return
	}
	if repository == "chart" {
		write(w, "application/json", `{"name":"chart","tags":["0.1.2"]}`)
		return
	}
	write(w, "application/json",
		`{"name":"app","tags":["1.4.0","latest","1.2.0","1.10.0","main","1.9.0","sha-abc123"]}`)
}

func (f *fake) manifest(w http.ResponseWriter, r *http.Request) {
	_, reference, _ := strings.Cut(r.URL.Path, "/manifests/")

	if strings.HasPrefix(r.URL.Path, "/v2/chart/") {
		w.Header().Set("Docker-Content-Digest", chartDigest)
		write(w, "application/vnd.oci.image.manifest.v1+json", chartManifest)
		return
	}

	switch reference {
	case amd64Digest, arm64Digest:
		w.Header().Set("Docker-Content-Digest", reference)
		write(w, "application/vnd.oci.image.manifest.v1+json", imageManifest)
	default:
		w.Header().Set("Docker-Content-Digest", indexDigest)
		write(w, "application/vnd.oci.image.index.v1+json", index)
	}
}

func write(w http.ResponseWriter, contentType, body string) {
	w.Header().Set("Content-Type", contentType)
	_, _ = io.WriteString(w, body)
}
