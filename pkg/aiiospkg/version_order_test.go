package aiiospkg

import "testing"

func TestVersionOrderSharedVectors(t *testing.T) {
	vec := loadSharedVersionVectors(t)
	if reCutVersion.String() != vec.CutGrammarRegex {
		t.Fatalf("reCutVersion = %q, want %q from vectors/version_order.json", reCutVersion.String(), vec.CutGrammarRegex)
	}
	for _, ok := range append(append([]string{}, vec.Ordered...), vec.CutValid...) {
		if err := validVersion(ok); err != nil {
			t.Errorf("validVersion(%q) refused valid cut version: %v", ok, err)
		}
	}
	for _, bad := range vec.CutRefused {
		if err := validVersion(bad); err == nil {
			t.Errorf("validVersion(%q) admitted disallowed cut version", bad)
		}
	}
}
