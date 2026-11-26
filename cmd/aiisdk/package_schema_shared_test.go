package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-plugin-sdk/pkg/aiiospkg"
)

// ONE SCHEMA TWO OPERATIONS SHARE STILL PACKS, AND IS CHECKED ONCE. Its
// pattern sits at the host's byte budget, 1024 bytes, which passes. The
// shared file is staged as written, under the path both operations name.
func TestThePackerChecksASchemaTwoOperationsShareOnce(t *testing.T) {
	iface := aiiospkg.AuthorInterface{ID: "org.example.search", Version: 1}
	variant := aiiospkg.AuthorVariant{VariantID: "wasm", ExecutionRuntime: "wasm_component"}
	dir := t.TempDir()
	shared := []byte(`{"type":"object","properties":{"q":{"type":"string","pattern":"^[` + strings.Repeat("a", 1020) + `]$"}},"required":["q"]}`)
	out := []byte(`{"type":"object"}`)
	writeMember(t, dir, "schemas/shared_in.json", shared)
	writeMember(t, dir, "schemas/out.json", out)
	descriptors := []byte(`[` +
		`{"id":"search","summary":"finds","effects":"read.internal","input":"schemas/shared_in.json","output":"schemas/out.json"},` +
		`{"id":"lookup","summary":"looks up","effects":"read.internal","input":"schemas/shared_in.json"}]`)
	root := stagedBeforeSchemas(t, iface, variant, descriptors)
	install := root.files
	staged := len(install)

	calls := map[string]int{}
	prev := checkSchemaSubset
	checkSchemaSubset = func(raw []byte) error {
		calls[string(raw)]++
		return prev(raw)
	}
	defer func() { checkSchemaSubset = prev }()

	if err := addSchemaFiles(root, descriptors, dir); err != nil {
		t.Fatalf("a valid schema shared by two operations must pack: %v", err)
	}
	if !bytes.Equal(install["schemas/shared_in.json"], shared) || !bytes.Equal(install["schemas/out.json"], out) {
		t.Fatal("the schema files must be staged as written, under the paths the operations name")
	}
	if len(install) != staged+2 {
		t.Fatalf("staged %d members, want the %d before plus the 2 schema files", len(install), staged)
	}
	if calls[string(shared)] != 1 || calls[string(out)] != 1 || len(calls) != 2 {
		t.Fatalf("subset checks by file: shared %d, out %d, %d distinct; want each file checked once", calls[string(shared)], calls[string(out)], len(calls))
	}
}
