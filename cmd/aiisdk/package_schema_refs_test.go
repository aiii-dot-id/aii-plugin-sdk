package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-plugin-sdk/pkg/aiiospkg"
)

// writeMember writes one file under the plugin directory, making its
// parent directories.
func writeMember(t *testing.T, dir, rel string, b []byte) {
	t.Helper()
	path := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

// stagedBeforeSchemas is the install-root as the packer holds it when it
// reaches the descriptors' schema references: the interface's descriptor
// list, a variant's artifact and a declaration (package.go stages these
// first, under the same names and roles).
func stagedBeforeSchemas(t *testing.T, iface aiiospkg.AuthorInterface, v aiiospkg.AuthorVariant, descriptors []byte) *installRoot {
	t.Helper()
	root := newInstallRoot()
	for _, m := range []struct {
		rel  string
		role memberRole
		b    []byte
	}{
		{aiiospkg.SchemaFileRel(iface), roleInterface, descriptors},
		{aiiospkg.EntrypointRel(v), roleArtifact, []byte("\x00asm\x01\x00\x00\x00")},
		{aiiospkg.SettingsFile, roleSettings, []byte(`{"settings":[]}`)},
	} {
		if err := root.stage(m.rel, m.role, m.b); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// A SCHEMA REFERENCE TO A MEMBER THE PACKAGE STAGES FOR ANOTHER ROLE IS
// REFUSED, NOT TAKEN AS ALREADY CHECKED. The packer stages descriptor
// lists, artifacts and declarations before it reads the schema files the
// descriptors name. A reference to one of those paths would ship the
// staged bytes, which no subset check has read, as that operation's
// schema; the author's file at the path, here one with a pattern past the
// host's repetition budget, would not be read at all.
func TestThePackerRefusesASchemaReferenceToAMemberStagedForAnotherRole(t *testing.T) {
	iface := aiiospkg.AuthorInterface{ID: "org.example.search", Version: 1}
	variant := aiiospkg.AuthorVariant{VariantID: "wasm", ExecutionRuntime: "wasm_component"}
	over := []byte(`{"type":"object","properties":{"q":{"type":"string","pattern":"^a{257}$"}}}`)
	for _, row := range []struct{ name, ref string }{
		{"the interface's descriptors", aiiospkg.SchemaFileRel(iface)},
		{"a variant's artifact", aiiospkg.EntrypointRel(variant)},
		{"the settings declaration", aiiospkg.SettingsFile},
		{"the settings declaration, spelled another way", "./" + aiiospkg.SettingsFile},
	} {
		t.Run(row.name, func(t *testing.T) {
			dir := t.TempDir()
			writeMember(t, dir, row.ref, over)
			descriptors := []byte(`[{"id":"search","summary":"finds","effects":"read.internal","input":"` + row.ref + `"}]`)
			root := stagedBeforeSchemas(t, iface, variant, descriptors)
			install := root.files
			before := map[string][]byte{}
			for k, b := range install {
				before[k] = b
			}
			err := addSchemaFiles(root, descriptors, dir)
			if err == nil || !strings.Contains(err.Error(), "already stages") {
				t.Fatalf("schema reference %q to a member staged for another role: want a refusal saying it is already staged, got %v", row.ref, err)
			}
			if len(install) != len(before) {
				t.Fatalf("the refusal staged a member: %d members, had %d", len(install), len(before))
			}
			for k, b := range before {
				if !bytes.Equal(install[k], b) {
					t.Fatalf("the refusal changed staged member %s", k)
				}
			}
		})
	}
}

// A SCHEMA FILE OF ITS OWN PAST A PATTERN BUDGET IS REFUSED AT PACKAGE
// TIME, through the packer's own path, naming the budget.
func TestThePackerRefusesASchemaPastAPatternBudget(t *testing.T) {
	iface := aiiospkg.AuthorInterface{ID: "org.example.search", Version: 1}
	variant := aiiospkg.AuthorVariant{VariantID: "wasm", ExecutionRuntime: "wasm_component"}
	dir := t.TempDir()
	writeMember(t, dir, "schemas/search_in.json", []byte(`{"type":"object","properties":{"q":{"type":"string","pattern":"^a{257}$"}}}`))
	descriptors := []byte(`[{"id":"search","summary":"finds","effects":"read.internal","input":"schemas/search_in.json"}]`)
	root := stagedBeforeSchemas(t, iface, variant, descriptors)
	install := root.files
	err := addSchemaFiles(root, descriptors, dir)
	if err == nil || !strings.Contains(err.Error(), "pattern repetition expansion exceeds limit of 256") || !strings.Contains(err.Error(), "#/properties/q") {
		t.Fatalf("want a refusal naming the repetition budget at #/properties/q, got %v", err)
	}
	if _, staged := install["schemas/search_in.json"]; staged {
		t.Fatal("a refused schema was staged")
	}
}
