package aiiospkg

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
)

const EngineMinHost = "0.3.0"

const MaxPackageBytes = 512 << 20

const (
	EngineTenantsOne       = "one"
	EngineTenantsMany      = "many"
	MaxEngineSessions      = 64
	MaxEngineIdleUnloadSec = 86400
)

type EngineBlock struct {
	Tenants           string `json:"tenants"`
	MaxSessions       int    `json:"max_sessions"`
	IdleUnloadSeconds int    `json:"idle_unload_seconds"`
}

func (b EngineBlock) Validate() error {
	switch {
	case b.Tenants != EngineTenantsOne && b.Tenants != EngineTenantsMany:
		return fmt.Errorf("engine tenants is %q or %q", EngineTenantsOne, EngineTenantsMany)
	case b.MaxSessions < 1 || b.MaxSessions > MaxEngineSessions:
		return fmt.Errorf("engine max_sessions is 1..%d (the sessions your engine's code serves at once)", MaxEngineSessions)
	case b.IdleUnloadSeconds < 0 || b.IdleUnloadSeconds > MaxEngineIdleUnloadSec:
		return fmt.Errorf("engine idle_unload_seconds is 0..%d (0: never unloaded for being idle)", MaxEngineIdleUnloadSec)
	}
	return nil
}

func ParseEngineBlock(raw []byte) (*EngineBlock, error) {
	var b EngineBlock
	present := map[string]bool{}
	err := readStrict(raw, "the engine block", func(dec *json.Decoder, key string) (bool, error) {
		present[key] = true
		switch key {
		case "tenants":
			return true, readString(dec, key, &b.Tenants)
		case "max_sessions":
			return true, readInt(dec, key, &b.MaxSessions)
		case "idle_unload_seconds":
			return true, readInt(dec, key, &b.IdleUnloadSeconds)
		}
		return false, nil
	})
	if err != nil {
		return nil, err
	}
	if !present["tenants"] || !present["max_sessions"] || !present["idle_unload_seconds"] {
		return nil, errors.New("the engine block declares tenants, max_sessions and idle_unload_seconds; none has a default")
	}
	return &b, b.Validate()
}

type EngineRef struct {
	ID      string `json:"id"`
	Version string `json:"version"`
	URL     string `json:"url"`
	SHA256  string `json:"sha256"`
	Size    int64  `json:"size"`
}

var reFileDigest = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

func (r EngineRef) Validate() error {
	switch {
	case !ValidPluginID(r.ID):
		return fmt.Errorf("engine id %q does not match the manifest id grammar", r.ID)
	case r.Version == "":
		return errors.New("engine version is empty")
	case !reFileDigest.MatchString(r.SHA256):
		return errors.New("engine sha256 must be sha256:<64-lowercase-hex>, the digest of the whole signed engine file")
	case r.Size < 1 || r.Size > MaxPackageBytes:
		return fmt.Errorf("engine size is 1..%d bytes", MaxPackageBytes)
	}
	return validEngineURL(r.URL)
}

func validEngineURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return fmt.Errorf("engine url %q must be an https URL with a host and no credentials", raw)
	}
	return nil
}

func ParseEngineRef(raw []byte) (*EngineRef, error) {
	var r EngineRef
	present := map[string]bool{}
	err := readStrict(raw, "an engine reference", func(dec *json.Decoder, key string) (bool, error) {
		present[key] = true
		switch key {
		case "id":
			return true, readString(dec, key, &r.ID)
		case "version":
			return true, readString(dec, key, &r.Version)
		case "url":
			return true, readString(dec, key, &r.URL)
		case "sha256":
			return true, readString(dec, key, &r.SHA256)
		case "size":
			return true, readInt64(dec, key, &r.Size)
		}
		return false, nil
	})
	if err != nil {
		return nil, err
	}
	for _, k := range []string{"id", "version", "url", "sha256", "size"} {
		if !present[k] {
			return nil, errors.New("an engine reference declares id, version, url, sha256 and size")
		}
	}
	return &r, r.Validate()
}

func readStrict(raw []byte, what string, member func(dec *json.Decoder, key string) (bool, error)) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := readObject(dec, what, func(key string) (bool, error) { return member(dec, key) }); err != nil {
		return fmt.Errorf("%s: %v", what, err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return fmt.Errorf("%s: trailing content", what)
	}
	return nil
}

