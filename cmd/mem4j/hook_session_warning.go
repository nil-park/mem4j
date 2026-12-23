package main

import (
	"fmt"
	"io"
	"strings"
)

func formatConfigLoadError(err error) string {
	return fmt.Sprintf("mem4j 설정 파일을 불러오지 못했습니다: %s", err.Error())
}

func formatUnregisteredDirWarning(cfg hookConfig, workDirs []string) string {
	registered := make(map[string]struct{}, len(cfg.Dirs))
	for wsPath := range cfg.Dirs {
		if norm := normalizeDirPath(wsPath); norm != "" {
			registered[norm] = struct{}{}
		}
	}

	seen := make(map[string]struct{}, len(workDirs))
	var unregistered []string
	for _, raw := range workDirs {
		norm := normalizeDirPath(raw)
		if norm == "" {
			continue
		}
		if _, ok := registered[norm]; ok {
			continue
		}
		if _, dup := seen[norm]; dup {
			continue
		}
		seen[norm] = struct{}{}
		unregistered = append(unregistered, strings.TrimSpace(raw))
	}
	if len(unregistered) == 0 {
		return ""
	}

	defaultOnly := hookConfig{Default: cfg.Default}
	defaultScopes, _ := resolveConfiguredScopeSets(defaultOnly, nil)
	_, defaultEntities := resolveConfiguredEntityFilter(defaultOnly, nil)

	var fallback string
	switch {
	case len(defaultScopes) > 0 && len(defaultEntities) > 0:
		fallback = fmt.Sprintf("기본값인 %s 스코프와 %s Entity를 씁니다.", quoteConfigNames(defaultScopes), quoteConfigNames(defaultEntities))
	case len(defaultScopes) > 0:
		fallback = fmt.Sprintf("기본값인 %s 스코프를 씁니다.", quoteConfigNames(defaultScopes))
	case len(defaultEntities) > 0:
		fallback = fmt.Sprintf("기본값인 %s Entity를 씁니다.", quoteConfigNames(defaultEntities))
	default:
		fallback = "적용되는 기본값이 없습니다."
	}
	return fmt.Sprintf("세션을 시작한 경로(%s)에 mem4j 기본 스코프나 Entity가 설정되어 있지 않습니다. %s", strings.Join(unregistered, ", "), fallback)
}

func quoteConfigNames(names []string) string {
	parts := make([]string, 0, len(names))
	for _, name := range names {
		parts = append(parts, fmt.Sprintf("%q", name))
	}
	return strings.Join(parts, ", ")
}

func joinWarnings(parts ...string) string {
	var out []string
	for _, p := range parts {
		if p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, "\n")
}

func formatAgyUserNotice(msg string) string {
	if msg == "" {
		return ""
	}
	return msg + "\n이번 답변에서 사용자에게 한 줄로 알린다."
}

func prependAgyUserNotice(warning, body string) string {
	notice := formatAgyUserNotice(warning)
	if notice == "" {
		return body
	}
	if body == "" {
		return notice
	}
	return notice + "\n\n" + body
}

func emitSessionWarning(isAgy bool, stdout io.Writer, warning string) error {
	if isAgy {
		return writeAgySessionOutput(stdout, formatAgyUserNotice(warning))
	}
	return writeHookSessionOutput(stdout, "", warning)
}

func emitSessionStartFailure(isAgy bool, entry *hookLogEntry, stdout, stderr io.Writer, err error, warning string) error {
	entry.Status = "error"
	appendEntryError(entry, err)
	fmt.Fprintln(stderr, "mem4j hook:", err)
	return emitSessionWarning(isAgy, stdout, warning)
}
