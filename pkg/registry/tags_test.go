package registry_test

import (
	"slices"
	"testing"

	"github.com/NerdsWhoFish/dusk-plugin-oci/pkg/registry"
)

func TestSelectCarriesTheTagsWorthCarrying(t *testing.T) {
	cases := []struct {
		name   string
		tags   []string
		limit  int
		pinned []string
		want   []string
	}{
		{
			name:  "highest versions first, pinned before them",
			tags:  []string{"0.11.0", "latest", "0.11.1", "0.12.0", "0.16.0", "0.15.0"},
			limit: 3,
			want:  []string{"latest", "0.16.0", "0.15.0"},
		},
		{
			// GHCR returns tags in neither push nor lexical order, so a rule
			// reading position rather than value picks the wrong three.
			name:  "the registry's order does not decide",
			tags:  []string{"0.16.0", "0.11.0", "latest", "0.15.0"},
			limit: 3,
			want:  []string{"latest", "0.16.0", "0.15.0"},
		},
		{
			name:  "10 beats 9, which lexical sorting gets backwards",
			tags:  []string{"1.9.0", "1.10.0", "1.11.0"},
			limit: 2,
			want:  []string{"1.11.0", "1.10.0"},
		},
		{
			name:  "a released version beats its own prerelease",
			tags:  []string{"2.0.0-rc.1", "2.0.0", "2.0.0-rc.2"},
			limit: 2,
			want:  []string{"2.0.0", "2.0.0-rc.2"},
		},
		{
			name:  "a v prefix is the same version",
			tags:  []string{"v1.2.0", "v1.3.0", "v1.1.0"},
			limit: 2,
			want:  []string{"v1.3.0", "v1.2.0"},
		},
		{
			// A date read as a major version outranks every real one, which is
			// why two components are the floor for counting as a version.
			name:  "a date tag does not outrank a version",
			tags:  []string{"20260805", "3.21.0", "3.20.0"},
			limit: 2,
			want:  []string{"3.21.0", "3.20.0"},
		},
		{
			name:  "with no versions at all the newest date wins",
			tags:  []string{"20240101", "20260805", "20250601"},
			limit: 2,
			want:  []string{"20260805", "20250601"},
		},
		{
			name:   "a pinned tag survives a limit smaller than the pins",
			tags:   []string{"stable", "edge", "1.0.0"},
			limit:  1,
			pinned: []string{"stable", "edge"},
			want:   []string{"stable", "edge"},
		},
		{
			name:   "a pinned tag the repository does not have is skipped",
			tags:   []string{"1.0.0", "0.9.0"},
			limit:  2,
			pinned: []string{"latest"},
			want:   []string{"1.0.0", "0.9.0"},
		},
		{
			name:  "fewer tags than the limit carries all of them",
			tags:  []string{"1.0.0"},
			limit: 5,
			want:  []string{"1.0.0"},
		},
		{
			name:  "a repository with no tags selects nothing",
			tags:  nil,
			limit: 5,
			want:  []string{},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := registry.Select(c.tags, c.limit, c.pinned)

			if !slices.Equal(got.Tags, c.want) {
				t.Errorf("carried %v, want %v", got.Tags, c.want)
			}
			if got.Total != len(c.tags) {
				t.Errorf("reported %d tags in the repository, want %d", got.Total, len(c.tags))
			}
		})
	}
}

func TestSelectSaysWhenItLeftTagsBehind(t *testing.T) {
	many := make([]string, 0, 1385)
	for i := range cap(many) {
		many = append(many, "1.0."+itoa(i))
	}

	selected := registry.Select(many, 5, nil)
	if len(selected.Tags) != 5 {
		t.Fatalf("carried %d tags, want 5", len(selected.Tags))
	}
	if !selected.Capped() {
		t.Error("carried 5 of 1385 tags without reporting that it capped")
	}
	if selected.Total != 1385 {
		t.Errorf("reported %d tags in the repository, want 1385", selected.Total)
	}
}

func TestSelectIsStableAcrossRuns(t *testing.T) {
	tags := []string{"latest", "1.2.0", "main", "1.10.0", "sha-abc123", "1.9.0"}

	first := registry.Select(tags, 4, nil)
	for range 5 {
		again := registry.Select(tags, 4, nil)
		if !slices.Equal(first.Tags, again.Tags) {
			t.Fatalf("selected %v then %v from the same tags", first.Tags, again.Tags)
		}
	}
}

func TestVersionRejectsWhatIsNotOne(t *testing.T) {
	cases := map[string]string{
		"1.2.3":      "v1.2.3",
		"v1.2.3":     "v1.2.3",
		"1.2":        "v1.2",
		"2.0.0-rc.1": "v2.0.0-rc.1",
		"latest":     "",
		"main":       "",
		"3":          "",
		"20260805":   "",
		"sha-abc123": "",
		"":           "",
	}

	for tag, want := range cases {
		if got := registry.Version(tag); got != want {
			t.Errorf("Version(%q) = %q, want %q", tag, got, want)
		}
	}
}

func itoa(value int) string {
	if value == 0 {
		return "0"
	}

	var digits []byte
	for value > 0 {
		digits = append([]byte{byte('0' + value%10)}, digits...)
		value /= 10
	}
	return string(digits)
}
