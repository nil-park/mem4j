package recall

import (
	"slices"
	"strings"

	"github.com/nil-park/mem4j/internal/graph"
	"golang.org/x/text/unicode/norm"
)

type EntityState struct {
	Enabled  bool
	Defaults []string
}

type EntityContext struct {
	EntityState
	AllNames []string
	Missing  []string
}

func MergeEntityNames(a, b []string) []string {
	merged := make([]string, 0, len(a)+len(b))
	for _, list := range [][]string{a, b} {
		for _, e := range list {
			if n := strings.TrimSpace(norm.NFC.String(e)); n != "" {
				merged = append(merged, n)
			}
		}
	}
	out := appendUniqueStrings(nil, merged)
	slices.Sort(out)
	return out
}

func ResolveEntities(es EntityState, all []graph.Entity) EntityContext {
	known := make(map[string]struct{}, len(all))
	allNames := make([]string, 0, len(all))
	for _, e := range all {
		name := strings.TrimSpace(norm.NFC.String(e.Name))
		if name == "" {
			continue
		}
		if _, seen := known[name]; !seen {
			known[name] = struct{}{}
			allNames = append(allNames, name)
		}
	}
	slices.Sort(allNames)

	validDefaults := filterKnownEntities(es.Defaults, known)
	var missing []string
	for _, raw := range es.Defaults {
		name := strings.TrimSpace(norm.NFC.String(raw))
		if name != "" {
			if _, ok := known[name]; !ok {
				missing = append(missing, name)
			}
		}
	}
	return EntityContext{
		EntityState: EntityState{
			Enabled:  es.Enabled,
			Defaults: validDefaults,
		},
		AllNames: allNames,
		Missing:  MergeEntityNames(missing, nil),
	}
}

func filterKnownEntities(names []string, known map[string]struct{}) []string {
	var out []string
	for _, raw := range names {
		name := strings.TrimSpace(norm.NFC.String(raw))
		if _, ok := known[name]; ok {
			out = append(out, name)
		}
	}
	return MergeEntityNames(out, nil)
}
