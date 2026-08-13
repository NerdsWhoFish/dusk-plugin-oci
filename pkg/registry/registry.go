// Package registry reads a registry through the OCI Distribution API, the
// `/v2/` endpoints every registry implements, so one client serves Harbor,
// GHCR, Docker Hub and anything else that speaks it.
//
// It holds no gRPC and no plugin machinery, so what an image looks like in the
// catalog is testable against a fake registry.
package registry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Accept asks for every manifest type in one header. Leaving one out lets the
// registry convert, which is how a multi-platform image arrives as one image.
const Accept = "application/vnd.oci.image.index.v1+json, " +
	"application/vnd.docker.distribution.manifest.list.v2+json, " +
	"application/vnd.oci.image.manifest.v1+json, " +
	"application/vnd.docker.distribution.manifest.v2+json"

// maxBody caps what is read from any one response. A manifest is kilobytes and
// a config blob is tens of them, so anything larger is a registry misbehaving
// rather than something to buffer.
const maxBody = 8 << 20

// Vendor is a registry's own API, consulted for what the Distribution API does
// not carry at all.
type Vendor interface {
	// Facts is keyed by tag. A repository it knows nothing about is not an
	// error, because the vendor path is an enhancement rather than the source.
	Facts(ctx context.Context, repository string) (map[string]Facts, error)

	// Name says which API answered, for the catalog to record.
	Name() string
}

// Facts is what a vendor API adds to a tag.
type Facts struct {
	PushedAt string
	Size     int64
}

// Client reads one registry.
type Client struct {
	// Host is the registry, with an optional port, such as "ghcr.io".
	Host string

	// Scheme is "https" unless the registry is reached over plain HTTP.
	Scheme string

	// Username and Password authenticate. Both empty reads anonymously, which
	// is enough for a public repository on most registries.
	Username string
	Password string

	// Namespace is what refs are namespaced by, so two registries do not
	// collide in one catalog.
	Namespace string

	// Observed names the repositories to read. Empty asks the registry to list
	// its own, which most public registries refuse.
	Observed []string

	// TagLimit caps how many tags one repository contributes. Zero is
	// DefaultLimit.
	TagLimit int

	// Pinned tags are carried whatever the ranking says. Nil is DefaultPinned.
	Pinned []string

	// Vendor is an optional registry-specific API, for the facts the
	// Distribution API has no field for.
	Vendor Vendor

	HTTP *http.Client

	// tokens caches one bearer per scope. Every request would otherwise pay for
	// a 401 and a token exchange, which triples the call count.
	tokens sync.Map
}

func (c *Client) httpClient() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: 60 * time.Second}
}

func (c *Client) scheme() string {
	if c.Scheme != "" {
		return c.Scheme
	}
	return "https"
}

func (c *Client) base() string { return c.scheme() + "://" + c.Host }

// Namespaced is the namespace refs are built under, defaulting to the host so
// two registries in one catalog stay apart without being configured to.
func (c *Client) Namespaced() string {
	if c.Namespace != "" {
		return Slug(c.Namespace)
	}
	return Slug(c.Host)
}

// Reach proves the credentials are accepted. It asks for a repository, because
// GHCR answers `/v2/` with 401 whatever is presented.
func (c *Client) Reach(ctx context.Context, repository string) error {
	if repository == "" {
		_, err := c.get(ctx, "/v2/", "", "registry:catalog:*")
		return err
	}
	_, err := c.Tags(ctx, repository)
	return err
}

// Catalog lists every repository the registry admits to. It is optional in the
// specification, and GHCR and Docker Hub both decline it.
func (c *Client) Catalog(ctx context.Context) ([]string, error) {
	var found []string
	next := "/v2/_catalog?n=200"

	for next != "" {
		body, headers, err := c.getWithHeaders(ctx, next, "", "registry:catalog:*")
		if err != nil {
			return nil, fmt.Errorf("%s does not list its repositories: %w. Name them in the configuration instead", c.Host, err)
		}

		var page struct {
			Repositories []string `json:"repositories"`
		}
		if err := json.Unmarshal(body, &page); err != nil {
			return nil, fmt.Errorf("%s answered the repository list with something that is not one: %w", c.Host, err)
		}
		found = append(found, page.Repositories...)
		next = nextLink(headers.Get("Link"))
	}
	return found, nil
}

