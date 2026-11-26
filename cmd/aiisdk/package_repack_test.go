package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"testing"

	"github.com/aiii-dot-id/aii-plugin-sdk/pkg/aiiospkg"
)

// packSnapshot is a staged tree and its archive as they are on disk:
// every directory, every file's bytes, and the archive's bytes.
type packSnapshot struct {
	entries map[string]string // "dir:<rel>" -> "", "file:<rel>" -> its bytes
	archive []byte
}

func snapshotPack(t *testing.T, stage, archive string) packSnapshot {
	t.Helper()
	s := packSnapshot{entries: map[string]string{}}
	err := filepath.WalkDir(stage, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(stage, p)
		if err != nil {
			return err
		}
		if d.IsDir() {
			s.entries["dir:"+filepath.ToSlash(rel)] = ""
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		s.entries["file:"+filepath.ToSlash(rel)] = string(b)
		return nil
	})
	if err != nil {
		t.Fatalf("read the staged tree: %v", err)
	}
	if s.archive, err = os.ReadFile(archive); err != nil {
		t.Fatalf("read the archive: %v", err)
	}
	return s
}

func (s packSnapshot) archiveSum() string {
	sum := sha256.Sum256(s.archive)
	return hex.EncodeToString(sum[:])
}

// sameAs fails unless after holds exactly the directories, the files and
// the bytes of before, and the same archive bytes.
func (s packSnapshot) sameAs(t *testing.T, after packSnapshot) {
	t.Helper()
	var drift []string
	for k, v := range s.entries {
		if w, ok := after.entries[k]; !ok {
			drift = append(drift, "gone "+k)
		} else if w != v {
			drift = append(drift, "changed "+k)
		}
	}
	for k := range after.entries {
		if _, ok := s.entries[k]; !ok {
			drift = append(drift, "new "+k)
		}
	}
	sort.Strings(drift)
	if len(drift) > 0 {
		t.Errorf("the staged tree changed: %s", strings.Join(drift, "; "))
	}
	if s.archiveSum() != after.archiveSum() {
		t.Errorf("the archive changed: sha256 %s, was %s", after.archiveSum(), s.archiveSum())
	}
	files := 0
	for k := range s.entries {
		if strings.HasPrefix(k, "file:") {
			files++
		}
	}
	t.Logf("staged tree: %d entries (%d files) byte-identical: %v; archive sha256 before %s after %s", len(s.entries), files, len(drift) == 0, s.archiveSum(), after.archiveSum())
}

// stderrDuring runs fn and answers what it wrote to stderr.
func stderrDuring(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	read := make(chan string)
	go func() { b, _ := io.ReadAll(r); read <- string(b) }()
	saved := os.Stderr
	os.Stderr = w
	defer func() { os.Stderr = saved }()
	fn()
	os.Stderr = saved
	w.Close()
	return <-read
}

// writeTestFile is os.WriteFile; a control may replace it to stand in for
// a volume that refuses or renames a name, or one that cannot write at all.
var writeTestFile = os.WriteFile

// refusesTheName reports whether err is a file system refusing a name as
// spelled: an invalid argument or an illegal byte sequence, or Windows'
// ERROR_INVALID_NAME. Any other error (EIO, a full disk, a denied
// permission) is not about the name.
func refusesTheName(err error) bool {
	if errors.Is(err, syscall.EINVAL) || errors.Is(err, syscall.EILSEQ) {
		return true
	}
	var errno syscall.Errno
	return runtime.GOOS == "windows" && errors.As(err, &errno) && errno == 123 // ERROR_INVALID_NAME
}

// writeAsSpelled writes one file under dir at rel and skips the test unless
// the volume kept that exact spelling: some refuse or rename a component
// ending in a dot or a Windows device name. Only a refusal of the name
// skips. A plain name with the same bytes is written in the same directory
// first, and the test fails if that fails (a full disk, an I/O error), or
// if the spelling's own write fails with an error that is not a refusal
// of the name. The in-memory tests below hold the same spellings to the
// grammar on every volume.
func writeAsSpelled(t *testing.T, dir, rel string, b []byte) {
	t.Helper()
	path := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	probe := filepath.Join(filepath.Dir(path), "plain-name-probe.json")
	if err := writeTestFile(probe, b, 0o644); err != nil {
		t.Fatalf("this volume cannot write a plain name beside %q: %v", rel, err)
	}
	if err := os.Remove(probe); err != nil {
		t.Fatal(err)
	}
	if err := writeTestFile(path, b, 0o644); err != nil {
		if !refusesTheName(err) {
			t.Fatalf("writing %q failed, and not as a refusal of the name: %v", rel, err)
		}
		t.Skipf("this volume refuses %q (%v), and took a plain name in the same directory; TestTheBadSpellingsAreRefusedInMemory holds it to the grammar", rel, err)
	}
	ents, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	base := filepath.Base(path)
	for _, e := range ents {
		if e.Name() == base {
			if got, err := os.ReadFile(path); err != nil || string(got) != string(b) {
				t.Fatalf("%q reads back %d bytes, err %v; wrote %d", rel, len(got), err, len(b))
			}
			return
		}
	}
	t.Skipf("this volume did not keep %q as spelled; TestTheBadSpellingsAreRefusedInMemory holds it to the grammar", rel)
}