func readInt64(dec *json.Decoder, what string, out *int64) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	n, ok := tok.(json.Number)
	if !ok {
		return fmt.Errorf("%s must be a whole number", what)
	}
	i, err := n.Int64()
	if err != nil {
		return fmt.Errorf("%s must be a whole number", what)
	}
	*out = i
	return nil
}

type AuthorEngine struct {
	ID                string `json:"id"`
	Version           string `json:"version"`
	URL               string `json:"url"`
	Tenants           string `json:"tenants"`
	MaxSessions       int    `json:"max_sessions"`
	IdleUnloadSeconds int    `json:"idle_unload_seconds"`
}

func (e *AuthorEngine) Block() EngineBlock {
	return EngineBlock{Tenants: e.Tenants, MaxSessions: e.MaxSessions, IdleUnloadSeconds: e.IdleUnloadSeconds}
}

var authorEngineMembers = []string{"id", "version", "url", "tenants", "max_sessions", "idle_unload_seconds"}

func (c *AuthorConfig) validateEngine() error {
	e := c.Engine
	switch {
	case !ValidPluginID(e.ID):
		return fmt.Errorf("engine.id %q does not match the manifest id grammar", e.ID)
	case e.ID == c.ID:
		return fmt.Errorf("engine.id is the plugin's own id; an engine is a package of its own (e.g. %s.engine)", c.ID)
	}
	if err := validVersion(e.Version); err != nil {
		return fmt.Errorf("engine.%v", err)
	}
	if err := validEngineURL(e.URL); err != nil {
		return err
	}
	if err := e.Block().Validate(); err != nil {
		return err
	}
	if !ValidHostVersion(c.AiiosMinVersion) || CompareHostVersion(c.AiiosMinVersion, EngineMinHost) < 0 {
		return fmt.Errorf("a plugin with an engine requires aiios_min_version >= %s (the planned minimum for engine packages); earlier hosts refuse engine manifests", EngineMinHost)
	}
	for _, v := range c.Variants {
		if v.ExecutionRuntime != "native_t3_component" {
			return fmt.Errorf("variant %s runs %s; with an engine every variant is a native set the engine carries, and the plugin's variant runs it", v.VariantID, v.ExecutionRuntime)
		}
	}
	return nil
}

const EngineRuntime = "engine"

func (c *AuthorConfig) EmittedRuntime(v AuthorVariant) string {
	if c.Engine != nil {
		return EngineRuntime
	}
	return v.ExecutionRuntime
}

func (c *AuthorConfig) EngineConfig() *AuthorConfig {
	e := *c
	e.ID, e.Version = c.Engine.ID, c.Engine.Version
	return &e
}

var (
	engineOwned = []string{AcceleratorFile, RuntimesFile, ModelsFile, EmbeddingsFile, ValidationFile}
	pluginOwned = []string{SettingsFile, WebhooksFile, ScheduleFile, SubscriptionsFile}
)

func SplitPairInstall(install map[string][]byte, descriptors []byte) (engine, plugin map[string][]byte, err error) {
	var ops []struct {
		Input  string `json:"input"`
		Output string `json:"output"`
	}
	if err := json.Unmarshal(descriptors, &ops); err != nil {
		return nil, nil, fmt.Errorf("the descriptor emission is not a list: %v", err)
	}
	shared := map[string]bool{}
	for _, op := range ops {
		shared[op.Input], shared[op.Output] = true, true
	}
	engine, plugin = map[string][]byte{}, map[string][]byte{}
	for rel, b := range install {
		switch {
		case slices.Contains(pluginOwned, rel):
			plugin[rel] = b
		case strings.HasPrefix(rel, "interfaces/"), rel != "" && shared[rel]:
			engine[rel], plugin[rel] = b, b
		default:
			engine[rel] = b
		}
	}
	if err := engineChecksReadTheEngine(engine, plugin); err != nil {
		return nil, nil, err
	}
	return engine, plugin, nil
}

