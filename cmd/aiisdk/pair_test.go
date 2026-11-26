package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-plugin-sdk/pkg/aiiospkg"
)

// A PAIR FROM ONE TREE: the engine packed first and alone; the plugin
// packed naming the signed engine file, which is held to this tree before
// it is named. The tree is the voice skeleton's, in a module of its own
// outside the checkout.

// voiceSkelPair is the voice skeleton's tree as a module of its own.
func voiceSkelPair(t *testing.T) (string, *aiiospkg.AuthorConfig) {
	t.Helper()
	dir := exampleModule(t, "voice-skel", "main.go", "plugin.json", "validation.json", "checks/tone-16k.wav")
	cfg, err := aiiospkg.LoadAuthorConfig(filepath.Join(dir, aiiospkg.AuthorFileName))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Engine == nil {
		t.Fatal("the voice skeleton is a pair tree")
	}
	return dir, cfg
}

// signLikeThePlatform stands in for the platform's signing of a staged
// package: the same tree with a platform.sig member, repacked. The kit
// checks that the signature is there; whether it verifies is the host's
// to say (the host's sdkcompat stage signs for real).
func signLikeThePlatform(t *testing.T, stage string) string {
	t.Helper()
	tree, err := aiiospkg.ReadTree(stage)
	if err != nil {
		t.Fatal(err)
	}
	tree.Add("signatures/platform.sig", []byte(`{"stand-in":"signed elsewhere"}`))
	bundle, err := aiiospkg.WriteBundle(tree)
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), tree.Root+".signed.aiiospkg")
	if err := os.WriteFile(out, bundle, 0o644); err != nil {
		t.Fatal(err)
	}
	return out
}

func readBundleManifest(t *testing.T, path string) (map[string]any, map[string][]byte) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	files := decodeBundle(t, b)
	var manifest map[string]any
	for name, content := range files {
		if strings.HasSuffix(name, "/manifest.json") && strings.Count(name, "/") == 1 {
			if err := json.Unmarshal(content, &manifest); err != nil {
				t.Fatal(err)
			}
		}
	}
	if manifest == nil {
		t.Fatalf("%s carries no manifest", path)
	}
	return manifest, files
}

// PACKAGE WRITES THE ENGINE FIRST AND STOPS: an engine package of its own
// id, with every carrier, the checks and their recording, the interfaces,
// the engine block and the floor — no capability envelope, no capability
// on any set — and no plugin yet, which cannot name an engine not yet
// signed.
func TestPackageWritesTheEngineFirstAndStops(t *testing.T) {
	dir, cfg := voiceSkelPair(t)
	inDir(t, dir, func() {
		if code := cmdPackage(nil); code != 0 {
			t.Fatalf("package exit %d", code)
		}
	})
	if _, err := os.Stat(bundlePath(dir, cfg)); !os.IsNotExist(err) {
		t.Fatalf("the plugin was packed before its engine was signed: %v", err)
	}
	m, files := readBundleManifest(t, bundlePath(dir, cfg.EngineConfig()))
	if m["kind"] != "engine" || m["id"] != cfg.Engine.ID || m["aiios_min_version"] != aiiospkg.EngineMinHost {
		t.Fatalf("the engine's manifest: %v %v %v", m["kind"], m["id"], m["aiios_min_version"])
	}
	if _, has := m["capability_envelope"]; has {
		t.Fatal("an engine declares no capability envelope")
	}
	block, _ := json.Marshal(m["engine"])
	if string(block) != `{"idle_unload_seconds":0,"max_sessions":1,"tenants":"one"}` {
		t.Fatalf("the engine block: %s", block)
	}
	for _, v := range m["variants"].([]any) {
		v := v.(map[string]any)
		if v["execution_runtime"] != "native_t3_component" || len(v["variant_capabilities"].([]any)) != 0 {
			t.Fatalf("an engine set: %v", v)
		}
	}
	root := cfg.Engine.ID + "-" + cfg.Engine.Version + "/install-root/"
	for _, rel := range []string{"interfaces/speech.session.v1.schema.json", "validation.json", "checks/tone-16k.wav", "variants/linux-x86_64-native/plugin", "variants/windows-x86_64-native/plugin.exe"} {
		if _, ok := files[root+rel]; !ok {
			t.Fatalf("the engine carries no %s: %v", rel, memberNames(files))
		}
	}
}

