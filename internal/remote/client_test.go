package remote

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestNewClientReportsSetupProblems(t *testing.T) {
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "api-key.txt")
	emptyPath := filepath.Join(dir, "empty.txt")
	for path, content := range map[string]string{keyPath: "key", emptyPath: "\n"} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		url, keyPath string
		ok           bool
	}{
		{"https://mem4j.example", keyPath, true},
		{"http://127.0.0.1:8080/", keyPath, true},
		{"", keyPath, false},
		{"http://mem4j.example", keyPath, false},
		{"http://127.0.0.1.example", keyPath, false},
		{"mem4j.example", keyPath, false},
		{"https://mem4j.example", emptyPath, false},
		{"https://mem4j.example", filepath.Join(dir, "missing.txt"), false},
	} {
		_, err := NewClient(tc.url, tc.keyPath)
		if (err == nil) != tc.ok || (err != nil && !errors.Is(err, ErrSetup)) {
			t.Errorf("NewClient(%q, %q) err = %v, want ok = %v", tc.url, filepath.Base(tc.keyPath), err, tc.ok)
		}
	}
}
