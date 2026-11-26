package main

import (
	"path"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-plugin-sdk/pkg/aiiospkg"
)

// roleFixture is the role a test gives members it stages by hand.
const roleFixture memberRole = "test fixture"

// rootWith stages files as fixtures, so a test starts from members the
// way the packer holds them.
func rootWith(t *testing.T, files map[string][]byte) *installRoot {
	t.Helper()
	root := newInstallRoot()
	for rel, b := range files {
		if err := root.stage(rel, roleFixture, b); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// ONE PATH, ONE ROLE, ONE SPELLING, ONE CONTENT. The same member staged
// twice for its role is one member; another role, another spelling of the
// path (cleaned or in another case), a directory spelled in another case,
// a member where a directory is, a name outside ASCII, or other bytes are
// refused; and a key in files with no role is caught by complete.
func TestTheInstallRootHoldsOneMemberPerPath(t *testing.T) {
	root := newInstallRoot()
	if err := root.stage("checks/tail.wav", roleRecording, []byte("pcm")); err != nil {
		t.Fatal(err)
	}
	if err := root.stage("checks/tail.wav", roleRecording, []byte("pcm")); err != nil {
		t.Fatalf("the same recording staged twice is one member: %v", err)
	}
	for _, row := range []struct {
		name, rel string
		role      memberRole
		b         string
		want      string
	}{
		{"another role", "checks/tail.wav", roleSchema, "pcm", "one path carries one role"},
		{"another spelling", "./checks/tail.wav", roleRecording, "pcm", `component "." is forbidden`},
		{"another case", "checks/Tail.wav", roleRecording, "pcm", "compared without case"},
		{"another case and another role", "CHECKS/TAIL.WAV", roleSchema, "{}", "one path carries one role"},
		{"a directory spelled in another case", "Checks/other.wav", roleRecording, "pcm", "one directory has one spelling"},
		{"a member at a directory's path", "checks", roleSchema, "{}", "a path is a member or a directory"},
		{"a directory at a member's path", "checks/tail.wav/inner.json", roleSchema, "{}", "a path is a member or a directory"},
		{"a component ending in a dot", "checks/tail.", roleRecording, "pcm", `component "tail." ends in a dot`},
		{"a Windows device name", "checks/nul.wav", roleRecording, "pcm", `component "nul.wav" has a Windows device-name stem`},
		{"a character outside the grammar", "checks/tail wav", roleRecording, "pcm", "may use only [A-Za-z0-9._+-]"},
		{"a name outside ASCII", "checks/t\u00e4il.wav", roleRecording, "pcm", "outside ASCII"},
		{"a name folding onto an ASCII one", "checks/tai\u212a.wav", roleRecording, "pcm", "outside ASCII"},
		{"other bytes", "checks/tail.wav", roleRecording, "other", "with different bytes"},
	} {
		if err := root.stage(row.rel, row.role, []byte(row.b)); err == nil || !strings.Contains(err.Error(), row.want) {
			t.Errorf("%s: want a refusal saying %q, got %v", row.name, row.want, err)
		}
	}
	if got := len(root.files); got != 1 {
		t.Fatalf("refused stages left members behind: %d members", got)
	}
	// The key alone: Unicode simple folding, so names equal under
	// strings.EqualFold share one (the Kelvin sign folds onto k).
	for _, pair := range [][2]string{{"Schemas/A.json", "schemas/a.json"}, {"./x/../K.json", "k.json"}, {"\u212a.json", "k.json"}} {
		if !strings.EqualFold(path.Clean(pair[0]), path.Clean(pair[1])) || memberKey(pair[0]) != memberKey(pair[1]) {
			t.Errorf("memberKey(%q) = %q, memberKey(%q) = %q; want one key", pair[0], memberKey(pair[0]), pair[1], memberKey(pair[1]))
		}
	}
	if memberKey("schemas/a.json") == memberKey("schemas/b.json") {
		t.Error("distinct names share a key")
	}
	if err := root.complete(); err != nil {
		t.Fatalf("every member was staged: %v", err)
	}
	root.files["LICENSE"] = []byte("written around stage")
	if err := root.complete(); err == nil || !strings.Contains(err.Error(), "without a role") {
		t.Fatalf("a member written without a role: want a refusal, got %v", err)
	}
}

// A SESSION CHECK'S RECORDING CANNOT TAKE A PATH ANOTHER ROLE HOLDS, and
// two checks may share one recording. The member at the path is a valid
// recording either way; only the role decides.
func TestARecordingTakesNoPathAnotherRoleHolds(t *testing.T) {
	cfg := &aiiospkg.AuthorConfig{ID: "org.example.voice", Version: "0.1.0", PluginFamily: "voice_interface",
		Interface: aiiospkg.AuthorInterface{ID: aiiospkg.SessionInterfaceID, Version: 1},
		Variants:  []aiiospkg.AuthorVariant{{VariantID: "macos-native", ExecutionRuntime: "native_t3_component"}}, ValidationFile: "validation.json"}
	hears := func(name string) string {
		return `{"name":"` + name + `","sets":["*"],"lane":"session","input":{"audio":"checks/tail.wav"},"expect":{"events":{"order":["session_ready","input_finished"],"transcript_contains":["tail"]}},"within_ms":5000}`
	}
	wav := sessionWAV(16000, 8000, 16)
	for _, row := range []struct {
		name   string
		checks string
		before memberRole // "" stages nothing first
		want   string
	}{
		{"two checks sharing one recording", hears("hears it") + "," + hears("hears it again"), "", ""},
		{"a recording at a schema's path", hears("hears it"), roleSchema, "one path carries one role"},
	} {
		t.Run(row.name, func(t *testing.T) {
			dir := t.TempDir()
			writeMember(t, dir, "validation.json", []byte(`{"checks":[`+row.checks+`]}`))
			writeMember(t, dir, "checks/tail.wav", wav)
			root := newInstallRoot()
			if row.before != "" {
				if err := root.stage("checks/tail.wav", row.before, wav); err != nil {
					t.Fatal(err)
				}
			}
			_, err := packValidation(dir, cfg, root, []byte(`[]`))
			switch {
			case row.want == "" && err != nil:
				t.Fatalf("want it packed: %v", err)
			case row.want != "" && (err == nil || !strings.Contains(err.Error(), row.want)):
				t.Fatalf("want a refusal saying %q, got %v", row.want, err)
			}
			if h, ok := root.heldAt("checks/tail.wav"); row.want == "" && (!ok || h.role != roleRecording) {
				t.Fatalf("the recording must be staged once, as a recording: %+v %v", h, ok)
			}
		})
	}
}
