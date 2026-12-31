package recalllog

import (
	"bytes"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testCipher(t *testing.T, fill byte) *Cipher {
	t.Helper()
	c, err := NewCipher(bytes.Repeat([]byte{fill}, keyBytes))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestBodyOpensOnlyInItsOwnRecord(t *testing.T) {
	c, id := testCipher(t, 1), NewID()
	sealed, err := c.Seal(Inject, id, Body{Text: "주입한 <글>"})
	if err != nil {
		t.Fatal(err)
	}
	if body, err := c.Open(Inject, id, sealed); err != nil || body.Text != "주입한 <글>" {
		t.Errorf("body = %+v, err = %v", body, err)
	}
	for name, open := range map[string]func() (Body, error){
		"another record": func() (Body, error) { return c.Open(Inject, NewID(), sealed) },
		"another type":   func() (Body, error) { return c.Open(Query, id, sealed) },
		"another key":    func() (Body, error) { return testCipher(t, 2).Open(Inject, id, sealed) },
		"cut":            func() (Body, error) { return c.Open(Inject, id, sealed[:8]) },
		"empty":          func() (Body, error) { return c.Open(Inject, id, "") },
	} {
		if body, err := open(); err == nil {
			t.Errorf("%s: opened %+v", name, body)
		}
	}
}

func TestReadCipherRejectsBadKeys(t *testing.T) {
	dir := t.TempDir()
	for name, tc := range map[string]struct {
		content string
		ok      bool
	}{
		"32 bytes":   {base64.StdEncoding.EncodeToString(make([]byte, 32)) + "\r\n", true},
		"16 bytes":   {base64.StdEncoding.EncodeToString(make([]byte, 16)), false},
		"not base64": {strings.Repeat("!", 44), false},
		"empty":      {"\n", false},
	} {
		path := filepath.Join(dir, "key.txt")
		if err := os.WriteFile(path, []byte(tc.content), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadCipher(path); (err == nil) != tc.ok {
			t.Errorf("%s: err = %v, want ok = %v", name, err, tc.ok)
		}
	}
	if _, err := ReadCipher(filepath.Join(dir, "missing.txt")); err == nil {
		t.Error("missing file: want an error")
	}
}