func engineChecksReadTheEngine(engine, plugin map[string][]byte) error {
	raw, ok := engine[ValidationFile]
	if !ok {
		return nil
	}
	crossed := map[string]bool{}
	v, err := ParseValidation(raw, func(rel string) ([]byte, bool, error) {
		if b, ok := engine[rel]; ok {
			return b, true, nil
		}
		if _, ok := plugin[rel]; ok {
			crossed[rel] = true
		}
		return nil, false, nil
	})
	if err != nil {
		return err
	}
	members := slices.Sorted(maps.Keys(crossed))
	const why = "which is the plugin's: an engine's checks run on the engine and read only the engine's members — write the value into the check"
	for _, c := range v.Checks {
		for _, rel := range members {
			if strings.Contains(c.Unresolved, rel) {
				return fmt.Errorf("%s: check %q refers to %s, %s", ValidationFile, c.Name, rel, why)
			}
		}
	}
	if len(members) > 0 {
		return fmt.Errorf("%s refers to %s, %s", ValidationFile, strings.Join(members, ", "), why)
	}
	return nil
}

func EngineManifest(cfg *AuthorConfig, methods []string, engineFiles map[string][]byte) ([]byte, error) {
	if cfg.Engine == nil {
		return nil, errors.New("plugin.json declares no engine")
	}
	ecfg := cfg.EngineConfig()
	ecfg.CapabilityEnvelope = []string{}
	ecfg.Variants = append([]AuthorVariant(nil), cfg.Variants...)
	for i := range ecfg.Variants {
		ecfg.Variants[i].VariantCapabilities = []string{}
	}
	raw, err := BuildManifest(ecfg, methods, engineFiles)
	if err != nil {
		return nil, err
	}
	var m map[string]interface{}
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	m["kind"] = "engine"
	delete(m, "capability_envelope")
	block := cfg.Engine.Block()
	m["engine"] = map[string]interface{}{"tenants": block.Tenants, "max_sessions": block.MaxSessions, "idle_unload_seconds": block.IdleUnloadSeconds}
	return marshalCanonical(m)
}

func EngineBackedManifest(cfg *AuthorConfig, methods []string, pluginFiles map[string][]byte, ref EngineRef) ([]byte, error) {
	if cfg.Engine == nil {
		return nil, errors.New("plugin.json declares no engine")
	}
	if err := ref.Validate(); err != nil {
		return nil, err
	}
	if ref.ID != cfg.Engine.ID || ref.Version != cfg.Engine.Version {
		return nil, fmt.Errorf("the reference names %s %s; plugin.json's engine is %s %s", ref.ID, ref.Version, cfg.Engine.ID, cfg.Engine.Version)
	}

	staged := make(map[string][]byte, len(pluginFiles)+len(cfg.Variants))
	for rel, b := range pluginFiles {
		staged[rel] = b
	}
	for _, v := range cfg.Variants {
		staged[EntrypointRel(v)] = nil
	}
	pcfg := *cfg
	pcfg.VariantPreference = nil
	raw, err := BuildManifest(&pcfg, methods, staged)
	if err != nil {
		return nil, err
	}
	var m map[string]interface{}
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	variants, _ := m["variants"].([]interface{})
	for _, item := range variants {
		v := item.(map[string]interface{})
		delete(v, "entrypoint")
		delete(v, "artifact_hash")
		delete(v, "requirements")
		v["execution_runtime"] = EngineRuntime
		v["engine"] = map[string]interface{}{"id": ref.ID, "version": ref.Version, "url": ref.URL, "sha256": ref.SHA256, "size": ref.Size}
	}
	delete(m, "requirements")
	m["package_hash"] = PackageHash(pluginFiles)
	return marshalCanonical(m)
}

type EngineFile struct {
	Path   string
	SHA256 string
	Size   int64

	Kind, ID, Version, PackageHash, ManifestHash string

	InstallHash string

	Signatures []string
}

func (f *EngineFile) Ref(url string) EngineRef {
	return EngineRef{ID: f.ID, Version: f.Version, URL: url, SHA256: f.SHA256, Size: f.Size}
}

func (f *EngineFile) PlatformSigned() bool { return slices.Contains(f.Signatures, "platform.sig") }

const maxBundleMembers = 1 << 16

func ReadEngineFile(path string) (*EngineFile, error) { return readEngineFile(path, maxTarBytes) }

