package main

import (
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/nil-park/mem4j/internal/memtext"
	"github.com/nil-park/mem4j/internal/recall"
)

type (
	sessionEntityState   = recall.EntityState
	sessionEntityContext = recall.EntityContext
)

func resolveConfiguredEntityFilter(cfg hookConfig, workDirs []string) (restricted bool, defaults []string) {
	hasDefault := cfg.Default.Entities != nil
	total := make(map[string]struct{})
	for _, raw := range cfg.Default.Entities {
		if name := strings.TrimSpace(memtext.NormalizeText(raw)); name != "" {
			total[name] = struct{}{}
		}
	}

	normDirs := normalizeWorkDirs(workDirs)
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
			if name := strings.TrimSpace(memtext.NormalizeText(raw)); name != "" {
				total[name] = struct{}{}
			}
		}
	}
	if len(total) == 0 {
		return true, nil
	}
	return true, slices.Sorted(maps.Keys(total))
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

func formatSessionEntitySection(ctx sessionEntityContext) string {
	if !ctx.Enabled {
		return ""
	}
	if len(ctx.Defaults) == 0 && len(ctx.Missing) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("### 기본 Entity\n\n")
	if len(ctx.Defaults) > 0 {
		fmt.Fprintf(&b, "이 세션의 기본 Entity: %s\n", strings.Join(ctx.Defaults, ", "))
	}
	if len(ctx.Missing) > 0 {
		fmt.Fprintf(&b, "설정된 기본 Entity 중 그래프에 없는 이름: %s (오타 여부를 확인한다)\n", strings.Join(ctx.Missing, ", "))
	}
	if len(ctx.Defaults) > 0 {
		fmt.Fprintf(&b, "새 기억(Statement, Event)이 이 디렉터리의 작업에 관한 것이면, 다른 Entity에 연결하더라도 해당하는 기본 Entity(%s) 하나 이상에 함께 연결한다.\n", strings.Join(ctx.Defaults, ", "))
	}
	return strings.TrimRight(b.String(), "\n")
}
