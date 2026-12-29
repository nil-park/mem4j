package graph

import (
	"strings"
	"testing"
)

func TestValidateRelType(t *testing.T) {
	for _, valid := range []string{"USES", "DEPENDS_ON", "BLOCKS_READ", "V2_CALLS"} {
		if err := ValidateRelType(valid); err != nil {
			t.Errorf("ValidateRelType(%q) = %v, want nil", valid, err)
		}
	}
	for _, bad := range []string{"", "uses", "USES-DB", "123", "APPLIES_IN", "ABOUT", "A B"} {
		if err := ValidateRelType(bad); err == nil {
			t.Errorf("ValidateRelType(%q) = nil, want error", bad)
		}
	}
}

func TestToInstructionRejectsUnexpectedTypes(t *testing.T) {
	valid := map[string]any{"key": "k", "title": "t", "body": "b", "scopes": []any{"s"}}
	if got, err := toInstruction(valid); err != nil || got.Key != "k" || got.Title != "t" {
		t.Fatalf("valid record: %+v, %v", got, err)
	}
	for field, bad := range map[string]any{"key": nil, "title": nil, "body": 1, "scopes": []any{1}} {
		rec := map[string]any{}
		for k, v := range valid {
			rec[k] = v
		}
		rec[field] = bad
		if _, err := toInstruction(rec); err == nil {
			t.Errorf("%s = %v: expected an error", field, bad)
		}
	}
}

func TestGenerateShortID(t *testing.T) {
	seen := make(map[string]struct{}, 100)
	for range 100 {
		id, err := generateShortID()
		if err != nil {
			t.Fatalf("generateShortID: %v", err)
		}
		if len(id) != shortIDLength {
			t.Fatalf("len(%q) = %d, want %d", id, len(id), shortIDLength)
		}
		for _, ch := range id {
			if !strings.ContainsRune(shortIDAlphabet, ch) {
				t.Fatalf("id %q contains invalid char %q", id, ch)
			}
		}
		if _, dup := seen[id]; dup {
			t.Fatalf("duplicate short id %q", id)
		}
		seen[id] = struct{}{}
	}
}
