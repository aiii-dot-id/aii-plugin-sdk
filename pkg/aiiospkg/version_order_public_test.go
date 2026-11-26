package aiiospkg

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

type sharedVersionVectors struct {
	Schema               string     `json:"schema"`
	CutGrammarRegex      string     `json:"cut_grammar_regex"`
	Ordered              []string   `json:"ordered"`
	CutValid             []string   `json:"cut_valid"`
	CutRefused           []string   `json:"cut_refused"`
	ReadOnlyValid        []string   `json:"read_only_valid"`
	ReadOnlyOrderedPairs [][]string `json:"read_only_ordered_pairs"`
}

func loadSharedVersionVectors(t *testing.T) sharedVersionVectors {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "vectors", "version_order.json"))
	if err != nil {
		t.Fatalf("read shared version_order.json: %v", err)
	}
	var v sharedVersionVectors
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("parse version_order.json: %v", err)
	}
	return v
}

func validCutAuthorConfig(ver string) *AuthorConfig {
	return &AuthorConfig{
		ID:                 "com.example.demo",
		Version:            ver,
		PluginFamily:       "tool_bridge",
		Interface:          AuthorInterface{ID: "com.example.demo.core", Version: 1},
		CapabilityEnvelope: []string{},
		Variants: []AuthorVariant{{
			VariantID:           "linux-x86_64-native",
			Platform:            "linux",
			Arch:                "x86_64",
			Topology:            "full_identity_host",
			ExecutionRuntime:    "native_t3_component",
			AdmissionProfile:    "platform_reserved",
			VariantCapabilities: []string{},
			Artifact:            "dist/demo",
		}},
	}
}

// TestAuthorConfigValidateEnforcesCutVersionVectors tests only the public
// AuthorConfig.Validate() entry point against vectors/version_order.json so
// the exact same test compiles on the unmodified base and fails behaviorally
// where base accepted forbidden cut versions.
func TestAuthorConfigValidateEnforcesCutVersionVectors(t *testing.T) {
	vec := loadSharedVersionVectors(t)
	for _, okVer := range append(append([]string{}, vec.Ordered...), vec.CutValid...) {
		if err := validCutAuthorConfig(okVer).Validate(); err != nil {
			t.Errorf("AuthorConfig.Validate(%q) refused valid cut version: %v", okVer, err)
		}
	}
	for _, badVer := range vec.CutRefused {
		if err := validCutAuthorConfig(badVer).Validate(); err == nil {
			t.Errorf("AuthorConfig.Validate(%q) admitted disallowed cut version", badVer)
		}
	}
}