// PACKAGE NAMES THE SIGNED ENGINE'S DIGEST AND SIZE: given the signed
// file, the plugin is packed with one engine-backed variant per set, each
// naming that file's digest, size and the url plugin.json gives, and the
// plugin carries its interfaces and nothing material: no carrier, no
// checks.
func TestPackageNamesTheSignedEnginesDigestAndSize(t *testing.T) {
	dir, cfg := voiceSkelPair(t)
	inDir(t, dir, func() {
		if code := cmdPackage(nil); code != 0 {
			t.Fatalf("package exit %d", code)
		}
	})
	signed := signLikeThePlatform(t, stageDir(dir, cfg.EngineConfig()))
	raw, err := os.ReadFile(signed)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	inDir(t, dir, func() {
		if code := cmdPackage([]string{"-engine-file", signed}); code != 0 {
			t.Fatalf("package -engine-file exit %d", code)
		}
	})
	m, files := readBundleManifest(t, bundlePath(dir, cfg))
	if m["kind"] != "plugin" || m["id"] != cfg.ID || m["aiios_min_version"] != aiiospkg.EngineMinHost {
		t.Fatalf("the plugin's manifest: %v %v %v", m["kind"], m["id"], m["aiios_min_version"])
	}
	want := map[string]any{"id": cfg.Engine.ID, "version": cfg.Engine.Version, "url": cfg.Engine.URL,
		"sha256": "sha256:" + hex.EncodeToString(sum[:]), "size": float64(len(raw))}
	variants := m["variants"].([]any)
	if len(variants) != len(cfg.Variants) {
		t.Fatalf("%d variants, want %d", len(variants), len(cfg.Variants))
	}
	for _, v := range variants {
		v := v.(map[string]any)
		ref, _ := v["engine"].(map[string]any)
		if v["execution_runtime"] != "engine" || v["admission_profile"] != "platform_reserved" || v["entrypoint"] != nil || v["artifact_hash"] != nil {
			t.Fatalf("an engine-backed variant: %v", v)
		}
		for k, w := range want {
			if ref[k] != w {
				t.Fatalf("the reference's %s is %v, want %v", k, ref[k], w)
			}
		}
	}
	root := cfg.Root() + "/install-root/"
	for name := range files {
		if strings.HasPrefix(name, root) && !strings.HasPrefix(name, root+"interfaces/") {
			t.Fatalf("the plugin carries %s; an engine-backed plugin carries its interfaces and its own declarations alone", name)
		}
	}
}

// PACKAGE REFUSES AN UNSIGNED ENGINE FILE: an engine is T3 only, so a
// plugin naming the unsigned file would name an engine no host runs.
func TestPackageRefusesAnUnsignedEngineFile(t *testing.T) {
	dir, cfg := voiceSkelPair(t)
	inDir(t, dir, func() {
		if code := cmdPackage(nil); code != 0 {
			t.Fatalf("package exit %d", code)
		}
		if code := cmdPackage([]string{"-engine-file", bundlePath(dir, cfg.EngineConfig())}); code == 0 {
			t.Fatal("an unsigned engine file was named")
		}
	})
	if _, err := os.Stat(bundlePath(dir, cfg)); !os.IsNotExist(err) {
		t.Fatalf("a plugin was packed naming an unsigned engine: %v", err)
	}
}

// PACKAGE REFUSES AN ENGINE NOT BUILT FROM THIS TREE: a signed engine of
// another tree — another carrier, another declaration — or a file of
// another kind or id is refused before it is named, so a plugin never
// names an engine other than the one its own tree builds.
func TestPackageRefusesAnEngineNotBuiltFromThisTree(t *testing.T) {
	dir, cfg := voiceSkelPair(t)
	inDir(t, dir, func() {
		if code := cmdPackage(nil); code != 0 {
			t.Fatalf("package exit %d", code)
		}
	})
	signed := signLikeThePlatform(t, stageDir(dir, cfg.EngineConfig()))
	// The tree moves on after the engine was signed: a new carrier.
	writeAt(t, dir, cfg.Variants[0].Artifact, []byte("a carrier built since"))
	inDir(t, dir, func() {
		if code := cmdPackage([]string{"-engine-file", signed}); code == 0 {
			t.Fatal("an engine built before the tree changed was named")
		}
	})
	if _, err := os.Stat(bundlePath(dir, cfg)); !os.IsNotExist(err) {
		t.Fatal("a plugin was packed naming an engine this tree does not build")
	}
	// A declaration moves on (the block), the carriers as they were.
	dir, cfg = voiceSkelPair(t)
	inDir(t, dir, func() {
		if code := cmdPackage(nil); code != 0 {
			t.Fatalf("package exit %d", code)
		}
	})
	signed = signLikeThePlatform(t, stageDir(dir, cfg.EngineConfig()))
	raw, err := os.ReadFile(filepath.Join(dir, aiiospkg.AuthorFileName))
	if err != nil {
		t.Fatal(err)
	}
	writeAt(t, dir, aiiospkg.AuthorFileName, []byte(strings.Replace(string(raw), `"max_sessions": 1`, `"max_sessions": 2`, 1)))
	inDir(t, dir, func() {
		if code := cmdPackage([]string{"-engine-file", signed}); code == 0 {
			t.Fatal("an engine whose manifest this tree no longer builds was named")
		}
	})
	// A file that is not this tree's engine at all.
	other := signLikeThePlatform(t, t.TempDir())
	inDir(t, dir, func() {
		if code := cmdPackage([]string{"-engine-file", other}); code == 0 {
			t.Fatal("a file that is no engine was named")
		}
	})
}