// The spellings the repack tests use, each with the grammar's refusal.
var badSpellings = []struct{ name, rel, rule string }{
	{"a component ending in a dot", "schemas/echo_in.", `component "echo_in." ends in a dot`},
	{"a Windows device name", "schemas/con.json", `component "con.json" has a Windows device-name stem`},
	{"a recording ending in a dot", "checks/tone-16k.", `component "tone-16k." ends in a dot`},
}

// THE BAD SPELLINGS ARE REFUSED IN MEMORY, ON EVERY VOLUME. Each spelling
// the repack tests write to disk is refused, with its rule named, by
// CheckMemberPath, by the install root's stage (naming the role), and by
// stagePackage before it touches the earlier stage. Nothing here writes
// the spelling to a file system.
func TestTheBadSpellingsAreRefusedInMemory(t *testing.T) {
	for _, bad := range badSpellings {
		t.Run(bad.name, func(t *testing.T) {
			if err := aiiospkg.CheckMemberPath(bad.rel); err == nil || !strings.Contains(err.Error(), bad.rule) {
				t.Errorf("CheckMemberPath(%q) = %v, want %s", bad.rel, err, bad.rule)
			}
			err := newInstallRoot().stage(bad.rel, roleFixture, []byte(rolesSchema))
			if err == nil || !strings.Contains(err.Error(), bad.rule) || !strings.Contains(err.Error(), string(roleFixture)) {
				t.Errorf("stage(%q) = %v, want %s naming the %s", bad.rel, err, bad.rule, roleFixture)
			}
			dir, cfg := rolesDir(t, map[string]string{"schemas/echo_in.json": rolesSchema})
			if code := packIn(t, dir, cfg, []string{"schemas/echo_in.json"}); code != 0 {
				t.Fatalf("the good pack: exit %d", code)
			}
			before := snapshotPack(t, stageDir(dir, cfg), bundlePath(dir, cfg))
			install := map[string][]byte{bad.rel: []byte(rolesSchema), "validation.json": []byte(rolesChecks)}
			_, _, err = stagePackage(dir, cfg, []byte(before.entries["file:manifest.json"]), install)
			if err == nil || !strings.Contains(err.Error(), bad.rule) {
				t.Fatalf("stagePackage(%q) = %v, want %s", bad.rel, err, bad.rule)
			}
			t.Logf("refused: %v", err)
			before.sameAs(t, snapshotPack(t, stageDir(dir, cfg), bundlePath(dir, cfg)))
		})
	}
}

// A REFUSED REPACK LEAVES THE EARLIER STAGE AND ARCHIVE AS THEY WERE. A
// good pack stages its tree and writes its archive; a repack in the same
// plugin directory whose install-root holds a name the archive's grammar
// refuses (a component ending in a dot, a Windows device name) is refused,
// with the grammar's rule named, and the staged tree and the archive are
// byte for byte what the good pack left. The bad file is written only
// where the volume keeps its spelling.
func TestARefusedRepackLeavesTheEarlierStageAndArchive(t *testing.T) {
	for _, bad := range badSpellings[:2] {
		t.Run(bad.name, func(t *testing.T) {
			dir, cfg := rolesDir(t, map[string]string{"schemas/echo_in.json": rolesSchema})
			writeAsSpelled(t, dir, bad.rel, []byte(rolesSchema))
			if code := packIn(t, dir, cfg, []string{"schemas/echo_in.json"}); code != 0 {
				t.Fatalf("the good pack: exit %d", code)
			}
			before := snapshotPack(t, stageDir(dir, cfg), bundlePath(dir, cfg))
			code := 0
			told := stderrDuring(t, func() { code = packIn(t, dir, cfg, []string{bad.rel}) })
			if code == 0 {
				t.Fatalf("a repack naming %s: exit 0", bad.rel)
			}
			if !strings.Contains(told, bad.rule) {
				t.Fatalf("a repack naming %s: exit %d without the grammar's refusal (%s); told: %s", bad.rel, code, bad.rule, told)
			}
			t.Logf("exit %d: %s", code, strings.TrimSpace(told))
			before.sameAs(t, snapshotPack(t, stageDir(dir, cfg), bundlePath(dir, cfg)))
		})
	}
}

