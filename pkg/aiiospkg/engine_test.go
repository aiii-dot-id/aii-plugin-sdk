package aiiospkg

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

// The engine pair's kit-owned conformance vectors (testdata/engine_pair.json).
// Moved out of vectors/ until an admitting host revision owns
// internal/pluginhost/testdata/engine_pair.json.
type pairVectors struct {
	Floor           string `json:"floor"`
	MaxPackageBytes int64  `json:"max_package_bytes"`
	EngineBlock     []struct {
		Name  string `json:"name"`
		Raw   string `json:"raw"`
		Valid bool   `json:"valid"`
	} `json:"engine_block"`
	Reference []struct {
		Name  string `json:"name"`
		Raw   string `json:"raw"`
		Valid bool   `json:"valid"`
	} `json:"reference"`
	Accelerator []struct {
		Name    string          `json:"name"`
		Engine  bool            `json:"engine"`
		Profile json.RawMessage `json:"profile"`
		Valid   bool            `json:"valid"`
	} `json:"accelerator"`
	Pair struct {
		Engine map[string]json.RawMessage `json:"engine"`
		Plugin map[string]json.RawMessage `json:"plugin"`
		Cases  []struct {
			Name   string                     `json:"name"`
			Engine map[string]json.RawMessage `json:"engine"`
			Plugin map[string]json.RawMessage `json:"plugin"`
			Host   bool                       `json:"host"`
			Author bool                       `json:"author"`
		} `json:"cases"`
	} `json:"pair"`
}

func loadPairVectors(t *testing.T) pairVectors {
	t.Helper()
	raw, err := os.ReadFile("testdata/engine_pair.json")
	if err != nil {
		t.Fatal(err)
	}
	var v pairVectors
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

// pairSide reads one side of a case: the base with the case's members
// over it.
func pairSide(t *testing.T, base, over map[string]json.RawMessage) PairSide {
	t.Helper()
	merged := map[string]json.RawMessage{}
	for k, v := range base {
		merged[k] = v
	}
	for k, v := range over {
		merged[k] = v
	}
	raw, err := json.Marshal(merged)
	if err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var s PairSide
	if err := dec.Decode(&s); err != nil {
		t.Fatalf("a side of the vectors does not read: %v", err)
	}
	return s
}

func pairCase(t *testing.T, name string) error {
	t.Helper()
	v := loadPairVectors(t)
	for _, c := range v.Pair.Cases {
		if c.Name == name {
			return ValidatePair(pairSide(t, v.Pair.Engine, c.Engine), pairSide(t, v.Pair.Plugin, c.Plugin))
		}
	}
	t.Fatalf("the vectors hold no case %q", name)
	return nil
}

// THE KIT HOLDS A PAIR TO THE HOST'S VECTORS: the engine block and the
// reference as the host reads them, each accelerator profile by its mode,
// and every pair. The floor and the ceiling are this kit's constants.
func TestEnginePairVectors(t *testing.T) {
	v := loadPairVectors(t)
	if v.Floor != EngineMinHost || v.MaxPackageBytes != MaxPackageBytes {
		t.Fatalf("the vectors say floor %s and ceiling %d, the kit %s and %d", v.Floor, v.MaxPackageBytes, EngineMinHost, MaxPackageBytes)
	}
	if len(v.EngineBlock) < 10 || len(v.Reference) < 10 || len(v.Accelerator) < 10 || len(v.Pair.Cases) < 20 {
		t.Fatal("the vectors are not the file this test was written for")
	}
	for _, row := range v.EngineBlock {
		if _, err := ParseEngineBlock([]byte(row.Raw)); (err == nil) != row.Valid {
			t.Errorf("engine block %q: accepted=%v, the vectors say %v (%v)", row.Name, err == nil, row.Valid, err)
		}
	}
	for _, row := range v.Reference {
		if _, err := ParseEngineRef([]byte(row.Raw)); (err == nil) != row.Valid {
			t.Errorf("reference %q: accepted=%v, the vectors say %v (%v)", row.Name, err == nil, row.Valid, err)
		}
	}
	for _, row := range v.Accelerator {
		dec := json.NewDecoder(bytes.NewReader(row.Profile))
		dec.DisallowUnknownFields()
		var p AcceleratorProfile
		err := dec.Decode(&p)
		if err == nil {
			validate := ValidateAcceleratorProfile
			if row.Engine {
				validate = ValidateEngineAcceleratorProfile
			}
			err = validate("v", &p)
		}
		if (err == nil) != row.Valid {
			t.Errorf("profile %q: accepted=%v, the vectors say %v (%v)", row.Name, err == nil, row.Valid, err)
		}
	}
	for _, c := range v.Pair.Cases {
		err := ValidatePair(pairSide(t, v.Pair.Engine, c.Engine), pairSide(t, v.Pair.Plugin, c.Plugin))
		if (err == nil) != c.Author || c.Author != c.Host {
			t.Errorf("pair %q: the kit accepts=%v, the vectors say author %v and host %v (%v)", c.Name, err == nil, c.Author, c.Host, err)
		}
	}
}

// AN ENGINE PROFILE REFUSES A SESSION LIMIT: the engine block's
// max_sessions is the one number, and an engine's set declares its memory
// per process and per session; a plugin's profile is read as it was, and
// refuses the engine's figures. An authoring tree with an engine is held
// to the engine's rule.
func TestAnEngineProfileRefusesASessionLimit(t *testing.T) {
	limited := &AcceleratorProfile{OS: "linux", Arch: "x86_64", Backend: "cpu", Precision: "int8", Models: []string{"base"}, MemoryBytes: 1000, SessionMemoryBytes: 200, SessionLimit: 4, Fallback: "none"}
	if err := ValidateEngineAcceleratorProfile("v", limited); err == nil || !strings.Contains(err.Error(), "max_sessions") {
		t.Fatalf("an engine's set with a session limit: %v", err)
	}
	limited.SessionLimit = 0
	if err := ValidateEngineAcceleratorProfile("v", limited); err != nil {
		t.Fatalf("an engine's set: %v", err)
	}
	if err := ValidateAcceleratorProfile("v", limited); err == nil || !strings.Contains(err.Error(), "an engine's") {
		t.Fatalf("a plugin's profile with an engine's figures: %v", err)
	}
	cfg := pairConfig()
	cfg.Variants[0].Accelerator = &AcceleratorProfile{OS: "linux", Arch: "x86_64", Backend: "cpu", Precision: "int8", Models: []string{"base"}, MemoryBytes: 1000, SessionLimit: 2, Fallback: "none"}
	cfg.Models = []ModelDecl{{Name: "base", URL: "https://example.com/base", SHA256: strings.Repeat("a", 64), Size: 1024}}
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "session_limit") {
		t.Fatalf("a pair tree's profile with a session limit: %v", err)
	}
	cfg.Variants[0].Accelerator.SessionLimit, cfg.Variants[0].Accelerator.SessionMemoryBytes = 0, 512
	if err := cfg.Validate(); err != nil {
		t.Fatalf("a pair tree's profile in the engine's terms: %v", err)
	}
	raw, present, err := EngineAcceleratorJSON(cfg.Variants)
	if err != nil || !present || bytes.Contains(raw, []byte("session_limit")) || !bytes.Contains(raw, []byte(`"session_memory_bytes":512`)) {
		t.Fatalf("an engine's profiles render with its memory per session and no limit: %s %v", raw, err)
	}
}

