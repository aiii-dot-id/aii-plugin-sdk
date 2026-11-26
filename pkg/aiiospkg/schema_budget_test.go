package aiiospkg

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"regexp/syntax"
	"strings"
	"testing"
)

// The host's pattern budgets, case by case: the cases the host holds
// its own compilePattern to (aii-os internal/jsonschema bounds_test.go,
// HOST.schema-pattern-bound), each refused for the same reason here, and
// each refused pattern one RE2 alone would compile.
func TestSchemaPatternBudgets(t *testing.T) {
	for _, tc := range []struct {
		name    string
		pattern string
		reason  string // "" accepts
	}{
		{"repeat_at_limit", "^a{256}$", ""},
		{"repeat_over_limit", "^a{257}$", "pattern repetition expansion exceeds limit of 256"},
		{"cumulative_repeats_over_limit", "^a{150}b{150}$", "pattern repetition expansion exceeds limit of 256"},
		{"unbounded_min_over_limit", "^a{257,}$", "pattern repetition expansion exceeds limit of 256"},
		{"nested_repeat_at_limit", "^(?:a{16}){16}$", ""},
		{"nested_repeat_over_limit", "^(?:a{17}){16}$", "pattern repetition expansion exceeds limit of 256"},
		// The host measures what is repeated before a zero count, so a
		// zero count does not excuse an over-limit part.
		{"zero_count_over_limit_part", "^(?:a{300}){0}$", "pattern repetition expansion exceeds limit of 256"},
		{"bytes_at_limit", "^[" + strings.Repeat("a", 1020) + "]$", ""},
		{"bytes_over_limit", "^[" + strings.Repeat("a", 1021) + "]$", "pattern length 1025 exceeds limit of 1024 bytes"},
		{"nfa_insts_under_limit", "^(?:[a-z][0-9][a-z][0-9][a-z]){180}$", ""},
		{"nfa_insts_over_limit", "^(?:[a-z][0-9][a-z][0-9][a-z]){220}$", "NFA instructions, exceeding limit of 1024"},
		{"real_unicode_class", `^[^\p{Cc}\p{Cf}\p{Zl}\p{Zp}]+$`, ""},
		{"not_re2", "(", "not RE2 syntax: "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := json.Marshal(map[string]any{"type": "string", "pattern": tc.pattern})
			if err != nil {
				t.Fatal(err)
			}
			err = CheckSchemaSubset(raw)
			if tc.reason == "" {
				if err != nil {
					t.Fatalf("pattern %.80q: unexpected refusal %v", tc.pattern, err)
				}
				return
			}
			var se *SchemaSubsetError
			if !errors.As(err, &se) || se.Keyword != "pattern" || se.Path != "#" {
				t.Fatalf("pattern %.80q: want a refusal at # keyword pattern, got %v", tc.pattern, err)
			}
			if !strings.Contains(se.Reason, tc.reason) {
				t.Fatalf("pattern %.80q: refused for %q, want %q", tc.pattern, se.Reason, tc.reason)
			}
			if tc.name != "not_re2" {
				if _, err := regexp.Compile(tc.pattern); err != nil {
					t.Fatalf("pattern %.80q: RE2 alone refuses it (%v), so it does not show the budget", tc.pattern, err)
				}
			}
		})
	}
}

// The released id.aiii.voice 0.1.0-beta.12.1 format-exclusion pattern,
// the one HOST.schema-pattern-bound raised the byte budget for: 574
// bytes, no counted repetition, 13 instructions. It passes here too.
func TestSchemaPatternReleasedVoicePatternPasses(t *testing.T) {
	const voiceReleasedPat = "^[^\\x00-\\x1f\\x7f-\\x9f\\xad\u0600-\u0605\u061c\u06dd\u070f\u0890-\u0891\u08e2\u180e\u200b-\u200f\u2028-\u202e\u2060-\u2064\u2066-\u206f\ufeff\ufff9-\ufffb\U000110bd\U000110cd\U00013430-\U0001343f\U0001bca0-\U0001bca3\U0001d173-\U0001d17a\U000e0001\U000e0020-\U000e007f]*(?:[^\\x00-\\x20\\x7f-\\xa0\\xad\u0600-\u0605\u061c\u06dd\u070f\u0890-\u0891\u08e2\u1680\u180e\u2000-\u200f\u2028-\u202f\u205f-\u2064\u2066-\u206f\u3000\ufeff\ufff9-\ufffb\U000110bd\U000110cd\U00013430-\U0001343f\U0001bca0-\U0001bca3\U0001d173-\U0001d17a\U000e0001\U000e0020-\U000e007f](?:[\u200c\u200d][^\\x00-\\x20\\x7f-\\xa0\\xad\u0600-\u0605\u061c\u06dd\u070f\u0890-\u0891\u08e2\u1680\u180e\u2000-\u200f\u2028-\u202f\u205f-\u2064\u2066-\u206f\u3000\ufeff\ufff9-\ufffb\U000110bd\U000110cd\U00013430-\U0001343f\U0001bca0-\U0001bca3\U0001d173-\U0001d17a\U000e0001\U000e0020-\U000e007f])+[^\\x00-\\x1f\\x7f-\\x9f\\xad\u0600-\u0605\u061c\u06dd\u070f\u0890-\u0891\u08e2\u180e\u200b-\u200f\u2028-\u202e\u2060-\u2064\u2066-\u206f\ufeff\ufff9-\ufffb\U000110bd\U000110cd\U00013430-\U0001343f\U0001bca0-\U0001bca3\U0001d173-\U0001d17a\U000e0001\U000e0020-\U000e007f]*)*$"
	if len(voiceReleasedPat) != 574 {
		t.Fatalf("voiceReleasedPat length = %d, want 574", len(voiceReleasedPat))
	}
	sum := sha256.Sum256([]byte(voiceReleasedPat))
	if got := hex.EncodeToString(sum[:]); got != "b2a77a8ce7bdbbd11b010a88136625494a234245b39554c8ac1cdd7871a588c5" {
		t.Fatalf("voiceReleasedPat sha256 = %s", got)
	}
	bytes, rep, insts := measurePattern(t, voiceReleasedPat)
	if bytes != 574 || rep != 0 || insts != 13 {
		t.Fatalf("voiceReleasedPat measures bytes=%d repeat=%d insts=%d, want 574, 0, 13", bytes, rep, insts)
	}
	raw, err := json.Marshal(map[string]any{"type": "string", "pattern": voiceReleasedPat})
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckSchemaSubset(raw); err != nil {
		t.Fatalf("released voice pattern refused: %v", err)
	}
}

