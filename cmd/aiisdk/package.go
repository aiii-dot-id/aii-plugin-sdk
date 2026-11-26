package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/aiii-dot-id/aii-plugin-sdk/pkg/aiiospkg"
)

func cmdPackage(args []string) int {
	fs := flag.NewFlagSet("aiisdk package", flag.ExitOnError)
	fs.Usage = func() {
		fmt.Fprint(os.Stderr, `Usage: aiisdk package

Assembles dist/<id>-<version>.aiiospkg from the current directory's
plugin (unsigned — trust tier T0):

  1. reads the plugin's own descriptor surface (the bytes your Describe
     calls declare — they become install-root/interfaces/<interface>.
     v<N>.schema.json): from the built module's aiii-plugin-describe
     export through a worker oracle (AII_OS_BIN, or aii-plugin-worker
     on PATH), else by running 'go run .' under a scrubbed environment;
     the host proves the packaged file against the artifact either way;
  2. stages the canonical tree under dist/pkg/<id>-<version>/ —
     install-root/ with the schema file and every declared variant's
     plugin.wasm, plus the derived manifest.json whose package_hash,
     schema_hash, and artifact_hash are computed from the staged
     bytes;
  3. writes the canonical archive (strict USTAR + pinned gzip
     envelope) and prints the exact-release quartet.

'aiisdk sign' turns the staged tree into the T1 bundle.

A PAIR. When plugin.json carries an "engine" block, the tree is an
engine and the plugin that names it, packed in that order (WRITING_A_
PLUGIN section 21):

  aiisdk package                         packs the engine, unsigned, and
                                         stops; have it signed at the
                                         platform tier (T3)
  aiisdk package -engine-file <signed>   packs the plugin, naming the
                                         signed engine's digest and size

-engine-file is refused unless the file carries the platform's
signature, is the engine plugin.json names (kind, id, version), and is
what this tree builds now (its package_hash and manifest_hash).

Optional LICENSE, NOTICE and THIRD_PARTY_LICENSES files in the plugin root
are included unchanged in install-root and covered by the package hash.
They must be regular files; symbolic links and other file types are refused.

Flags:

`)
		fs.PrintDefaults()
	}
	engineFile := fs.String("engine-file", "", "the signed engine file a pair's plugin names (a pair's second step)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	dir, err := os.Getwd()
	if err != nil {
		return fail("%v", err)
	}
	cfg, err := loadConfigHere(dir)
	if err != nil {
		return fail("%v", err)
	}
	if *engineFile != "" && cfg.Engine == nil {
		return fail("-engine-file names an engine, and plugin.json declares none: a plugin names an engine only from an \"engine\" block")
	}

	artifacts, err := variantArtifacts(dir, cfg)
	if err != nil {
		return fail("%v", err)
	}

	descriptors, err := describeSurface(dir, cfg)
	if err != nil {
		return fail("%v", err)
	}
	return packFromDescriptors(dir, cfg, artifacts, descriptors, *engineFile)
}

func packFromDescriptors(dir string, cfg *aiiospkg.AuthorConfig, artifacts map[string][]byte, descriptors []byte, engineFile string) int {
	methods, err := aiiospkg.DescriptorIDs(descriptors)
	if err != nil {
		return fail("descriptor emission from 'go run .': %v", err)
	}

	ifaces := cfg.InterfaceList()
	byIface, perr := aiiospkg.PartitionMethods(ifaces, methods)
	if perr != nil {
		return fail("interfaces: %v", perr)
	}

	root := newInstallRoot()
	for _, iface := range ifaces {
		subset := descriptors
		if len(ifaces) > 1 {
			subset, err = aiiospkg.DescriptorsSubset(descriptors, byIface[iface.ID])
			if err != nil {
				return fail("interface %s: %v", iface.ID, err)
			}
		}
		if err := root.stage(aiiospkg.SchemaFileRel(iface), roleInterface, subset); err != nil {
			return fail("interface %s: %v", iface.ID, err)
		}
	}
	for _, v := range cfg.Variants {
		if err := root.stage(aiiospkg.EntrypointRel(v), roleArtifact, artifacts[v.VariantID]); err != nil {
			return fail("variant %s: %v", v.VariantID, err)
		}
	}

	if len(cfg.Settings) > 0 {
		settings, err := aiiospkg.SettingsJSON(cfg.Settings)
		if err != nil {
			return fail("settings: %v", err)
		}
		if err := root.stage(aiiospkg.SettingsFile, roleSettings, settings); err != nil {
			return fail("settings: %v", err)
		}
	}

	if err := aiiospkg.CheckSettingOperations(cfg.Settings, methods); err != nil {
		return fail("settings: %v", err)
	}

	if len(cfg.Webhooks) > 0 {
		if err := aiiospkg.CheckWebhookOperations(cfg.Webhooks, methods); err != nil {
			return fail("webhooks: %v", err)
		}
		hooks, err := aiiospkg.WebhooksJSON(cfg.Webhooks, cfg.Settings)
		if err != nil {
			return fail("webhooks: %v", err)
		}
		if err := root.stage(aiiospkg.WebhooksFile, roleWebhooks, hooks); err != nil {
			return fail("webhooks: %v", err)
		}
	}

	if len(cfg.Schedule) > 0 {
		if err := aiiospkg.CheckScheduleOperations(cfg.Schedule, methods); err != nil {
			return fail("schedule: %v", err)
		}
		sched, err := aiiospkg.ScheduleJSON(cfg.Schedule)
		if err != nil {
			return fail("schedule: %v", err)
		}
		if err := root.stage(aiiospkg.ScheduleFile, roleSchedule, sched); err != nil {
			return fail("schedule: %v", err)
		}
	}

	if len(cfg.Subscriptions) > 0 {
		if err := aiiospkg.CheckSubscriptionOperations(cfg.Subscriptions, methods); err != nil {
			return fail("subscriptions: %v", err)
		}
		subs, err := aiiospkg.SubscriptionsJSON(cfg.Subscriptions)
		if err != nil {
			return fail("subscriptions: %v", err)
		}
		if err := root.stage(aiiospkg.SubscriptionsFile, roleSubscriptions, subs); err != nil {
			return fail("subscriptions: %v", err)
		}
	}

	renderAccelerators := aiiospkg.AcceleratorJSON
	if cfg.Engine != nil {
		renderAccelerators = aiiospkg.EngineAcceleratorJSON
	}
	if accel, present, err := renderAccelerators(cfg.Variants); err != nil {
		return fail("accelerator: %v", err)
	} else if present {
		if err := root.stage(aiiospkg.AcceleratorFile, roleAccelerator, accel); err != nil {
			return fail("accelerator: %v", err)
		}
	}
	if len(cfg.Models) > 0 {
		models, err := aiiospkg.ModelsJSON(cfg.Models)
		if err != nil {
			return fail("models: %v", err)
		}
		if err := root.stage(aiiospkg.ModelsFile, roleModels, models); err != nil {
			return fail("models: %v", err)
		}
	}

	if cfg.EmbeddingsFile != "" {
		raw, err := packEmbeddings(dir, cfg, methods, descriptors)
		if err != nil {
			return fail("embeddings: %v", err)
		}
		if err := root.stage(aiiospkg.EmbeddingsFile, roleEmbeddings, raw); err != nil {
			return fail("embeddings: %v", err)
		}
	}

	if len(cfg.Runtimes) > 0 {
		if err := aiiospkg.ValidateRuntimes(cfg.Runtimes, cfg.Variants); err != nil {
			return fail("runtimes: %v", err)
		}

		for _, d := range cfg.Runtimes {
			if req := aiiospkg.DeclaredCeilings(d); len(req) > 0 {
				fmt.Fprintf(os.Stderr, "runtimes: variant %s exceeds the host's default files or depth ceiling; it activates only where the operator sets %s (the Plugins page, runtime ceilings) — state this in your README\n", d.VariantID, aiiospkg.FormatCeilings(req))
			}
		}
		runtimes, err := aiiospkg.RuntimesJSON(cfg.Runtimes)
		if err != nil {
			return fail("runtimes: %v", err)
		}
		if err := root.stage(aiiospkg.RuntimesFile, roleRuntimes, runtimes); err != nil {
			return fail("runtimes: %v", err)
		}
	}

	if err := addSchemaFiles(root, descriptors, dir); err != nil {
		return fail("%v", err)
	}

	if cfg.ValidationFile != "" {
		raw, err := packValidation(dir, cfg, root, descriptors)
		if err != nil {
			return fail("validation: %v", err)
		}
		if err := root.stage(aiiospkg.ValidationFile, roleValidation, raw); err != nil {
			return fail("validation: %v", err)
		}
	}
	if err := addLicenseFiles(root, dir); err != nil {
		return fail("%v", err)
	}
	if err := root.complete(); err != nil {
		return fail("%v", err)
	}
	install := root.files

	if cfg.Engine != nil {
		return packPair(dir, cfg, methods, descriptors, install, engineFile)
	}
	manifest, err := aiiospkg.BuildManifest(cfg, methods, install)
	if err != nil {
		return fail("%v", err)
	}
	out, size, err := stagePackage(dir, cfg, manifest, install)
	if err != nil {
		return fail("%v", err)
	}
	if err := printQuartet(fmt.Sprintf("packaged %s (%d bytes, unsigned T0)", out, size), dir, cfg, manifest, install); err != nil {
		return fail("%v", err)
	}
	fmt.Printf("next: aiisdk devcert (once per machine), then aiisdk sign\n")
	return 0
}

func stagePackage(dir string, cfg *aiiospkg.AuthorConfig, manifest []byte, install map[string][]byte) (string, int, error) {
	tree := aiiospkg.NewTree(cfg.Root())
	tree.Add("manifest.json", manifest)
	for rel, content := range install {
		tree.Add("install-root/"+rel, content)
	}

	bundle, err := aiiospkg.WriteBundle(tree)
	if err != nil {
		return "", 0, err
	}
	stage := stageDir(dir, cfg)
	if err := os.RemoveAll(stage); err != nil {
		return "", 0, err
	}
	for rel, content := range tree.Files {
		path := filepath.Join(stage, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return "", 0, err
		}
		if err := os.WriteFile(path, content, 0o644); err != nil {
			return "", 0, err
		}
	}
	out := bundlePath(dir, cfg)
	if err := os.WriteFile(out, bundle, 0o644); err != nil {
		return "", 0, err
	}
	return out, len(bundle), nil
}

func printQuartet(headline, dir string, cfg *aiiospkg.AuthorConfig, manifest []byte, install map[string][]byte) error {
	manifestHash, err := aiiospkg.ManifestHash(manifest)
	if err != nil {
		return err
	}
	fmt.Println(headline)
	fmt.Printf("  id            %s\n  version       %s\n", cfg.ID, cfg.Version)
	fmt.Printf("  package_hash  %s\n", aiiospkg.PackageHash(install))
	fmt.Printf("  manifest_hash %s\n", manifestHash)
	fmt.Printf("  staged tree   %s\n", stageDir(dir, cfg))
	return nil
}

func packPair(dir string, cfg *aiiospkg.AuthorConfig, methods []string, descriptors []byte, install map[string][]byte, engineFile string) int {
	engineFiles, pluginFiles, err := aiiospkg.SplitPairInstall(install, descriptors)
	if err != nil {
		return fail("%v", err)
	}
	if err := holdEngineValidation(cfg, engineFiles, descriptors); err != nil {
		return fail("engine: %v", err)
	}
	ecfg := cfg.EngineConfig()
	engineManifest, err := aiiospkg.EngineManifest(cfg, methods, engineFiles)
	if err != nil {
		return fail("engine: %v", err)
	}
	if engineFile == "" {
		out, size, err := stagePackage(dir, ecfg, engineManifest, engineFiles)
		if err != nil {
			return fail("%v", err)
		}
		if err := printQuartet(fmt.Sprintf("packaged the engine %s (%d bytes, unsigned)", out, size), dir, ecfg, engineManifest, engineFiles); err != nil {
			return fail("%v", err)
		}
		fmt.Printf("next: have the engine signed at the platform tier (T3), and publish the signed file at %s\n", cfg.Engine.URL)
		fmt.Printf("then: aiisdk package -engine-file <the signed engine> packs %s, naming that file's digest and size\n", cfg.ID)
		return 0
	}
	ef, err := aiiospkg.ReadEngineFile(engineFile)
	if err != nil {
		return fail("-engine-file: %v", err)
	}
	switch {
	case ef.Kind != "engine":
		return fail("-engine-file %s is a %q package, not an engine", engineFile, ef.Kind)
	case ef.ID != cfg.Engine.ID || ef.Version != cfg.Engine.Version:
		return fail("-engine-file %s is %s %s; plugin.json's engine is %s %s", engineFile, ef.ID, ef.Version, cfg.Engine.ID, cfg.Engine.Version)
	case !ef.PlatformSigned():
		return fail("-engine-file %s carries no platform signature (signatures/platform.sig): an engine runs native code, which is T3 only — have the file 'aiisdk package' wrote signed at the platform tier, and name the signed file", engineFile)
	case ef.InstallHash != ef.PackageHash:
		return fail("-engine-file %s: its install-root hashes to %s and its manifest declares %s; the file is damaged", engineFile, ef.InstallHash, ef.PackageHash)
	}
	built, err := aiiospkg.ManifestHash(engineManifest)
	if err != nil {
		return fail("%v", err)
	}
	if want := aiiospkg.PackageHash(engineFiles); ef.PackageHash != want || ef.ManifestHash != built {
		return fail("-engine-file %s was not built from this tree as it is now (its package_hash %s and manifest_hash %s; this tree's engine is %s and %s): pack the engine again and have it signed, or name the file this tree built", engineFile, ef.PackageHash, ef.ManifestHash, want, built)
	}
	ref := ef.Ref(cfg.Engine.URL)
	pluginManifest, err := aiiospkg.EngineBackedManifest(cfg, methods, pluginFiles, ref)
	if err != nil {
		return fail("%v", err)
	}

	engineSide, err := aiiospkg.PairSideOf(engineManifest, engineFiles)
	if err != nil {
		return fail("engine: %v", err)
	}
	pluginSide, err := aiiospkg.PairSideOf(pluginManifest, pluginFiles)
	if err != nil {
		return fail("plugin: %v", err)
	}
	if err := aiiospkg.ValidatePair(engineSide, pluginSide); err != nil {
		return fail("the pair: %v", err)
	}
	out, size, err := stagePackage(dir, cfg, pluginManifest, pluginFiles)
	if err != nil {
		return fail("%v", err)
	}
	if err := printQuartet(fmt.Sprintf("packaged the plugin %s (%d bytes, unsigned)", out, size), dir, cfg, pluginManifest, pluginFiles); err != nil {
		return fail("%v", err)
	}
	fmt.Printf("  engine        %s %s %s (%d bytes) at %s\n", ref.ID, ref.Version, ref.SHA256, ref.Size, ref.URL)
	fmt.Printf("next: have the plugin signed at the platform tier (T3); a host fetches the engine from %s\n", ref.URL)
	return 0
}

func runDescribe(dir string) ([]byte, error) {
	goBin, err := exec.LookPath("go")
	if err != nil {
		return nil, fmt.Errorf("the Go toolchain is required to read the plugin's descriptor surface: %w", err)
	}
	var stdout, stderr bytes.Buffer
	cmd := exec.Command(goBin, "run", ".")
	cmd.Dir = dir

	cmd.Env = append(scrubbedEnv(), "AIISDK_DESCRIBE=1")
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("'go run .' failed (%v) — the plugin package must compile on the host; its stderr:\n%s", err, stderr.String())
	}
	out := stdout.Bytes()
	if len(out) == 0 {
		return nil, fmt.Errorf("'go run .' printed nothing — a wasm main must call sdk.MainDescribe() (the scaffold's one-liner); a native main must end in p.Serve or p.ServeReady, which answer the packager's AIISDK_DESCRIBE=1 with the descriptors")
	}
	return out, nil
}

