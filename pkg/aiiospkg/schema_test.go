package aiiospkg

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The shared vectors: every schema under "accept" passes and every
// entry under "refuse" is refused at the named keyword and path, and,
// where the entry names one, for a reason that contains its text. The
// host runs the same file against its own validator, so the two
// subsets cannot drift apart unnoticed.
func TestSchemaSubsetVectors(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "vectors", "schema_subset.json"))
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Accept []json.RawMessage `json:"accept"`
		Refuse []struct {
			Schema  json.RawMessage `json:"schema"`
			Keyword string          `json:"keyword"`
			Path    string          `json:"path"`
			Reason  string          `json:"reason"`
		} `json:"refuse"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	if len(v.Accept) == 0 || len(v.Refuse) == 0 {
		t.Fatal("the vectors must carry both accepted and refused schemas")
	}
	for i, s := range v.Accept {
		if err := CheckSchemaSubset(s); err != nil {
			t.Errorf("accept[%d] %.120s: unexpected refusal %v", i, s, err)
		}
	}
	reasons := 0
	for i, r := range v.Refuse {
		err := CheckSchemaSubset(r.Schema)
		var se *SchemaSubsetError
		if !errors.As(err, &se) || se.Keyword != r.Keyword || se.Path != r.Path {
			t.Errorf("refuse[%d] %.120s: want %s at %s, got %v", i, r.Schema, r.Keyword, r.Path, err)
			continue
		}
		if r.Reason != "" {
			reasons++
			if !strings.Contains(se.Reason, r.Reason) {
				t.Errorf("refuse[%d] %.120s: refused for %q, want a reason containing %q", i, r.Schema, se.Reason, r.Reason)
			}
		}
	}
	// The three pattern budgets each carry a refuse with its reason; a
	// file that lost them would otherwise pass on keyword and path alone.
	for _, budget := range []string{
		"pattern length 1025 exceeds limit of 1024 bytes",
		"pattern repetition expansion exceeds limit of 256",
		"pattern compiles to 1025 NFA instructions, exceeding limit of 1024",
	} {
		found := false
		for _, r := range v.Refuse {
			if r.Reason == budget {
				found = true
			}
		}
		if !found {
			t.Errorf("the vectors carry no refuse with reason %q", budget)
		}
	}
	t.Logf("%d accepts, %d refuses, %d with a reason asserted", len(v.Accept), len(v.Refuse), reasons)
}