// THE STAGE IS TOUCHED ONLY BY A TREE THE ARCHIVE'S OWN VALIDATOR PASSES.
// stagePackage is given install-roots no stage call made, each refused by
// the package format's grammar only as a whole tree or a member path (a
// full path past its byte bound, a component ending in a dot): it refuses
// them without removing or writing anything.
func TestStagePackageWritesNothingForATreeTheArchiveRefuses(t *testing.T) {
	for _, bad := range []struct {
		name string
		rel  string

		rule string
	}{
		{"a member path past the byte bound", "schemas/" + strings.Repeat("a", 200) + "/" + strings.Repeat("b", 200) + "/" + strings.Repeat("c", 200) + ".json", "member path length"},
		{"a component ending in a dot", "schemas/echo_in.", `component "echo_in." ends in a dot`},
	} {
		t.Run(bad.name, func(t *testing.T) {
			dir, cfg := rolesDir(t, map[string]string{"schemas/echo_in.json": rolesSchema})
			if code := packIn(t, dir, cfg, []string{"schemas/echo_in.json"}); code != 0 {
				t.Fatalf("the good pack: exit %d", code)
			}
			before := snapshotPack(t, stageDir(dir, cfg), bundlePath(dir, cfg))
			manifest := []byte(before.entries["file:manifest.json"])
			install := map[string][]byte{bad.rel: []byte(rolesSchema), "validation.json": []byte(rolesChecks)}
			if _, _, err := stagePackage(dir, cfg, manifest, install); err == nil || !strings.Contains(err.Error(), bad.rule) {
				t.Fatalf("stagePackage(%s) = %v, want %s", bad.rel, err, bad.rule)
			} else {
				t.Logf("refused: %v", err)
			}
			before.sameAs(t, snapshotPack(t, stageDir(dir, cfg), bundlePath(dir, cfg)))
		})
	}
}

// A REFUSED REPACK OF A PAIR'S ENGINE LEAVES ITS STAGE AND ARCHIVE. The
// voice skeleton's engine is packed (the engine step needs no signing);
// then its checks name a recording at a path ending in a dot, and the
// repack, through cmdPackage and packPair, is refused with the grammar's
// rule named and the engine's staged tree and archive byte for byte as
// they were. The recording is written only where the volume keeps its
// spelling.
func TestARefusedRepackOfAPairsEngineLeavesItsStageAndArchive(t *testing.T) {
	dir, cfg := voiceSkelPair(t)
	ecfg := cfg.EngineConfig()
	inDir(t, dir, func() {
		if code := cmdPackage(nil); code != 0 {
			t.Fatalf("the engine's pack: exit %d", code)
		}
	})
	before := snapshotPack(t, stageDir(dir, ecfg), bundlePath(dir, ecfg))
	checks, err := os.ReadFile(filepath.Join(dir, "validation.json"))
	if err != nil {
		t.Fatal(err)
	}
	wav, err := os.ReadFile(filepath.Join(dir, "checks", "tone-16k.wav"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(checks), `"checks/tone-16k.wav"`) {
		t.Fatal("the skeleton's checks no longer name checks/tone-16k.wav")
	}
	writeMember(t, dir, "validation.json", []byte(strings.Replace(string(checks), `"checks/tone-16k.wav"`, `"checks/tone-16k."`, 1)))
	writeAsSpelled(t, dir, "checks/tone-16k.", wav)
	rule := badSpellings[2].rule
	code, told := packTold(t, dir, nil)
	if code == 0 {
		t.Fatal("the engine's repack with a recording at checks/tone-16k.: exit 0")
	}
	if !strings.Contains(told, rule) {
		t.Fatalf("the engine's repack: exit %d without the grammar's refusal (%s); told: %s", code, rule, told)
	}
	t.Logf("exit %d: %s", code, strings.TrimSpace(told))
	before.sameAs(t, snapshotPack(t, stageDir(dir, ecfg), bundlePath(dir, ecfg)))
}
