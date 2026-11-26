package main

import (
	"bytes"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-plugin-sdk/pkg/aiiospkg"
)

const rolesPackJSON = `{
  "id": "org.example.roles",
  "version": "0.1.0",
  "plugin_family": "tool_bridge",
  "title": "roles",
  "description": "One member, one role.",
  "interface": {"id": "roles.echo", "version": 1},
  "capability_envelope": [],
  "validation_file": "checks.json",
  "variants": [
    {"variant_id": "linux-x86_64-wasm", "platform": "linux", "arch": "x86_64", "topology": "full_identity_host",
     "execution_runtime": "wasm_component", "admission_profile": "wasm_sandbox", "variant_capabilities": []}
  ]
}`

// The checks this package declares, in a file named apart from the
// member the host reads them from (install-root/validation.json).
const rolesChecks = `{"checks":[{"name":"echoes","sets":["*"],"lane":"operation","call":{"operation":"echo","arguments":{"text":"hi"}},"expect":{"result_contains":"hi"},"within_ms":2000}]}`

const rolesSchema = `{"type":"object","properties":{"text":{"type":"string","maxLength":64}},"required":["text"]}`

// rolesDir writes a plugin directory holding files beside plugin.json and
// checks.json, and returns it with its config.
func rolesDir(t *testing.T, files map[string]string) (string, *aiiospkg.AuthorConfig) {
	t.Helper()
	dir := t.TempDir()
	writeMember(t, dir, aiiospkg.AuthorFileName, []byte(rolesPackJSON))
	writeMember(t, dir, "checks.json", []byte(rolesChecks))
	for rel, b := range files {
		writeMember(t, dir, rel, []byte(b))
	}
	cfg, err := loadConfigHere(dir)
	if err != nil {
		t.Fatal(err)
	}
	return dir, cfg
}

// packIn runs the pack after the descriptor surface (packFromDescriptors,
// everything cmdPackage does past 'go run .') in dir, with one operation
// per input naming that input as its schema, and returns the exit code.
func packIn(t *testing.T, dir string, cfg *aiiospkg.AuthorConfig, inputs []string) int {
	t.Helper()
	artifacts := map[string][]byte{}
	for _, v := range cfg.Variants {
		artifacts[v.VariantID] = []byte("\x00asm\x01\x00\x00\x00")
	}
	ops := make([]string, len(inputs))
	for i, input := range inputs {
		id := "echo"
		if i > 0 {
			id = "echo" + strconv.Itoa(i)
		}
		ops[i] = `{"id":"` + id + `","summary":"echoes its text","effects":"read.internal","input":"` + input + `"}`
	}
	descriptors := []byte(`[` + strings.Join(ops, ",") + `]`)
	code := -1
	inDir(t, dir, func() { code = packFromDescriptors(dir, cfg, artifacts, descriptors, "") })
	return code
}

// packRoles is rolesDir then packIn.
func packRoles(t *testing.T, inputs []string, files map[string]string) (string, *aiiospkg.AuthorConfig, int) {
	t.Helper()
	dir, cfg := rolesDir(t, files)
	return dir, cfg, packIn(t, dir, cfg, inputs)
}

func noArchive(t *testing.T, dir string, cfg *aiiospkg.AuthorConfig) {
	t.Helper()
	for _, p := range []string{bundlePath(dir, cfg), stageDir(dir, cfg)} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("a refused pack left %s behind (stat: %v)", p, err)
		}
	}
}

// ONE INSTALL-ROOT PATH CARRIES ONE ROLE, WHICHEVER STAGE CAME FIRST. An
// operation's schema at validation.json, with the checks declared in a
// file of another name, would ship the checks at that path in place of
// the schema the packer checked; a schema at LICENSE would be replaced by
// the license notice. Names that differ only in case are one file on a
// macOS or Windows volume, where the staged tree is written and 'aiisdk
// sign' reads it back, so Validation.json and validation.json, and
// schemas/A.json and schemas/a.json, are one path too. Each is refused
// before any archive or staged tree is written. A schema and checks at
// paths of their own pack, and the archive and the staged tree both hold
// each as written.
func TestThePackCommandRefusesOneMemberInTwoRoles(t *testing.T) {
	t.Run("a schema at validation.json, the checks declared elsewhere", func(t *testing.T) {
		dir, cfg, code := packRoles(t, []string{aiiospkg.ValidationFile}, map[string]string{aiiospkg.ValidationFile: rolesSchema})
		if code == 0 {
			t.Fatalf("pack exit 0: the schema at %s and the checks declared in checks.json were both packed at one path", aiiospkg.ValidationFile)
		}
		noArchive(t, dir, cfg)
	})
	t.Run("a schema at LICENSE, a license notice beside plugin.json", func(t *testing.T) {
		dir, cfg, code := packRoles(t, []string{"LICENSE"}, map[string]string{"LICENSE": rolesSchema})
		if code == 0 {
			t.Fatal("pack exit 0: the schema at LICENSE and the license notice were both packed at one path")
		}
		noArchive(t, dir, cfg)
	})
	t.Run("a schema at Validation.json, the checks declared elsewhere", func(t *testing.T) {
		dir, cfg, code := packRoles(t, []string{"Validation.json"}, map[string]string{"Validation.json": rolesSchema})
		if code == 0 {
			t.Fatal("pack exit 0: a schema at Validation.json and the checks at validation.json are one file where names are compared without case")
		}
		noArchive(t, dir, cfg)
	})
	t.Run("schemas/A.json beside schemas/a.json", func(t *testing.T) {
		dir, cfg, code := packRoles(t, []string{"schemas/A.json", "schemas/a.json"}, map[string]string{"schemas/A.json": rolesSchema, "schemas/a.json": `{"type":"object"}`})
		if code == 0 {
			t.Fatal("pack exit 0: schemas/A.json and schemas/a.json are one file where names are compared without case")
		}
		noArchive(t, dir, cfg)
	})
	t.Run("a schema and the checks at paths of their own", func(t *testing.T) {
		dir, cfg, code := packRoles(t, []string{"schemas/echo_in.json"}, map[string]string{"schemas/echo_in.json": rolesSchema})
		if code != 0 {
			t.Fatalf("pack exit %d", code)
		}
		if _, err := os.Stat(bundlePath(dir, cfg)); err != nil {
			t.Fatalf("no archive: %v", err)
		}
		// Read back as the package format is read: the archive by the
		// kit's own reader, the staged tree as 'aiisdk sign' reads it.
		raw, err := os.ReadFile(bundlePath(dir, cfg))
		if err != nil {
			t.Fatal(err)
		}
		archive, err := aiiospkg.ReadBundle(raw)
		if err != nil {
			t.Fatalf("the archive does not read: %v", err)
		}
		staged, err := aiiospkg.ReadTree(stageDir(dir, cfg))
		if err != nil {
			t.Fatalf("the staged tree does not read: %v", err)
		}
		for rel, want := range map[string]string{"schemas/echo_in.json": rolesSchema, aiiospkg.ValidationFile: rolesChecks} {
			for _, from := range []struct {
				name string
				tree *aiiospkg.Tree
			}{{"archive", archive}, {"staged tree", staged}} {
				got, ok := from.tree.Files["install-root/"+rel]
				if !ok || !bytes.Equal(got, []byte(want)) {
					t.Fatalf("the %s's install-root/%s: want the bytes as written, got %q (present %v)", from.name, rel, strings.TrimSpace(string(got)), ok)
				}
			}
		}
	})
}