// AIISDK TEST RUNS THE ENGINE'S CHECKS ON ITS CARRIER: for a pair, the
// engine is packed and its carrier for this machine is started as a host
// starts it — SEV_PLUGIN_ID naming the engine — and the skeleton's session
// checks, which are the engine's, pass on it; it exits cleanly.
func TestAiisdkTestRunsTheEnginesChecksOnItsCarrier(t *testing.T) {
	dir, cfg := voiceSkelPair(t)
	variant := nativeVariant(cfg)
	if variant == nil {
		t.Skip("the voice skeleton declares no native set for this machine")
	}
	env := nativeEnv(cfg.EngineConfig(), "", "")
	if !slices.Contains(env, "SEV_PLUGIN_ID="+cfg.Engine.ID) {
		t.Fatalf("the carrier is not told the engine's id: %v", env)
	}
	gobin := os.Getenv("GO")
	if gobin == "" {
		gobin = "go"
	}
	carrier := filepath.Join(dir, filepath.FromSlash(variant.Artifact))
	if err := os.Remove(carrier); err != nil {
		t.Fatal(err)
	}
	build := exec.Command(gobin, "build", "-o", carrier, ".")
	build.Dir = dir
	build.Env = append(os.Environ(), "CGO_ENABLED=0", "GOFLAGS=-buildvcs=false", "GOPROXY=off")
	if b, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build the voice skeleton: %v\n%s", err, b)
	}
	h, err := newHarness(nil, cfg.Settings, nil)
	if err != nil {
		t.Fatal(err)
	}
	h.pluginID = cfg.ID
	rep := &report{id: cfg.ID, version: cfg.Version}
	var code int
	inDir(t, dir, func() { code = testNative(dir, cfg, rep, h, 20*time.Second, "", "") })
	byName := map[string]checkEntry{}
	for _, e := range rep.entries {
		byName[e.Name] = e
	}
	if e := byName["package"]; e.Status != "pass" || !strings.Contains(e.Detail, cfg.Engine.ID) {
		t.Fatalf("aiisdk test packs the engine: %+v", e)
	}
	for _, name := range []string{"check hears its tail", "check speaks the ready sentence", "exit"} {
		if e := byName[name]; e.Status != "pass" {
			t.Errorf("%s: %+v", name, e)
		}
	}
	if code != exitPass {
		t.Fatalf("a run whose checks all pass exits %d: %+v", code, rep.entries)
	}
}

// packTold runs aiisdk package in dir and answers its exit status and what
// it told the author.
func packTold(t *testing.T, dir string, args []string) (code int, told string) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	read := make(chan string)
	go func() { b, _ := io.ReadAll(r); read <- string(b) }()
	saved := os.Stderr
	os.Stderr = w
	inDir(t, dir, func() { code = cmdPackage(args) })
	os.Stderr = saved
	w.Close()
	return code, <-read
}

