package main

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
)

type dirConfig struct {
	Scopes   []string
	Entities []string
}

type hookConfig struct {
	Default dirConfig
	Dirs    map[string]dirConfig
	Memory  *bool
}

func (c hookConfig) memoryEnabled() bool {
	return c.Memory == nil || *c.Memory
}

func loadHookConfigBestEffort(path string) hookConfig {
	cfg, err := loadHookConfig(path)
	if err != nil {
		return hookConfig{}
	}
	return cfg
}

func checkWorkerMemoryEnabled(configPath string, entry *hookLogEntry) bool {
	cfg := loadHookConfigBestEffort(configPath)
	if !cfg.memoryEnabled() {
		entry.Status = "skipped"
		entry.Reason = "memory_disabled"
		return false
	}
	return true
}

func defaultMem4jDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	return filepath.Join(home, ".config", "mem4j"), nil
}

func defaultConfigPath() (string, error) {
	dir, err := defaultMem4jDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "config.json"), nil
}

func defaultHookLogPath() (string, error) {
	dir, err := defaultMem4jDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "hook.log"), nil
}

func defaultStateDir() (string, error) {
	dir, err := defaultMem4jDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "state"), nil
}

func loadHookConfig(path string) (hookConfig, error) {
	if path == "" {
		var err error
		path, err = defaultConfigPath()
		if err != nil {
			return hookConfig{}, err
		}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return hookConfig{}, fmt.Errorf("read hook config %s: %w", path, err)
	}
	return parseHookConfig(raw, path)
}

func parseHookConfig(raw []byte, path string) (hookConfig, error) {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		return hookConfig{}, fmt.Errorf("parse hook config %s: %w", path, err)
	}
	var cfg hookConfig
	seenDirs := make(map[string]string)
	for _, key := range slices.Sorted(maps.Keys(top)) {
		val := top[key]
		if key == "default" {
			dc, mem, err := parseDirConfig(val, key, path, true)
			if err != nil {
				return hookConfig{}, err
			}
			cfg.Default = dc
			cfg.Memory = mem
			continue
		}
		if !isConfigDirPath(key) {
			return hookConfig{}, fmt.Errorf("parse hook config %s: unknown top-level key %q", path, key)
		}
		norm := normalizeDirPath(key)
		if prev, dup := seenDirs[norm]; dup {
			return hookConfig{}, fmt.Errorf("parse hook config %s: duplicate directory keys %q and %q", path, prev, key)
		}
		seenDirs[norm] = key
		dc, _, err := parseDirConfig(val, key, path, false)
		if err != nil {
			return hookConfig{}, err
		}
		if cfg.Dirs == nil {
			cfg.Dirs = make(map[string]dirConfig)
		}
		cfg.Dirs[key] = dc
	}
	return cfg, nil
}

func parseDirConfig(raw json.RawMessage, parentKey, path string, allowMemory bool) (dirConfig, *bool, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return dirConfig{}, nil, fmt.Errorf("parse hook config %s: key %q: %w", path, parentKey, err)
	}
	var dc dirConfig
	var memory *bool
	for _, key := range slices.Sorted(maps.Keys(fields)) {
		val := fields[key]
		switch key {
		case "scopes":
			if err := json.Unmarshal(val, &dc.Scopes); err != nil {
				return dirConfig{}, nil, fmt.Errorf("parse hook config %s: key %q.%s: %w", path, parentKey, key, err)
			}
		case "entities":
			if err := json.Unmarshal(val, &dc.Entities); err != nil {
				return dirConfig{}, nil, fmt.Errorf("parse hook config %s: key %q.%s: %w", path, parentKey, key, err)
			}
		case "memory":
			if !allowMemory {
				return dirConfig{}, nil, fmt.Errorf("parse hook config %s: unknown key %q in %q", path, key, parentKey)
			}
			if err := json.Unmarshal(val, &memory); err != nil {
				return dirConfig{}, nil, fmt.Errorf("parse hook config %s: key %q.%s: %w", path, parentKey, key, err)
			}
		default:
			return dirConfig{}, nil, fmt.Errorf("parse hook config %s: unknown key %q in %q", path, key, parentKey)
		}
	}
	return dc, memory, nil
}

func isConfigDirPath(p string) bool {
	s := strings.ReplaceAll(strings.TrimSpace(p), "\\", "/")
	if strings.HasPrefix(s, "/") {
		return true
	}
	return len(s) >= 3 && (('a' <= s[0] && s[0] <= 'z') || ('A' <= s[0] && s[0] <= 'Z')) && s[1] == ':' && s[2] == '/'
}

func claudeWorkDirs(cwd string) []string {
	if projectDir := strings.TrimSpace(os.Getenv("CLAUDE_PROJECT_DIR")); projectDir != "" {
		return []string{projectDir}
	}
	if cwd != "" {
		return []string{cwd}
	}
	return nil
}

func shouldRecallPrompt(prompt string) bool {
	trimmed := strings.TrimSpace(normalizeText(prompt))
	if trimmed == "" {
		return false
	}
	if containsHangul(trimmed) {
		stripped := strings.TrimRightFunc(trimmed, func(r rune) bool {
			return unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r)
		})
		count := 0
		for _, r := range stripped {
			if !unicode.IsSpace(r) {
				count++
			}
		}
		return count >= 4
	}
	return len(strings.Fields(trimmed)) >= 2
}

func containsHangul(s string) bool {
	for _, r := range s {
		if unicode.In(r, unicode.Hangul) {
			return true
		}
	}
	return false
}
