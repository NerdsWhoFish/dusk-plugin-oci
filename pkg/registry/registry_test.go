package registry_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/NerdsWhoFish/dusk-plugin-oci/pkg/registry"
)

// TestAuthenticatesAgainstABearerChallenge proves the whole dance: the request
// is refused, the challenge names a token endpoint, the credentials buy a token
// for the scope the client wanted, and the retry carries it.
func TestAuthenticatesAgainstABearerChallenge(t *testing.T) {
	var minted int

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			user, password, given := r.BasicAuth()
			if !given || user != "robot" || password != "secret" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}

			// The scope the client asked for, not the one the challenge
			// suggested, which is the one that carries a comma.
			if r.URL.Query().Get("scope") != "repository:app:pull" {
				t.Errorf("asked for the scope %q", r.URL.Query().Get("scope"))
			}
			if r.URL.Query().Get("service") != "fake" {
				t.Errorf("asked for the service %q", r.URL.Query().Get("service"))
			}

			minted++
			_, _ = io.WriteString(w, `{"token":"issued"}`)
			return
		}

		if r.Header.Get("Authorization") != "Bearer issued" {
			w.Header().Set("Www-Authenticate",
				`Bearer realm="http://`+r.Host+`/token",service="fake",scope="repository:app:pull,push"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = io.WriteString(w, `{"name":"app","tags":["1.0.0"]}`)
	}))
	t.Cleanup(server.Close)

	host, err := url.Parse(server.URL)
	if err != nil {
		t.Fatalf("parse the fake registry's address: %v", err)
	}

	client := &registry.Client{
		Host: host.Host, Scheme: "http",
		Username: "robot", Password: "secret",
		HTTP: server.Client(),
	}

	for range 3 {
		tags, err := client.Tags(context.Background(), "app")
		if err != nil {
			t.Fatalf("read the tags: %v", err)
		}
		if len(tags) != 1 || tags[0] != "1.0.0" {
			t.Fatalf("read %v, want one tag", tags)
		}
	}

	// The token is held rather than bought again, because a 401 and an exchange
	// per request triples what reading a registry costs.
	if minted != 1 {
		t.Errorf("minted %d tokens for three reads, want 1", minted)
	}
}

func TestRefusedCredentialsSayWhichRegistryRefused(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"errors":[{"code":"DENIED","message":"requested access to the resource is denied"}]}`)
	}))
	t.Cleanup(server.Close)

	host, err := url.Parse(server.URL)
	if err != nil {
		t.Fatalf("parse the fake registry's address: %v", err)
	}

	client := &registry.Client{Host: host.Host, Scheme: "http", HTTP: server.Client()}
	err = client.Reach(context.Background(), "app")
	if err == nil {
		t.Fatal("a registry that refused everything was reported as reachable")
	}
	if !strings.Contains(err.Error(), host.Host) {
		t.Errorf("the error does not name the registry: %v", err)
	}
}

func TestSlugMakesANameSafeForARef(t *testing.T) {
	cases := map[string]string{
		"nerdswhofish/dusk":       "nerdswhofish-dusk",
		"library/postgres":        "library-postgres",
		"registry.example.com":    "registry-example-com",
		"registry.example.com:80": "registry-example-com-80",
		"Mixed/Case":              "mixed-case",
		"/leading/and/trailing/":  "leading-and-trailing",
	}

	for name, want := range cases {
		if got := registry.Slug(name); got != want {
			t.Errorf("Slug(%q) = %q, want %q", name, got, want)
		}
	}
}