// AN ENGINE'S CHECKS READ ONLY THE ENGINE. The
// checks were read over the whole tree before it was divided, so a $ref into
// the plugin's settings.json resolved, and the engine that runs the checks
// was packed with the reference and without the member: a check that fails
// at every start without running. It is refused when the engine is packed,
// naming the check and the member, and nothing of the plugin's settings is
// copied into the engine. Checks that need nothing of the plugin's pack and
// read whole over the engine's own members.
func TestAnEngineCheckReferringToThePluginsSettingsIsRefusedAtPack(t *testing.T) {
	dir, cfg := voiceSkelPair(t)
	if code, told := packTold(t, dir, nil); code != 0 {
		t.Fatalf("the voice skeleton's own checks: exit %d: %s", code, told)
	}
	_, files := readBundleManifest(t, bundlePath(dir, cfg.EngineConfig()))
	root := cfg.Engine.ID + "-" + cfg.Engine.Version + "/install-root/"
	members := map[string][]byte{}
	for name, b := range files {
		if rel, ok := strings.CutPrefix(name, root); ok {
			members[rel] = b
		}
	}
	v, err := aiiospkg.ParseValidation(members[aiiospkg.ValidationFile], func(rel string) ([]byte, bool, error) {
		b, ok := members[rel]
		return b, ok, nil
	})
	if err != nil || len(v.Checks) != 2 {
		t.Fatalf("the engine's checks over its own members: %v (%d checks)", err, len(v.Checks))
	}
	for _, c := range v.Checks {
		if c.Unresolved != "" {
			t.Fatalf("check %q does not resolve in the engine: %s", c.Name, c.Unresolved)
		}
	}

	// The same tree, with a setting of the plugin's and a check whose bound
	// is that setting's default.
	dir, cfg = voiceSkelPair(t)
	var author map[string]any
	b, err := os.ReadFile(filepath.Join(dir, aiiospkg.AuthorFileName))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &author); err != nil {
		t.Fatal(err)
	}
	author["settings"] = []any{map[string]any{"key": "tail_ms", "type": "integer", "title": "Tail bound",
		"description": "how long the tail may take", "default": 10000, "minimum": 1000, "maximum": 60000}}
	b, err = json.MarshalIndent(author, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	writeAt(t, dir, aiiospkg.AuthorFileName, b)
	checks, err := os.ReadFile(filepath.Join(dir, "validation.json"))
	if err != nil {
		t.Fatal(err)
	}
	crossing := strings.Replace(string(checks), `"within_ms": 10000}`, `"within_ms": {"$ref": "settings.json#/0/default"}}`, 1)
	if crossing == string(checks) {
		t.Fatal("the skeleton's first check has no bound to replace")
	}
	writeAt(t, dir, "validation.json", []byte(crossing))
	code, told := packTold(t, dir, nil)
	if code == 0 {
		t.Fatal("an engine was packed with a check that reads the plugin's settings.json")
	}
	for _, want := range []string{`check "hears its tail"`, "settings.json", "the plugin's", "write the value into the check"} {
		if !strings.Contains(told, want) {
			t.Fatalf("the refusal does not say %q: %s", want, told)
		}
	}
	if _, err := os.Stat(bundlePath(dir, cfg.EngineConfig())); !os.IsNotExist(err) {
		t.Fatalf("the engine was written: %v", err)
	}
}

// AN ENGINE-BACKED PLUGIN BUILDS ITS CATALOG ROWS. plugin.json authors the native set the engine carries, and the plugin
// it builds runs the engine on every variant: compared literally, every
// correctly built plugin read as stale and no rebuild could publish it. It
// is compared by the runtime the tree emits, at T3, one row per platform
// and architecture; a plugin.json that moved on since the package — another
// architecture, another version — is still refused as stale. Nothing is
// published and no real key signs anything.
func TestAnEngineBackedPluginBuildsItsCatalogEntry(t *testing.T) {
	dir, cfg := voiceSkelPair(t)
	inDir(t, dir, func() {
		if code := cmdPackage(nil); code != 0 {
			t.Fatalf("package exit %d", code)
		}
	})
	signed := signLikeThePlatform(t, stageDir(dir, cfg.EngineConfig()))
	inDir(t, dir, func() {
		if code := cmdPackage([]string{"-engine-file", signed}); code != 0 {
			t.Fatalf("package -engine-file exit %d", code)
		}
	})
	const url = "https://example.com/plugins/com.example.voice-skel-0.1.0.aiiospkg"
	entry, err := buildCatalogEntry(cfg, bundlePath(dir, cfg), dir, url, "T3", "")
	if err != nil {
		t.Fatalf("the engine-backed plugin's catalog entry: %v", err)
	}
	var rows []string
	for _, p := range entry.Packages {
		rows = append(rows, p.Platform+"/"+p.Arch)
		if p.URL != url {
			t.Fatalf("a row names %s", p.URL)
		}
	}
	slices.Sort(rows)
	if got := strings.Join(rows, " "); entry.ID != cfg.ID || entry.Tier != "T3" || got != "linux/x86_64 macos/arm64 windows/x86_64" {
		t.Fatalf("the entry: %s %s rows %s", entry.ID, entry.Tier, got)
	}
	if _, err := buildCatalogEntry(cfg, bundlePath(dir, cfg), dir, url, "T2", ""); err == nil {
		t.Fatal("an engine-backed plugin, which runs native code, was published below T3")
	}
	moved := *cfg
	moved.Variants = slices.Clone(cfg.Variants)
	moved.Variants[0].Arch = "arm64"
	if _, err := buildCatalogEntry(&moved, bundlePath(dir, cfg), dir, url, "T3", ""); err == nil || !strings.Contains(err.Error(), "differs from plugin.json") {
		t.Fatalf("a plugin.json with another architecture since the package: %v", err)
	}
	moved = *cfg
	moved.Version = "0.1.1"
	if _, err := buildCatalogEntry(&moved, bundlePath(dir, cfg), dir, url, "T3", ""); err == nil || !strings.Contains(err.Error(), "differs from plugin.json") {
		t.Fatalf("a plugin.json with another version since the package: %v", err)
	}
}
