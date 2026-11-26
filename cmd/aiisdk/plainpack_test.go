package main

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

// A PLAIN PLUGIN PACKS BYTE FOR BYTE AS BEFORE. The pair is new, and a
// plugin that is not one — here a native plugin with settings, a
// conditional model and accelerator profiles on three platforms — packs
// to exactly the bundle the kit wrote before pairs existed. The digest
// below is that kit's output for this tree (1d398bb, measured with this
// test's own body); a change to it is a change to every plain plugin's
// bytes, and it is never made to keep this test green.
const plainPackSHA256 = "05d6e3eb36ce3ad5bb0d78a9e3aee6c9da5bed98b3ba2b119c1591c4425cb8ec"

const plainPackJSON = `{
  "id": "org.example.plainpack",
  "version": "0.1.0",
  "aiios_min_version": "0.1.15",
  "plugin_family": "tool_bridge",
  "title": "plainpack",
  "description": "A plain native plugin, packed as it always was.",
  "publisher": "Example",
  "license": "MIT",
  "homepage": "https://example.com/plainpack",
  "interface": {"id": "native.skel", "version": 1},
  "capability_envelope": ["ring4.kv"],
  "settings": [{"key": "language", "type": "enum", "title": "Language", "default": "en", "values": ["en", "fr"]}],
  "models": [
    {"name": "base", "url": "https://example.com/base", "sha256": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "size": 1024},
    {"name": "fr-pack", "url": "https://example.com/fr-pack", "sha256": "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", "size": 2048, "when": {"setting": "language", "values": ["fr"]}}
  ],
  "variants": [
    {"variant_id": "linux-x86_64-native", "platform": "linux", "arch": "x86_64", "topology": "full_identity_host",
     "execution_runtime": "native_t3_component", "admission_profile": "platform_reserved", "variant_capabilities": ["ring4.kv"],
     "artifact": "dist/plain-linux",
     "accelerator": {"os": "linux", "arch": "x86_64", "backend": "cuda", "precision": "fp16", "models": ["base"], "memory_bytes": 1048576, "device_memory_bytes": 524288, "session_limit": 2, "fallback": "reported"}},
    {"variant_id": "macos-arm64-native", "platform": "macos", "arch": "arm64", "topology": "full_identity_host",
     "execution_runtime": "native_t3_component", "admission_profile": "platform_reserved", "variant_capabilities": ["ring4.kv"],
     "artifact": "dist/plain-macos",
     "accelerator": {"os": "macos", "arch": "arm64", "backend": "metal", "precision": "fp16", "models": ["base"], "memory_bytes": 2097152, "session_limit": 1, "fallback": "none"}},
    {"variant_id": "windows-x86_64-native", "platform": "windows", "arch": "x86_64", "topology": "full_identity_host",
     "execution_runtime": "native_t3_component", "admission_profile": "platform_reserved", "variant_capabilities": [],
     "artifact": "dist/plain-windows.exe"}
  ]
}`

func TestAPlainPluginPacksByteForByteAsBefore(t *testing.T) {
	kit, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	main, err := os.ReadFile(filepath.Join(kit, "examples", "native-skel", "main.go"))
	if err != nil {
		t.Fatal(err)
	}
	sum, err := os.ReadFile(filepath.Join(kit, "go.sum"))
	if err != nil {
		t.Fatal(err)
	}
	for rel, b := range map[string][]byte{
		"main.go": main, "go.sum": sum, "plugin.json": []byte(plainPackJSON),
		"go.mod":                 []byte(goModTemplate("example.com/plainpack", kit, "")),
		"dist/plain-linux":       []byte("a linux carrier"),
		"dist/plain-macos":       []byte("a macos carrier"),
		"dist/plain-windows.exe": []byte("a windows carrier"),
	} {
		path := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	inDir(t, dir, func() {
		if code := cmdPackage(nil); code != 0 {
			t.Fatalf("package exit %d", code)
		}
	})
	bundle, err := os.ReadFile(filepath.Join(dir, "dist", "org.example.plainpack-0.1.0.aiiospkg"))
	if err != nil {
		t.Fatal(err)
	}
	got := sha256.Sum256(bundle)
	if hex.EncodeToString(got[:]) != plainPackSHA256 {
		t.Fatalf("a plain plugin packs to sha256 %x, %d bytes; the kit before pairs wrote %s", got, len(bundle), plainPackSHA256)
	}
}