// measurePattern returns a pattern's three measures exactly, with no
// budget applied: bytes, counted-repetition expansion, and instructions.
func measurePattern(t *testing.T, p string) (bytes, rep, insts int) {
	t.Helper()
	re, err := syntax.Parse(p, syntax.Perl)
	if err != nil {
		t.Fatalf("parse %.80q: %v", p, err)
	}
	rep, ok := schemaRepeatExpansion(re, 1<<30)
	if !ok {
		t.Fatalf("measure %.80q: expansion past 1<<30", p)
	}
	prog, err := syntax.Compile(re.Simplify())
	if err != nil {
		t.Fatalf("compile %.80q: %v", p, err)
	}
	return len(p), rep, len(prog.Inst)
}

// The budget vectors sit where they claim: for each budget, an accept at
// exactly its limit and a refuse one past it, both of which RE2 alone
// compiles, with the other two measures at most half their limits, so
// only the named budget can refuse.
func TestSchemaPatternBudgetVectorsSitOnTheirBoundaries(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "vectors", "schema_subset.json"))
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Accept []map[string]any `json:"accept"`
		Refuse []struct {
			Schema map[string]any `json:"schema"`
			Reason string         `json:"reason"`
		} `json:"refuse"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	type measured struct{ m [3]int }
	var accepts, refuses []measured
	refuseReason := map[[3]int]string{}
	for _, s := range v.Accept {
		if p, ok := s["pattern"].(string); ok {
			b, r, n := measurePattern(t, p)
			accepts = append(accepts, measured{[3]int{b, r, n}})
		}
	}
	for _, e := range v.Refuse {
		p, ok := e.Schema["pattern"].(string)
		if !ok || e.Reason == "" || strings.HasPrefix(e.Reason, "not RE2") {
			continue
		}
		if _, err := regexp.Compile(p); err != nil {
			t.Errorf("refuse %.80q: RE2 alone refuses it (%v)", p, err)
		}
		b, r, n := measurePattern(t, p)
		refuses = append(refuses, measured{[3]int{b, r, n}})
		refuseReason[[3]int{b, r, n}] = e.Reason
	}
	limits := [3]int{schemaMaxPatternBytes, schemaMaxPatternRepeatExpansion, schemaMaxPatternInsts}
	names := [3]string{"bytes", "repeat expansion", "instructions"}
	reasons := [3]string{"pattern length", "pattern repetition expansion", "NFA instructions"}
	onBoundary := func(set []measured, i, at int) (measured, bool) {
		for _, x := range set {
			if x.m[i] != at {
				continue
			}
			inside := true
			for j := range limits {
				if j != i && x.m[j] > limits[j]/2 {
					inside = false
				}
			}
			if inside {
				return x, true
			}
		}
		return measured{}, false
	}
	for i := range limits {
		a, ok := onBoundary(accepts, i, limits[i])
		if !ok {
			t.Errorf("%s: no accept at exactly %d with the other measures well inside", names[i], limits[i])
		}
		r, ok := onBoundary(refuses, i, limits[i]+1)
		if !ok {
			t.Errorf("%s: no refuse at exactly %d with the other measures well inside", names[i], limits[i]+1)
		} else if !strings.Contains(refuseReason[r.m], reasons[i]) {
			t.Errorf("%s: the refuse at %d carries reason %q, which does not name the budget", names[i], limits[i]+1, refuseReason[r.m])
		}
		t.Logf("%s: accept bytes/repeat/insts=%v, refuse=%v", names[i], a.m, r.m)
	}
}