func describeSurface(dir string, cfg *aiiospkg.AuthorConfig) ([]byte, error) {
	module := wasmPath(dir, cfg)
	if _, err := os.Stat(module); err == nil {
		if argv := describeOracle(); argv != nil {
			out, err := runOracleDescribe(argv, module)
			if err == nil {
				return out, nil
			}
			fmt.Fprintf(os.Stderr, "aiisdk package: the worker oracle could not read the module's account (%v); running the plugin package on this host instead\n", err)
		} else {
			fmt.Fprintln(os.Stderr, "aiisdk package: no worker oracle found (AII_OS_BIN, or aii-plugin-worker on PATH); reading the descriptors by running the plugin package on this host under a scrubbed environment — the host proves them against the artifact at activation")
		}
	}
	return runDescribe(dir)
}

func describeOracle() []string {
	names := []string{"aii-plugin-worker", "aii-plugin-worker.exe"}
	if bin := os.Getenv("AII_OS_BIN"); bin != "" {
		for _, n := range names {
			if p := filepath.Join(bin, n); fileExists(p) {
				return []string{p}
			}
		}
		for _, n := range []string{"aii", "aii.exe"} {
			if p := filepath.Join(bin, n); fileExists(p) {
				return []string{p, "plugin-worker"}
			}
		}
	}
	if p, err := exec.LookPath("aii-plugin-worker"); err == nil {
		return []string{p}
	}
	return nil
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

func runOracleDescribe(argv []string, module string) ([]byte, error) {
	args := append(append([]string{}, argv[1:]...), "-describe", module)
	cmd := exec.Command(argv[0], args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("%s: %v: %s", strings.Join(argv, " "), err, strings.TrimSpace(stderr.String()))
	}
	if stdout.Len() == 0 {
		return nil, fmt.Errorf("the module's account is empty")
	}
	return stdout.Bytes(), nil
}

func scrubbedEnv() []string {
	keep := []string{"PATH", "HOME", "TMPDIR", "TEMP", "TMP", "GOPATH", "GOCACHE", "GOMODCACHE", "GOROOT", "SystemRoot", "USERPROFILE", "LOCALAPPDATA", "APPDATA"}
	var env []string
	for _, k := range keep {
		if v := os.Getenv(k); v != "" {
			env = append(env, k+"="+v)
		}
	}
	return append(env, "GOFLAGS=-buildvcs=false", "GOPROXY=off", "GOTOOLCHAIN=local")
}

var checkSchemaSubset = aiiospkg.CheckSchemaSubset

func addSchemaFiles(root *installRoot, descriptors []byte, srcDir string) error {
	var list []struct {
		Input  string `json:"input"`
		Output string `json:"output"`
	}
	if err := json.Unmarshal(descriptors, &list); err != nil {
		return fmt.Errorf("parsing descriptors for schema references: %w", err)
	}
	for _, op := range list {
		for _, ref := range []string{op.Input, op.Output} {
			if ref == "" {
				continue
			}
			if h, held := root.heldAt(ref); held {

				if h.role == roleSchema && h.name == ref {
					continue
				}
				return fmt.Errorf("descriptor references schema %q, a path the package already stages as %s, the %s; give the schema a file of its own", ref, h.name, h.role)
			}
			file, rerr := resolveContained(srcDir, ref, "schema")
			if rerr != nil {
				return fmt.Errorf("descriptor references %w", rerr)
			}
			data, err := os.ReadFile(file)
			if err != nil {
				return fmt.Errorf("descriptor references schema %q but the file is not found at %s: %w", ref, file, err)
			}

			if err := checkSchemaSubset(data); err != nil {
				return fmt.Errorf("descriptor references schema %q, which is outside the closed subset the host compiles: %w", ref, err)
			}
			if err := root.stage(ref, roleSchema, data); err != nil {
				return err
			}
		}
	}
	return nil
}

func variantArtifacts(dir string, cfg *aiiospkg.AuthorConfig) (map[string][]byte, error) {
	out := make(map[string][]byte, len(cfg.Variants))
	var built []byte
	var builtErr error
	builtRead := false

	for _, v := range cfg.Variants {
		if v.Artifact != "" {
			path, rerr := resolveArtifact(dir, v.Artifact)
			if rerr != nil {
				return nil, fmt.Errorf("variant %s: %w", v.VariantID, rerr)
			}
			b, err := os.ReadFile(path)
			if err != nil {
				return nil, fmt.Errorf("variant %s: artifact %s: %w", v.VariantID, v.Artifact, err)
			}
			if len(b) == 0 {
				return nil, fmt.Errorf("variant %s: artifact %s is empty", v.VariantID, v.Artifact)
			}
			out[v.VariantID] = b
			continue
		}
		if v.RequiresOwnArtifact() {
			return nil, fmt.Errorf("variant %s runs %s and declares no artifact — a native variant needs its own bytes; the built wasm module is not a substitute",
				v.VariantID, v.ExecutionRuntime)
		}
		if !builtRead {
			built, builtErr = os.ReadFile(wasmPath(dir, cfg))
			builtRead = true
		}
		if builtErr != nil {
			return nil, fmt.Errorf("variant %s declares no artifact and there is no built module at %s — run 'aiisdk build' first, or give the variant an \"artifact\" (%v)",
				v.VariantID, wasmPath(dir, cfg), builtErr)
		}
		out[v.VariantID] = built
	}
	return out, nil
}

type packaged struct {
	path, member, hash string
	size               int
}

func packagedArtifact(dir string, cfg *aiiospkg.AuthorConfig, variantID string) (packaged, error) {
	stage := stageDir(dir, cfg)
	tree, err := aiiospkg.ReadTree(stage)
	if err != nil {
		return packaged{}, fmt.Errorf("reading the staged package %s: %w", stage, err)
	}
	var m struct {
		Variants []struct {
			VariantID    string `json:"variant_id"`
			Entrypoint   string `json:"entrypoint"`
			ArtifactHash string `json:"artifact_hash"`
		} `json:"variants"`
	}
	if err := json.Unmarshal(tree.Files["manifest.json"], &m); err != nil {
		return packaged{}, fmt.Errorf("the staged manifest does not read: %w", err)
	}
	for _, v := range m.Variants {
		if v.VariantID != variantID {
			continue
		}
		member := "install-root/" + v.Entrypoint
		b, ok := tree.Files[member]
		if !ok {
			return packaged{}, fmt.Errorf("the staged package carries no %s, the entrypoint its manifest names for variant %s", member, variantID)
		}
		sum := sha256.Sum256(b)
		if got := "sha256:" + hex.EncodeToString(sum[:]); got != v.ArtifactHash {
			return packaged{}, fmt.Errorf("the staged %s is %s; the manifest binds %s for variant %s", member, got, v.ArtifactHash, variantID)
		}
		return packaged{path: filepath.Join(stage, filepath.FromSlash(member)), member: member, hash: v.ArtifactHash, size: len(b)}, nil
	}
	return packaged{}, fmt.Errorf("the staged manifest declares no variant %s", variantID)
}

func resolveArtifact(dir, rel string) (string, error) {
	return resolveContained(dir, rel, "artifact")
}

func resolveContained(root, rel, kind string) (string, error) {

	if strings.ContainsRune(rel, '\\') {
		return "", fmt.Errorf("%s %q must use forward slashes", kind, rel)
	}
	if filepath.IsAbs(rel) || strings.HasPrefix(rel, "/") {
		return "", fmt.Errorf("%s %q is absolute; it must be relative to the plugin directory", kind, rel)
	}
	clean := filepath.Clean(filepath.FromSlash(rel))
	if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%s %q leaves the plugin directory", kind, rel)
	}
	path := filepath.Join(root, clean)
	dir := root

	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", fmt.Errorf("resolving the plugin directory: %w", err)
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", fmt.Errorf("%s %s: %w", kind, rel, err)
	}
	inside, err := filepath.Rel(root, real)
	if err != nil || inside == ".." || strings.HasPrefix(inside, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%s %q resolves to %s, outside the plugin directory — a signing tool packages what it is pointed at, so this is refused rather than followed", kind, rel, real)
	}
	info, err := os.Stat(real)
	if err != nil {
		return "", fmt.Errorf("%s %s: %w", kind, rel, err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%s %q is not a regular file", kind, rel)
	}
	return path, nil
}

