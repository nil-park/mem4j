package main

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/nil-park/mem4j/internal/localfile"
)

const (
	defaultStateLockMaxWait  = 2 * time.Second
	defaultStateLockStaleAge = 30 * time.Second
)

var stateLockMaxWait = defaultStateLockMaxWait

func withStateLock(statePath string, fn func() error) error {
	return withStateLockParams(statePath, stateLockMaxWait, defaultStateLockStaleAge, fn)
}

func withStateLockParams(statePath string, maxWait, staleAge time.Duration, fn func() error) error {
	return localfile.WithLock(statePath, maxWait, staleAge, fn)
}

func acquireStateLock(statePath string, maxWait, staleAge time.Duration) (func(), error) {
	return localfile.AcquireLock(statePath, maxWait, staleAge)
}

func updateSessionState(statePath string, mutate func(*sessionState)) error {
	if statePath == "" {
		return nil
	}
	return withStateLock(statePath, func() error {
		st, err := loadSessionState(statePath)
		if err != nil {
			return err
		}
		mutate(&st)
		return saveSessionState(statePath, st)
	})
}

func appendUniqueStrings(dst, src []string) []string {
	if len(src) == 0 {
		return dst
	}
	seen := make(map[string]struct{}, len(dst)+len(src))
	out := make([]string, 0, len(dst)+len(src))
	for _, s := range dst {
		if s == "" {
			continue
		}
		if _, ok := seen[s]; !ok {
			seen[s] = struct{}{}
			out = append(out, s)
		}
	}
	for _, s := range src {
		if s == "" {
			continue
		}
		if _, ok := seen[s]; !ok {
			seen[s] = struct{}{}
			out = append(out, s)
		}
	}
	return out
}

func filterOutInjected(
	injectedKeys []string,
	reminders []Reminder,
	statements []Statement,
	events []Event,
) ([]Reminder, []Statement, []Event, []string, []string) {
	seen := make(map[string]struct{}, len(injectedKeys))
	for _, k := range injectedKeys {
		seen[k] = struct{}{}
	}
	var added, dropped []string
	keptR := filterKindByKey(reminders, "reminder:", func(r Reminder) string { return r.Key }, seen, &added, &dropped)
	keptS := filterKindByKey(statements, "statement:", func(s Statement) string { return s.Key }, seen, &added, &dropped)
	keptE := filterKindByKey(events, "event:", func(e Event) string { return e.Key }, seen, &added, &dropped)
	return keptR, keptS, keptE, added, dropped
}

func filterKindByKey[T any](items []T, prefix string, keyOf func(T) string, seen map[string]struct{}, added, dropped *[]string) []T {
	var kept []T
	for _, item := range items {
		tk := prefix + keyOf(item)
		if _, ok := seen[tk]; ok {
			*dropped = append(*dropped, tk)
			continue
		}
		seen[tk] = struct{}{}
		kept = append(kept, item)
		*added = append(*added, tk)
	}
	return kept
}

func pruneStaleStateFiles(dir, excludePath string, maxAge time.Duration, now time.Time) {
	if dir == "" {
		var err error
		dir, err = defaultStateDir()
		if err != nil {
			return
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	cleanExclude := ""
	if excludePath != "" {
		cleanExclude = filepath.Clean(excludePath)
	}
	cutoff := now.Add(-maxAge)
	for _, entry := range entries {
		name := entry.Name()
		isStateJSON := strings.HasSuffix(name, ".json")
		isStateTmp := strings.HasPrefix(name, ".mem4j-state-") && strings.HasSuffix(name, ".tmp")
		if entry.IsDir() || (!isStateJSON && !isStateTmp) {
			continue
		}
		fullPath := filepath.Join(dir, name)
		if cleanExclude != "" && filepath.Clean(fullPath) == cleanExclude {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.ModTime().Before(cutoff) {
			continue
		}
		_ = os.Remove(fullPath)
	}
}