// Tags lists a repository's tags. The order is not to be trusted: the
// specification asks for lexical, Docker Hub obeys and GHCR does not.
func (c *Client) Tags(ctx context.Context, repository string) ([]string, error) {
	var found []string
	next := "/v2/" + repository + "/tags/list?n=1000"

	for next != "" {
		body, headers, err := c.getWithHeaders(ctx, next, "", pullScope(repository))
		if err != nil {
			return nil, fmt.Errorf("list the tags of %s: %w", repository, err)
		}

		var page struct {
			Tags []string `json:"tags"`
		}
		if err := json.Unmarshal(body, &page); err != nil {
			return nil, fmt.Errorf("%s answered the tag list of %s with something that is not one: %w", c.Host, repository, err)
		}
		found = append(found, page.Tags...)
		next = nextLink(headers.Get("Link"))
	}
	return found, nil
}

// Manifest reads one manifest by tag or digest, and reports the digest the
// registry assigned it. Reference is whichever was asked for; the digest is
// what identifies the thing, because a tag moves and a digest does not.
func (c *Client) Manifest(ctx context.Context, repository, reference string) (*Manifest, string, error) {
	body, headers, err := c.getWithHeaders(ctx,
		"/v2/"+repository+"/manifests/"+reference, Accept, pullScope(repository))
	if err != nil {
		return nil, "", fmt.Errorf("read %s:%s: %w", repository, reference, err)
	}

	var manifest Manifest
	if err := json.Unmarshal(body, &manifest); err != nil {
		return nil, "", fmt.Errorf("read %s:%s: the answer is not a manifest: %w", repository, reference, err)
	}

	digest := headers.Get("Docker-Content-Digest")
	if digest == "" {
		digest = Digest(body)
	}
	return &manifest, digest, nil
}

// Config reads an image's config blob, which is the only place an image
// manifest records its architecture, its build time and its labels.
func (c *Client) Config(ctx context.Context, repository, digest string) (*Config, error) {
	body, _, err := c.getWithHeaders(ctx, "/v2/"+repository+"/blobs/"+digest, "", pullScope(repository))
	if err != nil {
		return nil, fmt.Errorf("read the config of %s: %w", repository, err)
	}

	var config Config
	if err := json.Unmarshal(body, &config); err != nil {
		return nil, fmt.Errorf("read the config of %s: it is not an image config: %w", repository, err)
	}
	return &config, nil
}

func pullScope(repository string) string { return "repository:" + repository + ":pull" }

func (c *Client) get(ctx context.Context, path, accept, scope string) ([]byte, error) {
	body, _, err := c.getWithHeaders(ctx, path, accept, scope)
	return body, err
}

// getWithHeaders answers a bearer challenge once. Basic goes first because
// Harbor builds its token realm from the request Host, which is often wrong.
func (c *Client) getWithHeaders(ctx context.Context, path, accept, scope string) ([]byte, http.Header, error) {
	response, err := c.send(ctx, path, accept, scope)
	if err != nil {
		return nil, nil, err
	}

	if response.StatusCode == http.StatusUnauthorized {
		challenged := challenge(response.Header.Get("Www-Authenticate"))
		_ = response.Body.Close()

		if challenged.realm == "" {
			return nil, nil, fmt.Errorf("%s refused the request and named no way to authenticate", c.Host)
		}
		if err := c.authenticate(ctx, challenged, scope); err != nil {
			return nil, nil, err
		}
		if response, err = c.send(ctx, path, accept, scope); err != nil {
			return nil, nil, err
		}
	}
	defer func() { _ = response.Body.Close() }()

	if response.StatusCode != http.StatusOK {
		return nil, nil, fmt.Errorf("%s answered %s: %s", c.Host, response.Status, reason(response.Body))
	}

	body, err := io.ReadAll(io.LimitReader(response.Body, maxBody))
	if err != nil {
		return nil, nil, fmt.Errorf("read what %s answered: %w", c.Host, err)
	}
	return body, response.Header, nil
}

// send uses GET rather than HEAD even where only a header is wanted. GHCR
// answers HEAD on `/v2/` and on a tag list with 405, so a HEAD-based bootstrap
// fails there before it has authenticated anything.
func (c *Client) send(ctx context.Context, path, accept, scope string) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base()+path, nil)
	if err != nil {
		return nil, err
	}
	if accept != "" {
		request.Header.Set("Accept", accept)
	}

	if token, held := c.tokens.Load(scope); held {
		request.Header.Set("Authorization", "Bearer "+token.(string))
	} else if c.Username != "" || c.Password != "" {
		request.SetBasicAuth(c.Username, c.Password)
	}

	response, err := c.httpClient().Do(request)
	if err != nil {
		return nil, fmt.Errorf("reach %s: %w", c.Host, err)
	}
	return response, nil
}