func packEmbeddings(dir string, cfg *aiiospkg.AuthorConfig, methods []string, descriptors []byte) ([]byte, error) {
	raw, err := os.ReadFile(filepath.Join(dir, cfg.EmbeddingsFile))
	if err != nil {
		return nil, err
	}
	decl, err := aiiospkg.ParseEmbeddings(raw)
	if err != nil {
		return nil, fmt.Errorf("%s: %v", cfg.EmbeddingsFile, err)
	}
	if err := aiiospkg.ValidateEmbeddingsPackage(cfg, decl, methods); err != nil {
		return nil, err
	}
	if err := aiiospkg.ValidateEmbeddingsDescriptors(descriptors); err != nil {
		return nil, err
	}
	return raw, nil
}

func packValidation(dir string, cfg *aiiospkg.AuthorConfig, root *installRoot, descriptors []byte) ([]byte, error) {
	raw, err := os.ReadFile(filepath.Join(dir, cfg.ValidationFile))
	if err != nil {
		return nil, err
	}

	staged, err := aiiospkg.ParseValidation(raw, func(rel string) ([]byte, bool, error) {
		if b, ok := root.files[rel]; ok {
			return b, true, nil
		}
		b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return b, err == nil, err
	})
	if err != nil {
		return nil, err
	}
	for _, c := range staged.Checks {
		if c.Lane != aiiospkg.LaneSession || c.Audio == "" {
			continue
		}
		if c.Unresolved != "" {
			return nil, fmt.Errorf("%s: check %q can never pass: %s", aiiospkg.ValidationFile, c.Name, c.Unresolved)
		}
		if err := root.stage(c.Audio, roleRecording, c.WAV); err != nil {
			return nil, fmt.Errorf("%s: check %q: %w", aiiospkg.ValidationFile, c.Name, err)
		}
	}

	if err := holdValidation(cfg, raw, root.files, descriptors); err != nil {
		return nil, err
	}
	return raw, nil
}

