package registry

import (
	"regexp"
	"sort"
	"strings"

	"golang.org/x/mod/semver"
)

// DefaultLimit is how many tags one repository contributes when nothing says
// otherwise. A registry holds thousands and a catalog is not a mirror of it.
const DefaultLimit = 5

// DefaultPinned is kept whatever the ranking says, because it is the tag most
// things actually pull and it is never the highest version.
var DefaultPinned = []string{"latest"}

// versioned matches a tag worth ranking as a version. Two components are the
// floor: a bare `3` is a moving pointer and `20260805` is a date, and both
// outrank every real version when read as a major.
var versioned = regexp.MustCompile(`^v?\d+\.\d+`)

// Selection is the tags a repository contributes and how many it has.
type Selection struct {
	// Tags are carried, in the order they were chosen.
	Tags []string

	// Total is every tag the repository holds, so the catalog can say what it
	// left out rather than implying the repository is small.
	Total int
}

// Capped reports whether tags were left behind.
func (s Selection) Capped() bool { return s.Total > len(s.Tags) }

// Select takes pinned tags whatever the cap says, then the highest versions,
// then the lexical tail. Nothing depends on the order the registry returned.
func Select(tags []string, limit int, pinned []string) Selection {
	if limit <= 0 {
		limit = DefaultLimit
	}
	if pinned == nil {
		pinned = DefaultPinned
	}

	held := map[string]bool{}
	for _, tag := range tags {
		held[tag] = true
	}

	chosen := make([]string, 0, limit)
	taken := map[string]bool{}
	keep := func(tag string) {
		if !taken[tag] {
			taken[tag] = true
			chosen = append(chosen, tag)
		}
	}

	for _, tag := range pinned {
		if held[tag] {
			keep(tag)
		}
	}

	versions, rest := partition(tags, taken)
	for _, tag := range versions {
		if len(chosen) >= limit {
			break
		}
		keep(tag)
	}
	for _, tag := range rest {
		if len(chosen) >= limit {
			break
		}
		keep(tag)
	}

	return Selection{Tags: chosen, Total: len(tags)}
}

// partition splits the tags not already taken into versions ranked highest
// first and everything else ranked lexically descending, which is what puts
// the newest date-shaped tag at the front of a repository that has no versions.
func partition(tags []string, taken map[string]bool) (versions, rest []string) {
	for _, tag := range tags {
		switch {
		case taken[tag]:
			continue
		case Version(tag) != "":
			versions = append(versions, tag)
		default:
			rest = append(rest, tag)
		}
	}

	sort.SliceStable(versions, func(i, j int) bool {
		left, right := Version(versions[i]), Version(versions[j])
		if compared := semver.Compare(left, right); compared != 0 {
			return compared > 0
		}
		return versions[i] > versions[j]
	})
	sort.Sort(sort.Reverse(sort.StringSlice(rest)))

	return versions, rest
}

// Version is the comparable form of a tag, or empty when the tag is not a
// version. Precedence is left to x/mod, whose prerelease rules are fiddly
// enough that a hand-rolled comparison is usually subtly wrong.
func Version(tag string) string {
	if !versioned.MatchString(tag) {
		return ""
	}

	candidate := tag
	if !strings.HasPrefix(candidate, "v") {
		candidate = "v" + candidate
	}
	if !semver.IsValid(candidate) {
		return ""
	}
	return candidate
}
