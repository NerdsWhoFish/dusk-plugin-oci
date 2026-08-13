package registry

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// HarborAPI carries what the Distribution API has no field for: when a tag was
// pushed, and an artifact's size without a manifest read per platform. It also
// reports the last pull, which adr/0004 declines to publish.
type HarborAPI struct {
	Client *Client
}

// Name says which API answered.
func (h *HarborAPI) Name() string { return "Harbor" }

// harborPage is Harbor's cap. Asking for more is refused rather than clamped.
const harborPage = 100

// Facts reads one repository's artifacts, keyed by tag.
func (h *HarborAPI) Facts(ctx context.Context, repository string) (map[string]Facts, error) {
	project, rest, found := strings.Cut(repository, "/")
	if !found {
		return nil, fmt.Errorf("harbor: %q names no project, so there is nothing to ask about", repository)
	}

	// Harbor puts the repository name in one path segment, so a nested one has
	// to survive being unescaped twice.
	path := fmt.Sprintf("/api/v2.0/projects/%s/repositories/%s/artifacts?with_tag=true&page_size=%d",
		url.PathEscape(project), url.PathEscape(url.PathEscape(rest)), harborPage)

	body, err := h.get(ctx, path)
	if err != nil {
		return nil, err
	}

	var artifacts []struct {
		Size int64 `json:"size"`
		Tags []struct {
			Name     string `json:"name"`
			PushTime string `json:"push_time"`
		} `json:"tags"`
		PushTime string `json:"push_time"`
	}
	if err := json.Unmarshal(body, &artifacts); err != nil {
		return nil, fmt.Errorf("harbor: read the artifacts of %s: %w", repository, err)
	}

	facts := map[string]Facts{}
	for _, artifact := range artifacts {
		for _, tag := range artifact.Tags {
			facts[tag.Name] = Facts{
				// A tag's own push time is often the zero date while the
				// artifact's is real, so the artifact is the fallback.
				PushedAt: realTime(tag.PushTime, artifact.PushTime),
				Size:     artifact.Size,
			}
		}
	}
	return facts, nil
}

func (h *HarborAPI) get(ctx context.Context, path string) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, h.Client.base()+path, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", "application/json")
	if h.Client.Username != "" || h.Client.Password != "" {
		request.SetBasicAuth(h.Client.Username, h.Client.Password)
	}

	response, err := h.Client.httpClient().Do(request)
	if err != nil {
		return nil, fmt.Errorf("harbor: reach %s: %w", h.Client.Host, err)
	}
	defer func() { _ = response.Body.Close() }()

	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("harbor: %s answered %s: %s", h.Client.Host, response.Status, reason(response.Body))
	}
	return io.ReadAll(io.LimitReader(response.Body, maxBody))
}

// realTime drops Harbor's zero date, which it writes where a real API would
// leave the field out and which renders as the year 1 if it is believed.
func realTime(candidates ...string) string {
	for _, candidate := range candidates {
		if candidate != "" && !strings.HasPrefix(candidate, "0001-01-01") {
			return candidate
		}
	}
	return ""
}
