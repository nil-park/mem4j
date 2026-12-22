package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode"
)

type hookConfig struct {
	Scopes            []string            `json:"scopes"`
	Workspaces        map[string][]string `json:"workspaces"`
	WorkspaceEntities map[string][]string `json:"workspaceEntities,omitempty"`
	Memory            *bool               `json:"memory,omitempty"`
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
	var cfg hookConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return hookConfig{}, fmt.Errorf("parse hook config %s: %w", path, err)
	}
	return cfg, nil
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
