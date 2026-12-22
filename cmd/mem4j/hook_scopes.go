package main

import (
	"cmp"
	"errors"
	"maps"
	"path"
	"runtime"
	"slices"
	"strings"
)

type workspaceScopeEntry struct {
	rawKey   string
	normPath string
	scopes   []string
}

func resolveConfiguredScopeSets(cfg hookConfig, workDirs []string) (add, excluded []string) {
	normDirs := make([]string, 0, len(workDirs))
	for _, d := range workDirs {
		if nd := normalizeDirPath(d); nd != "" {
			normDirs = append(normDirs, nd)
		}
	}
	if len(normDirs) == 0 {
		normDirs = []string{""}
	}

	wsEntries := make([]workspaceScopeEntry, 0, len(cfg.Workspaces))
	for wsPath, wsScopes := range cfg.Workspaces {
		normWS := normalizeDirPath(wsPath)
		if normWS == "" {
			continue
		}
		wsEntries = append(wsEntries, workspaceScopeEntry{
			rawKey:   wsPath,
			normPath: normWS,
			scopes:   wsScopes,
		})
	}
	slices.SortFunc(wsEntries, func(a, b workspaceScopeEntry) int {
		return cmp.Or(cmp.Compare(len(a.normPath), len(b.normPath)), strings.Compare(a.rawKey, b.rawKey))
	})

	totalAdd := make(map[string]struct{})
	totalExcluded := make(map[string]struct{})
	for _, dir := range normDirs {
		active := make(map[string]struct{})
		excl := make(map[string]struct{})
		applyScopeEntries(cfg.Scopes, active, excl)
		for _, ws := range wsEntries {
			if matchesWorkspace(ws.normPath, dir) {
				applyScopeEntries(ws.scopes, active, excl)
			}
		}
		for s := range active {
			totalAdd[s] = struct{}{}
		}
		for s := range excl {
			totalExcluded[s] = struct{}{}
		}
	}
	return slices.Sorted(maps.Keys(totalAdd)), slices.Sorted(maps.Keys(totalExcluded))
}

func parseScopeConfigEntry(raw string) (name string, exclude bool, ok bool) {
	s := strings.TrimSpace(normalizeText(raw))
	if s == "" {
		return "", false, false
	}
	if strings.HasPrefix(s, "-") {
		name = strings.TrimSpace(s[1:])
		if name == "" {
			return "", false, false
		}
		return name, true, true
	}
	return s, false, true
}

func applyScopeEntries(entries []string, active, excluded map[string]struct{}) {
	for _, raw := range entries {
		name, exclude, ok := parseScopeConfigEntry(raw)
		if !ok {
			continue
		}
		if exclude {
			delete(active, name)
			excluded[name] = struct{}{}
			continue
		}
		active[name] = struct{}{}
		delete(excluded, name)
	}
}

func matchesWorkspace(normWS, dir string) bool {
	return dir == normWS || strings.HasPrefix(dir, normWS+"/")
}

func normalizeDirPath(p string) string {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return ""
	}
	cleaned := path.Clean(strings.ReplaceAll(trimmed, "\\", "/"))
	if cleaned != "/" {
		cleaned = strings.TrimRight(cleaned, "/")
	}
	if runtime.GOOS == "windows" {
		cleaned = strings.ToLower(cleaned)
	}
	return normalizeText(cleaned)
}

func mergeScopeSlices(a, b []string) []string {
	merged := make([]string, 0, len(a)+len(b))
	for _, list := range [][]string{a, b} {
		for _, s := range list {
			if n := normalizeText(s); n != "" {
				merged = append(merged, n)
			}
		}
	}
	out := dedup(merged)
	slices.Sort(out)
	return out
}

func excludeScopeSlices(base, excluded []string) []string {
	if len(base) == 0 || len(excluded) == 0 {
		return base
	}
	excl := scopeSet(excluded)
	out := make([]string, 0, len(base))
	for _, s := range base {
		if _, drop := excl[s]; !drop {
			out = append(out, s)
		}
	}
	return out
}

func scopeSet(scopes []string) map[string]struct{} {
	set := make(map[string]struct{}, len(scopes))
	for _, s := range scopes {
		if n := normalizeText(s); n != "" {
			set[n] = struct{}{}
		}
	}
	return set
}

func filterExcludedScopes(scopes []Scope, excluded []string) []Scope {
	if len(scopes) == 0 || len(excluded) == 0 {
		return scopes
	}
	excl := scopeSet(excluded)
	out := make([]Scope, 0, len(scopes))
	for _, sc := range scopes {
		if _, drop := excl[normalizeText(sc.Name)]; !drop {
			out = append(out, sc)
		}
	}
	return out
}

func applyInstructionRecallScopes(st sessionState, requested []string) (next sessionState, active, blocked []string, err error) {
	excl := scopeSet(st.ExcludedScopes)
	var allowed []string
	for _, sc := range requested {
		n := normalizeText(sc)
		if n == "" {
			continue
		}
		if _, drop := excl[n]; drop {
			blocked = append(blocked, n)
			continue
		}
		allowed = append(allowed, n)
	}
	blocked = mergeScopeSlices(blocked, nil)
	next = st
	next.Scopes = mergeScopeSlices(st.Scopes, allowed)
	active = next.activeScopes(nil)
	if len(active) == 0 {
		if len(blocked) > 0 || len(next.Scopes) > 0 {
			return next, nil, blocked, errors.New("instruction recall: all scopes are excluded in this session")
		}
		return next, nil, blocked, errors.New("instruction recall: no scopes specified or stored in state")
	}
	return next, active, blocked, nil
}