// pairConfig is a valid pair tree's configuration.
func pairConfig() *AuthorConfig {
	return &AuthorConfig{
		ID: "com.example.plugin", Version: "0.1.0", PluginFamily: "tool_bridge", AiiosMinVersion: EngineMinHost,
		Interface: AuthorInterface{ID: "example.tool", Version: 1}, CapabilityEnvelope: []string{},
		Settings: []SettingDecl{{Key: "language", Type: "enum", Title: "Language", Default: "en", Values: []string{"en", "fr"}}},
		Variants: []AuthorVariant{{VariantID: "linux-x86_64-native", Platform: "linux", Arch: "x86_64", Topology: "full_identity_host",
			ExecutionRuntime: "native_t3_component", AdmissionProfile: "platform_reserved", VariantCapabilities: []string{}, Artifact: "dist/engine"}},
		Engine: &AuthorEngine{ID: "com.example.plugin.engine", Version: "0.1.0", URL: "https://example.com/engine.aiiospkg",
			Tenants: "one", MaxSessions: 4, IdleUnloadSeconds: 300},
	}
}

// A MODEL CONDITION NAMING AN UNDECLARED PLUGIN SETTING IS REFUSED: the
// engine's conditional models are read against the plugin's settings,
// which are the identity's choice — in a pair the kit packs, and in the
// tree it packs from.
func TestAModelConditionNamingAnUndeclaredPluginSettingIsRefused(t *testing.T) {
	if err := pairCase(t, "a model condition names a setting the plugin does not declare"); err == nil || !strings.Contains(err.Error(), "against the plugin's settings") {
		t.Fatalf("a pair: %v", err)
	}
	if err := pairCase(t, "a well-formed pair"); err != nil {
		t.Fatalf("the plugin's own enum: %v", err)
	}
	cfg := pairConfig()
	cfg.Models = []ModelDecl{{Name: "fr-pack", URL: "https://example.com/fr", SHA256: strings.Repeat("b", 64), Size: 1024, When: &ModelWhen{Setting: "accent", Values: []string{"fr"}}}}
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "accent") {
		t.Fatalf("a pair tree: %v", err)
	}
	cfg.Models[0].When.Setting = "language"
	if err := cfg.Validate(); err != nil {
		t.Fatalf("a pair tree naming the plugin's setting: %v", err)
	}
}