func readEngineFile(path string, ceiling int64) (*EngineFile, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if info.Size() < 1 || info.Size() > MaxPackageBytes {
		return nil, fmt.Errorf("%s is %d bytes; an engine file is 1..%d", path, info.Size(), MaxPackageBytes)
	}

	whole := sha256.New()
	sized := &io.LimitedReader{R: f, N: info.Size()}
	z, err := gzip.NewReader(io.TeeReader(sized, whole))
	if err != nil {
		return nil, fmt.Errorf("%s is not a package: %v", path, err)
	}
	z.Multistream(false)
	unpacked := &io.LimitedReader{R: z, N: ceiling + 1}
	past := func(err error) error {
		if unpacked.N <= 0 {
			return fmt.Errorf("%s unpacks past the %d-byte tar ceiling", path, ceiling)
		}
		return err
	}
	tr := tar.NewReader(unpacked)
	out := &EngineFile{Path: path, Size: info.Size()}
	files := map[string]string{}
	var manifest []byte
	root := ""
	for n := 0; ; n++ {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, past(fmt.Errorf("%s: %v", path, err))
		}
		if n >= maxBundleMembers {
			return nil, fmt.Errorf("%s holds more than %d members", path, maxBundleMembers)
		}
		name := strings.TrimSuffix(h.Name, "/")
		if root == "" {
			root = name
			continue
		}
		rel, ok := strings.CutPrefix(name, root+"/")
		if !ok {
			return nil, fmt.Errorf("%s: member %q is outside its root", path, name)
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		switch {
		case rel == "manifest.json":
			if manifest, err = io.ReadAll(io.LimitReader(tr, 1<<20+1)); err != nil {
				return nil, past(err)
			}
		case strings.HasPrefix(rel, "install-root/"):
			sum := sha256.New()
			if _, err := io.Copy(sum, tr); err != nil {
				return nil, past(err)
			}
			files[strings.TrimPrefix(rel, "install-root/")] = hex.EncodeToString(sum.Sum(nil))
		case strings.HasPrefix(rel, "signatures/"):
			out.Signatures = append(out.Signatures, strings.TrimPrefix(rel, "signatures/"))
		}
	}
	if _, err := io.Copy(io.Discard, unpacked); err != nil {
		return nil, err
	}
	if err := past(nil); err != nil {
		return nil, err
	}
	if _, err := io.Copy(whole, sized); err != nil {
		return nil, err
	}
	if sized.N != 0 {
		return nil, fmt.Errorf("%s ended %d bytes short of the size it had when opened", path, sized.N)
	}
	if n, _ := f.Read(make([]byte, 1)); n != 0 {
		return nil, fmt.Errorf("%s grew while it was read", path)
	}
	out.SHA256 = "sha256:" + hex.EncodeToString(whole.Sum(nil))
	if manifest == nil || len(manifest) > 1<<20 {
		return nil, fmt.Errorf("%s carries no manifest.json of at most 1 MiB", path)
	}
	var m struct {
		Kind        string `json:"kind"`
		ID          string `json:"id"`
		Version     string `json:"version"`
		PackageHash string `json:"package_hash"`
	}
	if err := json.Unmarshal(manifest, &m); err != nil {
		return nil, fmt.Errorf("%s: its manifest does not read: %v", path, err)
	}
	out.Kind, out.ID, out.Version, out.PackageHash = m.Kind, m.ID, m.Version, m.PackageHash
	if out.ManifestHash, err = ManifestHash(manifest); err != nil {
		return nil, err
	}
	out.InstallHash = packageHashOfDigests(files)
	return out, nil
}

type PairInterface struct {
	ID         string   `json:"id"`
	Version    int      `json:"version"`
	SchemaHash string   `json:"schema_hash"`
	Methods    []string `json:"methods"`
}

type PairVariant struct {
	Platform string `json:"platform"`
	Arch     string `json:"arch"`
	Topology string `json:"topology"`
	Engine   *struct {
		ID      string `json:"id"`
		Version string `json:"version"`
	} `json:"engine,omitempty"`
}

