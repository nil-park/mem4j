package main

import (
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"slices"
	"strings"
)

type sessionEntityState struct {
	enabled  bool
	defaults []string
	active   []string
}

type sessionEntityContext struct {
	sessionEntityState
	allNames []string
	missing  []string
}

func resolveConfiguredEntityFilter(cfg hookConfig, workDirs []string) (restricted bool, defaults []string) {
	hasDefault := cfg.Default.Entities != nil
	total := make(map[string]struct{})
	for _, raw := range cfg.Default.Entities {
		if name := strings.TrimSpace(normalizeText(raw)); name != "" {
			total[name] = struct{}{}
		}
	}

	normDirs := make([]string, 0, len(workDirs))
	for _, d := range workDirs {
		if nd := normalizeDirPath(d); nd != "" {
			normDirs = append(normDirs, nd)
		}
	}
	if len(normDirs) == 0 && !hasDefault {
		return false, nil
	}

	entitiesByDir := make(map[string][]string, len(cfg.Dirs))
	for wsPath, wsCfg := range cfg.Dirs {
		if wsCfg.Entities == nil {
			continue
		}
		if normWS := normalizeDirPath(wsPath); normWS != "" {
			entitiesByDir[normWS] = wsCfg.Entities
		}
	}

	for _, dir := range normDirs {
		wsEntities, ok := entitiesByDir[dir]
		if !ok {
			if !hasDefault {
				return false, nil
			}
			continue
		}
		for _, raw := range wsEntities {
			if name := strings.TrimSpace(normalizeText(raw)); name != "" {
				total[name] = struct{}{}
			}
		}
	}
	if len(total) == 0 {
		return true, nil
	}
	return true, slices.Sorted(maps.Keys(total))
}

func mergeEntitySlices(a, b []string) []string {
	merged := make([]string, 0, len(a)+len(b))
	for _, list := range [][]string{a, b} {
		for _, e := range list {
			if n := strings.TrimSpace(normalizeText(e)); n != "" {
				merged = append(merged, n)
			}
		}
	}
	out := dedup(merged)
	slices.Sort(out)
	return out
}

func buildSessionEntityContext(es sessionEntityState, all []Entity) sessionEntityContext {
	known := make(map[string]struct{}, len(all))
	allNames := make([]string, 0, len(all))
	for _, e := range all {
		name := strings.TrimSpace(normalizeText(e.Name))
		if name == "" {
			continue
		}
		if _, seen := known[name]; !seen {
			known[name] = struct{}{}
			allNames = append(allNames, name)
		}
	}
	slices.Sort(allNames)

	validDefaults := filterKnownEntities(es.defaults, known)
	validActive := filterKnownEntities(es.active, known)
	var missing []string
	for _, raw := range es.defaults {
		name := strings.TrimSpace(normalizeText(raw))
		if name != "" {
			if _, ok := known[name]; !ok {
				missing = append(missing, name)
			}
		}
	}
	return sessionEntityContext{
		sessionEntityState: sessionEntityState{
			enabled:  es.enabled,
			defaults: validDefaults,
			active:   validActive,
		},
		allNames: allNames,
		missing:  mergeEntitySlices(missing, nil),
	}
}

func filterKnownEntities(names []string, known map[string]struct{}) []string {
	var out []string
	for _, raw := range names {
		name := strings.TrimSpace(normalizeText(raw))
		if _, ok := known[name]; ok {
			out = append(out, name)
		}
	}
	return mergeEntitySlices(out, nil)
}

func recordEntityFilterLog(entry *hookLogEntry, es sessionEntityState) {
	if es.enabled {
		entry.EntityFilter = true
		entry.ActiveEntities = es.active
	}
}

func recordMissingEntities(entry *hookLogEntry, stderr io.Writer, missing []string) {
	if len(missing) == 0 {
		return
	}
	entry.MissingEntities = missing
	fmt.Fprintf(stderr, "mem4j hook: unknown entity in config: %s\n", strings.Join(missing, ", "))
}

func formatEntityFlags(names []string) string {
	parts := make([]string, 0, len(names))
	for _, name := range names {
		parts = append(parts, fmt.Sprintf("-entity %q", name))
	}
	return strings.Join(parts, " ")
}

func formatSessionEntitySection(ctx sessionEntityContext, statePath string, omitNames bool) string {
	if !ctx.enabled {
		return ""
	}
	var b strings.Builder
	b.WriteString("### 활성 Entity 필터\n\n")
	if len(ctx.active) > 0 {
		fmt.Fprintf(&b, "이 세션에는 다음 Entity에 연결된 Statement와 Event만 자동으로 주입한다: %s\n", strings.Join(ctx.active, ", "))
	} else {
		b.WriteString("이 세션에는 자동으로 주입할 Statement와 Event가 없다.\n")
	}
	if len(ctx.missing) > 0 {
		fmt.Fprintf(&b, "설정된 기본 Entity 중 그래프에 없는 이름: %s (오타 여부를 확인한다)\n", strings.Join(ctx.missing, ", "))
	}
	target := "아래 Entity"
	if omitNames || len(ctx.allNames) == 0 {
		target = "다른 Entity"
	}
	if statePath != "" {
		fmt.Fprintf(&b, "작업이 %s와 관련되면 사용자에게 묻지 말고 먼저 추가한다: `mem4j entity use -state %q -name \"<Entity>\"`\n", target, filepath.ToSlash(statePath))
	} else {
		fmt.Fprintf(&b, "작업이 %s와 관련되면 `mem4j statement recall -entity \"<Entity>\" -query \"<질의>\"` 또는 `mem4j event recall -entity \"<Entity>\" -query \"<질의>\"`로 조회한다.\n", target)
	}
	if len(ctx.defaults) > 0 {
		fmt.Fprintf(&b, "새 기억(Statement, Event)이 이 디렉터리의 작업에 관한 것이면, 다른 Entity에 연결하더라도 해당하는 기본 Entity(%s) 하나 이상에 함께 연결한다.\n", strings.Join(ctx.defaults, ", "))
	}
	if omitNames {
		b.WriteString("등록된 전체 Entity 목록이 컨텍스트 길이 제한을 넘어 생략되었다. `mem4j entity list` 또는 `mem4j entity recall -query \"<질의>\"`로 조회한다.\n")
	} else if len(ctx.allNames) > 0 {
		fmt.Fprintf(&b, "등록된 전체 Entity: %s\n", strings.Join(ctx.allNames, ", "))
	}
	return strings.TrimRight(b.String(), "\n")
}