func holdValidation(cfg *aiiospkg.AuthorConfig, raw []byte, members map[string][]byte, descriptors []byte) error {
	v, err := aiiospkg.ParseValidation(raw, func(rel string) ([]byte, bool, error) {
		b, ok := members[rel]
		return b, ok, nil
	})
	if err != nil {
		return err
	}
	p := aiiospkg.PackageChecks{Operations: map[string]aiiospkg.OperationContract{},
		SpeechEngine: cfg.PluginFamily == "voice_interface", Native: map[string]bool{}}
	for _, variant := range cfg.Variants {
		p.Variants = append(p.Variants, variant.VariantID)
		if variant.ExecutionRuntime == "native_t3_component" {
			p.Native[variant.VariantID] = true
		}
	}
	if b, ok := members[aiiospkg.EmbeddingsFile]; ok {
		if p.Source, err = aiiospkg.ParseEmbeddings(b); err != nil {
			return err
		}
	}
	var ops []struct {
		ID               string `json:"id"`
		Effects          string `json:"effects"`
		OperatorConfirms bool   `json:"operator_confirms"`
	}
	if err := json.Unmarshal(descriptors, &ops); err != nil {
		return fmt.Errorf("the descriptor emission is not a list: %v", err)
	}
	session := map[string]bool{}
	ifaces := cfg.InterfaceList()
	methods := make([]string, 0, len(ops))
	for _, op := range ops {
		methods = append(methods, op.ID)
	}
	if byIface, perr := aiiospkg.PartitionMethods(ifaces, methods); perr == nil {
		for _, m := range byIface[aiiospkg.SessionInterfaceID] {
			session[m] = true
		}
	}
	for _, op := range ops {
		if !session[op.ID] {
			p.Operations[op.ID] = aiiospkg.OperationContract{Effects: op.Effects, OperatorConfirms: op.OperatorConfirms}
		}
	}
	return aiiospkg.ValidatePackageChecks(v, p)
}

func holdEngineValidation(cfg *aiiospkg.AuthorConfig, engineFiles map[string][]byte, descriptors []byte) error {
	raw, ok := engineFiles[aiiospkg.ValidationFile]
	if !ok {
		return nil
	}
	return holdValidation(cfg, raw, engineFiles, descriptors)
}