type PairSide struct {
	ID              string          `json:"id"`
	Version         string          `json:"version"`
	AiiosMinVersion string          `json:"aiios_min_version"`
	Family          string          `json:"family"`
	Interfaces      []PairInterface `json:"interfaces"`
	Variants        []PairVariant   `json:"variants"`
	Members         []string        `json:"members"`
	Settings        []SettingDecl   `json:"settings"`
	Models          []ModelDecl     `json:"models"`
}

func PairSideOf(manifest []byte, files map[string][]byte) (PairSide, error) {
	var m struct {
		ID              string `json:"id"`
		Version         string `json:"version"`
		AiiosMinVersion string `json:"aiios_min_version"`
		Family          string `json:"plugin_family"`
		Interfaces      struct {
			Core     []PairInterface `json:"core"`
			Optional []PairInterface `json:"optional"`
		} `json:"interfaces"`
		Variants []PairVariant `json:"variants"`
	}
	if err := json.Unmarshal(manifest, &m); err != nil {
		return PairSide{}, fmt.Errorf("the manifest does not read: %v", err)
	}
	s := PairSide{ID: m.ID, Version: m.Version, AiiosMinVersion: m.AiiosMinVersion, Family: m.Family,
		Interfaces: append(m.Interfaces.Core, m.Interfaces.Optional...), Variants: m.Variants}
	for rel := range files {
		s.Members = append(s.Members, rel)
	}
	slices.Sort(s.Members)
	if raw, ok := files[SettingsFile]; ok {
		if err := json.Unmarshal(raw, &s.Settings); err != nil {
			return PairSide{}, fmt.Errorf("%s does not read: %v", SettingsFile, err)
		}
	}
	if raw, ok := files[ModelsFile]; ok {
		if err := json.Unmarshal(raw, &s.Models); err != nil {
			return PairSide{}, fmt.Errorf("%s does not read: %v", ModelsFile, err)
		}
	}
	return s, nil
}

func ValidatePair(engine, plugin PairSide) error {
	if engine.Family != plugin.Family {
		return fmt.Errorf("the engine's family is %s and the plugin's %s; they are one family", engine.Family, plugin.Family)
	}
	ifaces := map[string]PairInterface{}
	for _, d := range engine.Interfaces {
		ifaces[d.ID] = d
	}
	for _, d := range plugin.Interfaces {
		e, ok := ifaces[d.ID]
		switch {
		case !ok:
			return fmt.Errorf("the plugin declares interface %s, which the engine does not implement", d.ID)
		case e.Version != d.Version:
			return fmt.Errorf("interface %s is version %d in the plugin and %d in the engine", d.ID, d.Version, e.Version)
		case e.SchemaHash != d.SchemaHash:
			return fmt.Errorf("interface %s's descriptor differs across the pair; both carry the same bytes", d.ID)
		}
		for _, method := range d.Methods {
			if !slices.Contains(e.Methods, method) {
				return fmt.Errorf("the plugin declares %s's method %s, which the engine does not implement", d.ID, method)
			}
		}
	}
	for _, rel := range pluginOwned {
		if slices.Contains(engine.Members, rel) {
			return fmt.Errorf("the engine carries %s; an engine carries nothing an identity configures or that calls or wakes it — its plugin does", rel)
		}
	}
	for _, rel := range engineOwned {
		if slices.Contains(plugin.Members, rel) {
			return fmt.Errorf("the plugin carries %s; an engine-backed plugin carries no material declaration of its own — its engine does", rel)
		}
	}
	named := false
	for _, v := range plugin.Variants {
		if v.Engine == nil || v.Engine.ID != engine.ID || v.Engine.Version != engine.Version {
			continue
		}
		named = true
		if !slices.ContainsFunc(engine.Variants, func(s PairVariant) bool {
			return s.Platform == v.Platform && s.Arch == v.Arch && s.Topology == v.Topology
		}) {
			return fmt.Errorf("the plugin names the engine for %s/%s %s, and the engine declares no set there", v.Platform, v.Arch, v.Topology)
		}
	}
	if !named {
		return fmt.Errorf("no variant of the plugin names engine %s %s", engine.ID, engine.Version)
	}
	if err := ValidateModelConditions(engine.Models, plugin.Settings, engine.AiiosMinVersion); err != nil {
		return fmt.Errorf("the engine's models, against the plugin's settings: %v", err)
	}
	return nil
}