// bearer is a parsed WWW-Authenticate challenge.
type bearer struct {
	realm   string
	service string
	scope   string
}

func (c *Client) authenticate(ctx context.Context, challenged bearer, scope string) error {
	target, err := url.Parse(challenged.realm)
	if err != nil {
		return fmt.Errorf("%s named a token endpoint that is not a URL: %q", c.Host, challenged.realm)
	}

	query := target.Query()
	if challenged.service != "" {
		query.Set("service", challenged.service)
	}
	if wanted := firstOf(scope, challenged.scope); wanted != "" {
		query.Set("scope", wanted)
	}
	target.RawQuery = query.Encode()

	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return err
	}
	if c.Username != "" || c.Password != "" {
		request.SetBasicAuth(c.Username, c.Password)
	}

	response, err := c.httpClient().Do(request)
	if err != nil {
		return fmt.Errorf("ask %s for a token: %w", target.Host, err)
	}
	defer func() { _ = response.Body.Close() }()

	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("%s refused a token: %s: %s", target.Host, response.Status, reason(response.Body))
	}

	var issued struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, maxBody)).Decode(&issued); err != nil {
		return fmt.Errorf("read the token %s issued: %w", target.Host, err)
	}

	token := firstOf(issued.Token, issued.AccessToken)
	if token == "" {
		return errors.New("the token endpoint answered without a token")
	}
	c.tokens.Store(scope, token)
	return nil
}

// challenge parses `Bearer realm="...",service="...",scope="..."`. Anything
// that is not a bearer challenge yields a zero value, which the caller reports
// as a registry that refused without saying how to satisfy it.
func challenge(header string) bearer {
	rest, found := strings.CutPrefix(header, "Bearer ")
	if !found {
		return bearer{}
	}

	var parsed bearer
	for _, part := range splitParameters(rest) {
		name, value, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		value = strings.Trim(strings.TrimSpace(value), `"`)

		switch strings.TrimSpace(name) {
		case "realm":
			parsed.realm = value
		case "service":
			parsed.service = value
		case "scope":
			parsed.scope = value
		}
	}
	return parsed
}

// splitParameters splits on commas outside quotes, because a scope legitimately
// contains one: `scope="repository:a:pull,push"`.
func splitParameters(header string) []string {
	var parts []string
	quoted := false
	start := 0

	for i, r := range header {
		switch {
		case r == '"':
			quoted = !quoted
		case r == ',' && !quoted:
			parts = append(parts, header[start:i])
			start = i + 1
		}
	}
	return append(parts, header[start:])
}

// nextLink reads the pagination header the Distribution API uses. Harbor sends
// it and a registry with more repositories than one page holds is otherwise
// read as a registry with exactly one page of them.
func nextLink(header string) string {
	for _, link := range strings.Split(header, ",") {
		target, parameters, found := strings.Cut(strings.TrimSpace(link), ";")
		if !found || !strings.Contains(parameters, `rel="next"`) {
			continue
		}
		return strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(target), "<"), ">")
	}
	return ""
}

// reason is the registry's own error text, kept short enough for a log line.
// Without it the only symptom is a status code, which names nothing anybody
// can act on.
func reason(body io.Reader) string {
	raw, err := io.ReadAll(io.LimitReader(body, 2048))
	if err != nil || len(raw) == 0 {
		return "it said nothing"
	}

	var errs struct {
		Errors []struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(raw, &errs); err == nil && len(errs.Errors) > 0 {
		first := errs.Errors[0]
		return strings.TrimSpace(first.Code + " " + first.Message)
	}
	return strings.TrimSpace(string(raw))
}

func firstOf(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

// Slug makes a name safe to put in a ref, whose shape is kind:namespace/name
// and so admits neither a slash nor a colon.
func Slug(name string) string {
	cleaned := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-':
			return r
		case r >= 'A' && r <= 'Z':
			return r + ('a' - 'A')
		default:
			return '-'
		}
	}, name)

	for strings.Contains(cleaned, "--") {
		cleaned = strings.ReplaceAll(cleaned, "--", "-")
	}
	return strings.Trim(cleaned, "-")
}