// A PAIR TREE IS HELD TO WHAT BOTH PACKAGES NEED: an engine of its own id,
// a block in its bounds, the floor, and every variant a native set.
func TestAPairTreeIsHeldToWhatBothPackagesNeed(t *testing.T) {
	if err := pairConfig().Validate(); err != nil {
		t.Fatalf("a pair tree: %v", err)
	}
	for _, tc := range []struct {
		name   string
		change func(*AuthorConfig)
		want   string
	}{
		{"the engine's id is the plugin's", func(c *AuthorConfig) { c.Engine.ID = c.ID }, "a package of its own"},
		{"below the floor", func(c *AuthorConfig) { c.AiiosMinVersion = "0.1.16" }, EngineMinHost},
		{"0.2.3 below planned engine floor", func(c *AuthorConfig) { c.AiiosMinVersion = "0.2.3" }, EngineMinHost},
		{"no floor", func(c *AuthorConfig) { c.AiiosMinVersion = "" }, EngineMinHost},
		{"a plain http url", func(c *AuthorConfig) { c.Engine.URL = "http://example.com/e" }, "https"},
		{"no sessions", func(c *AuthorConfig) { c.Engine.MaxSessions = 0 }, "max_sessions"},
		{"a tenancy it does not know", func(c *AuthorConfig) { c.Engine.Tenants = "few" }, "tenants"},
		{"a WASM variant", func(c *AuthorConfig) {
			c.Variants = append(c.Variants, AuthorVariant{VariantID: "wasm", Platform: "linux", Arch: "x86_64", Topology: "full_identity_host",
				ExecutionRuntime: "wasm_component", AdmissionProfile: "wasm_sandbox", VariantCapabilities: []string{}})
		}, "every variant is a native set"},
	} {
		cfg := pairConfig()
		tc.change(cfg)
		if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
	// The authoring file holds every member of the block: none has a default.
	dir := t.TempDir()
	raw := `{"id":"com.example.plugin","version":"0.1.0","plugin_family":"tool_bridge","aiios_min_version":"0.3.0","interface":{"id":"example.tool","version":1},"capability_envelope":[],"variants":[{"variant_id":"linux-x86_64-native","platform":"linux","arch":"x86_64","topology":"full_identity_host","execution_runtime":"native_t3_component","admission_profile":"platform_reserved","variant_capabilities":[]}],"engine":{"id":"com.example.plugin.engine","version":"0.1.0","url":"https://example.com/e","tenants":"one","max_sessions":1}}`
	if err := os.WriteFile(dir+"/plugin.json", []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadAuthorConfig(dir + "/plugin.json"); err == nil || !strings.Contains(err.Error(), "idle_unload_seconds") {
		t.Fatalf("an engine block without idle_unload_seconds: %v", err)
	}
	if err := os.WriteFile(dir+"/plugin.json", []byte(strings.Replace(raw, `"max_sessions":1}`, `"max_sessions":1,"idle_unload_seconds":0}`, 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadAuthorConfig(dir + "/plugin.json"); err != nil {
		t.Fatalf("an engine block with every member: %v", err)
	}
}

// A SPLIT KEEPS AN ENGINE'S CHECKS TO THE ENGINE: a check whose $ref names the plugin's settings.json resolved over the
// whole tree and would be packed into an engine that does not carry it. The
// split refuses it, naming the check and the member; a check reading only
// the engine's members splits, and settings.json stays the plugin's.
func TestASplitRefusesAnEngineCheckThatReadsThePluginsMember(t *testing.T) {
	install := func(bound string) map[string][]byte {
		return map[string][]byte{
			"interfaces/example.tool.v1.schema.json": []byte(`[{"id":"lookup","input":"schemas/lookup_in.json"}]`),
			"schemas/lookup_in.json":                 []byte(`{"type":"object"}`),
			"variants/linux-x86_64-native/plugin":    []byte("carrier"),
			SettingsFile:                             []byte(`[{"key":"bound_ms","type":"integer","default":5000}]`),
			ModelsFile:                               []byte(`[{"bound_ms":5000}]`),
			ValidationFile: []byte(`{"checks":[{"name":"looks up","sets":["*"],"lane":"operation",` +
				`"call":{"operation":"lookup","arguments":{}},"expect":{"result_contains":["found"]},"within_ms":` + bound + `}]}`),
		}
	}
	in := install(`{"$ref":"settings.json#/0/default"}`)
	if _, _, err := SplitPairInstall(in, in["interfaces/example.tool.v1.schema.json"]); err == nil ||
		!strings.Contains(err.Error(), `check "looks up" refers to settings.json, which is the plugin's`) {
		t.Fatalf("a check reading the plugin's settings.json split: %v", err)
	}
	in = install(`{"$ref":"models.json#/0/bound_ms"}`)
	engine, plugin, err := SplitPairInstall(in, in["interfaces/example.tool.v1.schema.json"])
	if err != nil {
		t.Fatalf("a check reading the engine's own member: %v", err)
	}
	if _, has := engine[SettingsFile]; has {
		t.Fatal("the plugin's settings were copied into the engine")
	}
	if _, has := plugin[SettingsFile]; !has {
		t.Fatal("the plugin lost its settings")
	}
	v, err := ParseValidation(engine[ValidationFile], func(rel string) ([]byte, bool, error) {
		b, ok := engine[rel]
		return b, ok, nil
	})
	if err != nil || len(v.Checks) != 1 || v.Checks[0].Unresolved != "" || v.Checks[0].Within != 5*time.Second {
		t.Fatalf("the engine's check over its own members: %v %+v", err, v)
	}
}

// THE TREE'S INSTALL-ROOT SPLITS BY OWNER, and the two manifests each
// package carries are built from the right half: the engine with its
// block and no envelope, the plugin naming the engine on every variant.
func TestAPairTreeSplitsByOwner(t *testing.T) {
	install := map[string][]byte{
		"interfaces/example.tool.v1.schema.json": []byte(`[{"id":"lookup","input":"schemas/lookup_in.json"}]`),
		"schemas/lookup_in.json":                 []byte(`{"type":"object"}`),
		"variants/linux-x86_64-native/plugin":    []byte("carrier"),
		SettingsFile:                             []byte(`[]`),
		ModelsFile:                               []byte(`[]`),
		ValidationFile: []byte(`{"checks":[{"name":"looks up","sets":["*"],"lane":"operation",` +
			`"call":{"operation":"lookup","arguments":{}},"expect":{"result_contains":["found"]},"within_ms":5000}]}`),
		"checks/tone.wav": []byte("RIFF"),
	}
	engine, plugin, err := SplitPairInstall(install, install["interfaces/example.tool.v1.schema.json"])
	if err != nil {
		t.Fatal(err)
	}
	for rel := range install {
		_, e := engine[rel]
		_, p := plugin[rel]
		shared := strings.HasPrefix(rel, "interfaces/") || rel == "schemas/lookup_in.json"
		switch {
		case shared && !(e && p), rel == SettingsFile && (e || !p), !shared && rel != SettingsFile && (!e || p):
			t.Errorf("%s: in the engine %v, in the plugin %v", rel, e, p)
		}
	}
	cfg := pairConfig()
	cfg.Settings = nil
	em, err := EngineManifest(cfg, []string{"lookup"}, engine)
	if err != nil {
		t.Fatal(err)
	}
	ref := EngineRef{ID: cfg.Engine.ID, Version: cfg.Engine.Version, URL: cfg.Engine.URL, SHA256: "sha256:" + strings.Repeat("c", 64), Size: 4096}
	pm, err := EngineBackedManifest(cfg, []string{"lookup"}, plugin, ref)
	if err != nil {
		t.Fatal(err)
	}
	es, err := PairSideOf(em, engine)
	if err != nil {
		t.Fatal(err)
	}
	ps, err := PairSideOf(pm, plugin)
	if err != nil {
		t.Fatal(err)
	}
	if err := ValidatePair(es, ps); err != nil {
		t.Fatalf("the halves a tree builds are a pair: %v", err)
	}
	if !bytes.Contains(em, []byte(`"kind":"engine"`)) || bytes.Contains(em, []byte("capability_envelope")) || !bytes.Contains(em, []byte(`"engine":{"idle_unload_seconds":300,"max_sessions":4,"tenants":"one"}`)) {
		t.Fatalf("the engine's manifest: %s", em)
	}
	if !bytes.Contains(pm, []byte(`"execution_runtime":"engine"`)) || bytes.Contains(pm, []byte("entrypoint")) || bytes.Contains(pm, []byte("artifact_hash")) || !bytes.Contains(pm, []byte(`"package_hash":"`+PackageHash(plugin)+`"`)) {
		t.Fatalf("the plugin's manifest: %s", pm)
	}
	if _, err := EngineBackedManifest(cfg, []string{"lookup"}, plugin, EngineRef{ID: "com.example.other", Version: "0.1.0", URL: cfg.Engine.URL, SHA256: ref.SHA256, Size: 1}); err == nil {
		t.Fatal("a plugin was built naming another engine than its tree's")
	}
}
