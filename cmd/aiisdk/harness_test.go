package main

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/aiii-dot-id/aii-plugin-sdk/pkg/aiiospkg"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func decodeReplyObject(t *testing.T, raw json.RawMessage) map[string]json.RawMessage {
	t.Helper()
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("not a JSON object: %s", raw)
	}
	return m
}

// The stand-in host answers in the broker's vocabulary: an ungranted
// call is the audited denial, a granted kv round-trip carries the
// broker's result fields, and every success says in its receipt that no
// host authored it.
func TestHarnessAnswersInTheBrokersVocabulary(t *testing.T) {
	put := json.RawMessage(`{"operation":"kv.put","target":{"key":"greeting"},"arguments":{"value":"hello"}}`)
	get := json.RawMessage(`{"operation":"kv.get","target":{"key":"greeting"}}`)

	bare, err := newHarness2(nil)
	if err != nil {
		t.Fatal(err)
	}
	if res, errObj := bare.answer("invoke.call", put); res != nil || !strings.Contains(string(errObj), `"reasonCode":"POLICY_DENY"`) {
		t.Fatalf("ungranted kv must be the audited denial, got %s / %s", res, errObj)
	}
	if _, errObj := bare.answer("observe.subscribe", nil); !strings.Contains(string(errObj), "POLICY_DENY") {
		t.Fatalf("a surface the harness has none of is denied, got %s", errObj)
	}

	granted, err := newHarness2([]string{"kv"})
	if err != nil {
		t.Fatal(err)
	}
	res, errObj := granted.answer("invoke.call", put)
	if errObj != nil {
		t.Fatalf("granted kv.put must succeed, got %s", errObj)
	}
	m := decodeReplyObject(t, res)
	if string(m["status"]) != `"succeeded"` || !strings.Contains(string(m["operation_result"]), `"stored":true`) {
		t.Fatalf("kv.put result must carry the broker's fields, got %s", res)
	}
	if !strings.Contains(string(m["external_receipt"]), `"host_authored":false`) {
		t.Fatalf("a harness receipt must say no host authored it, got %s", m["external_receipt"])
	}
	res, _ = granted.answer("invoke.call", get)
	if !strings.Contains(string(res), `"value":"hello"`) {
		t.Fatalf("kv.get must return the stored value, got %s", res)
	}
	res, _ = granted.answer("invoke.call", json.RawMessage(`{"operation":"kv.get","target":{"key":"absent"}}`))
	if !strings.Contains(string(res), `"KV_NOT_FOUND"`) || !strings.Contains(string(res), `"status":"failed"`) {
		t.Fatalf("a missing key is the broker's failed result, got %s", res)
	}
	if len(granted.observations) < 3 || !strings.Contains(granted.observations[0], "temporary") {
		t.Fatalf("every answer is observed, and storage is said to be temporary: %v", granted.observations)
	}
}

// A grant the harness does not know is refused by name, never read as a
// grant of nothing.
func TestHarnessRefusesAnUnknownGrant(t *testing.T) {
	if _, err := newHarness2([]string{"kv", "files"}); err == nil || !strings.Contains(err.Error(), `"files"`) {
		t.Fatalf("an unknown grant must be refused by name, got %v", err)
	}
	for _, bad := range []string{"net.outbound:", "net.outbound::443", "net.outbound:h:99999"} {
		if _, err := newHarness2([]string{bad}); err == nil {
			t.Fatalf("%q must be refused", bad)
		}
	}
}

// Network is granted by host scope, in the broker's grammar, and a
// granted fetch is performed and reported with the broker's fields.
func TestHarnessNetworkByScope(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/missing" {
			w.WriteHeader(404)
		}
		fmt.Fprint(w, `{"weather":"aurora"}`)
	}))
	defer ts.Close()
	u, _ := url.Parse(ts.URL)
	call := func(path string) json.RawMessage {
		return json.RawMessage(`{"operation":"http.get","target":{"url":"` + ts.URL + path + `"},"arguments":{}}`)
	}
	ungranted, _ := newHarness2([]string{"net.outbound:elsewhere.example.test:443"})
	if res, errObj := ungranted.answer("invoke.call", call("/x")); res != nil || !strings.Contains(string(errObj), "POLICY_DENY") {
		t.Fatalf("a host outside the granted scopes is denied, got %s / %s", res, errObj)
	}
	granted, _ := newHarness2([]string{"net.outbound:" + u.Hostname() + ":*"})
	res, errObj := granted.answer("invoke.call", call("/x"))
	if errObj != nil || !strings.Contains(string(res), `"http_status":200`) || !strings.Contains(string(res), `"weather":"aurora"`) {
		t.Fatalf("a granted fetch is performed and reported, got %s / %s", res, errObj)
	}
	res, _ = granted.answer("invoke.call", call("/missing"))
	if !strings.Contains(string(res), `"NET_REMOTE_OUTCOME_FAILED"`) || !strings.Contains(string(res), `"http_status":404`) {
		t.Fatalf("a remote failure is performed-but-failed with the evidence, got %s", res)
	}
	exact, _ := newHarness2([]string{"net.outbound:" + u.Hostname() + ":" + u.Port()})
	if _, errObj := exact.answer("invoke.call", call("/x")); errObj != nil {
		t.Fatalf("an exact host:port scope must admit its port, got %s", errObj)
	}
}

// kv.list enumerates the harness store under a prefix, and the
// embeddings stand-in is deterministic, normalized, and refused without
// its grant.
func TestHarnessListsKeysAndEmbedsDeterministically(t *testing.T) {
	h, _ := newHarness2([]string{"kv", "embeddings"})
	h.callPolicy = &packageCallPolicy{tier: "T1", surface: []string{kvCapability, embeddingsCapability}}
	for _, k := range []string{"m:2", "m:1", "x:1"} {
		h.answer("invoke.call", json.RawMessage(`{"operation":"kv.put","target":{"key":"`+k+`"},"arguments":{"value":"v"}}`))
	}
	res, errObj := h.answer("invoke.call", json.RawMessage(`{"operation":"kv.list","target":{"prefix":"m:"}}`))
	if errObj != nil || !strings.Contains(string(res), `"keys":["m:1","m:2"]`) {
		t.Fatalf("kv.list must list the prefixed keys sorted, got %s / %s", res, errObj)
	}
	res, errObj = h.answer("invoke.call", json.RawMessage(`{"operation":"embeddings.create","arguments":{"input":["Hello world","hello WORLD","other"]}}`))
	if errObj != nil || !strings.Contains(string(res), `"dimensions":32`) {
		t.Fatalf("embeddings must answer with 32 dimensions, got %s / %s", res, errObj)
	}
	var m map[string]json.RawMessage
	_ = json.Unmarshal(res, &m)
	var or struct {
		Vectors [][]float32 `json:"vectors"`
	}
	_ = json.Unmarshal(m["operation_result"], &or)
	if len(or.Vectors) != 3 || fmt.Sprint(or.Vectors[0]) != fmt.Sprint(or.Vectors[1]) || fmt.Sprint(or.Vectors[0]) == fmt.Sprint(or.Vectors[2]) {
		t.Fatalf("the stand-in is deterministic and case-insensitive by word: %v", or.Vectors)
	}
	var norm float64
	for _, x := range or.Vectors[0] {
		norm += float64(x * x)
	}
	if norm < 0.99 || norm > 1.01 {
		t.Fatalf("vectors are unit length, got %v", norm)
	}
	bare, _ := newHarness2([]string{"kv"})
	bare.callPolicy = &packageCallPolicy{tier: "T1", surface: []string{kvCapability, embeddingsCapability}}
	if _, errObj := bare.answer("invoke.call", json.RawMessage(`{"operation":"embeddings.create","arguments":{"input":["x"]}}`)); !strings.Contains(string(errObj), "POLICY_DENY") {
		t.Fatalf("ungranted embeddings must be denied, got %s", errObj)
	}
}

// newHarness2 is the two-argument form the tests above use: no settings.
func newHarness2(grants []string) (*harness, error) { return newHarness(grants, nil, nil) }

// settings.get: declared defaults, the run's -setting values typed
// by the declaration, and a case's own settings over both; a key the
// plugin does not declare is refused by name, and so is a value outside
// its declaration.
func TestHarnessAnswersSettingsFromTheDeclaration(t *testing.T) {
	min, max := 1.0, 20.0
	decls := []aiiospkg.SettingDecl{
		{Key: "recall_limit", Type: "number", Title: "Recall limit", Default: 3.0, Minimum: &min, Maximum: &max},
		{Key: "verbose", Type: "boolean", Title: "Verbose"},
		{Key: "api_key", Type: "secret", Title: "API key"},
	}
	if _, err := newHarness(nil, decls, []string{"colour=blue"}); err == nil || !strings.Contains(err.Error(), "declares no setting") {
		t.Fatalf("an undeclared -setting is refused by name: %v", err)
	}
	if _, err := newHarness(nil, decls, []string{"recall_limit=99"}); err == nil || !strings.Contains(err.Error(), "above the maximum") {
		t.Fatalf("a -setting outside its declaration is refused: %v", err)
	}
	if _, err := newHarness(nil, decls, []string{"verbose=maybe"}); err == nil {
		t.Fatal("a boolean -setting must be true or false")
	}
	h, err := newHarness(nil, decls, []string{"recall_limit=7", "verbose=true", "api_key=acme"})
	if err != nil {
		t.Fatal(err)
	}
	ask := func() string {
		res, deny := h.answer("invoke.call", json.RawMessage(`{"operation":"settings.get"}`))
		if deny != nil {
			t.Fatalf("settings.get denied: %s", deny)
		}
		return string(res)
	}
	if out := ask(); !strings.Contains(out, `"values":{"api_key":"acme","recall_limit":7,"verbose":true}`) {
		t.Fatalf("the run's values, typed: %s", out)
	}
	h.caseSettings = map[string]interface{}{"recall_limit": 1.0}
	if out := ask(); !strings.Contains(out, `"recall_limit":1`) {
		t.Fatalf("a case's settings override the run's: %s", out)
	}
	h.caseSettings = nil
	if _, err := caseSettingValues(decls, map[string]json.RawMessage{"colour": json.RawMessage(`"blue"`)}); err == nil {
		t.Fatal("a case naming an undeclared setting fails")
	}
	vals, err := caseSettingValues(decls, map[string]json.RawMessage{"recall_limit": json.RawMessage(`2`), "verbose": json.RawMessage(`null`)})
	if err != nil || vals["recall_limit"] != 2.0 || len(vals) != 1 {
		t.Fatalf("case values typed, null dropped: %v %v", vals, err)
	}
	bare, _ := newHarness(nil, nil, nil)
	if res, _ := bare.answer("invoke.call", json.RawMessage(`{"operation":"settings.get"}`)); !strings.Contains(string(res), `"values":{}`) {
		t.Fatalf("no declaration reads as an empty object: %s", res)
	}
}

// The harness speaks the verbs and streams as the host does: a
// body with its type reaches a real server with the call's headers, a
// mutation's redirect is reported unless asked, a stream comes back as
// numbered chunks then done, a close ends it, and a body on a read is
// refused.
func TestHarnessAnswersVerbsAndStreams(t *testing.T) {
	var seen struct{ method, body, ctype, accept string }
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		seen.method, seen.body, seen.ctype, seen.accept = r.Method, string(b), r.Header.Get("Content-Type"), r.Header.Get("Accept")
		switch r.URL.Path {
		case "/moved":
			http.Redirect(w, r, "/final", http.StatusFound)
		case "/stream":
			f := w.(http.Flusher)
			for i := 1; i <= 3; i++ {
				fmt.Fprintf(w, "chunk %d;", i)
				f.Flush()
				time.Sleep(10 * time.Millisecond)
			}
		default:
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"ok":true}`)
		}
	}))
	defer ts.Close()
	u, _ := url.Parse(ts.URL)
	h, err := newHarness([]string{"net.outbound:" + u.Host}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	call := func(params string) (string, string) {
		res, deny := h.answer("invoke.call", json.RawMessage(params))
		return string(res), string(deny)
	}
	res, deny := call(fmt.Sprintf(`{"operation":"http.post","target":{"url":%q},"arguments":{"body":"{\"title\":\"x\"}","content_type":"application/json","headers":{"Accept":"application/vnd.github+json"}}}`, ts.URL+"/issues"))
	if deny != "" || !strings.Contains(res, `"http_status":200`) || seen.method != "POST" || seen.body != `{"title":"x"}` || seen.ctype != "application/json" || seen.accept != "application/vnd.github+json" {
		t.Fatalf("post: %s %s seen %+v", res, deny, seen)
	}
	res, _ = call(fmt.Sprintf(`{"operation":"http.delete","target":{"url":%q}}`, ts.URL+"/issues/1"))
	if seen.method != "DELETE" || !strings.Contains(res, `"http_status":200`) {
		t.Fatalf("delete: %s", res)
	}
	res, _ = call(fmt.Sprintf(`{"operation":"http.post","target":{"url":%q},"arguments":{"body":"x","content_type":"text/plain"}}`, ts.URL+"/moved"))
	if !strings.Contains(res, `"http_status":302`) || !strings.Contains(res, `"location":"/final"`) {
		t.Fatalf("a mutation's redirect is reported: %s", res)
	}
	res, _ = call(fmt.Sprintf(`{"operation":"http.post","target":{"url":%q},"arguments":{"body":"x","content_type":"text/plain","follow_redirects":true}}`, ts.URL+"/moved"))
	if !strings.Contains(res, `"http_status":200`) {
		t.Fatalf("asked, it follows: %s", res)
	}
	res, _ = call(fmt.Sprintf(`{"operation":"http.get","target":{"url":%q},"arguments":{"body":"x","content_type":"text/plain"}}`, ts.URL))
	if !strings.Contains(res, "NET_UNKNOWN_ARGUMENT") {
		t.Fatalf("a body on a read is refused: %s", res)
	}
	res, _ = call(fmt.Sprintf(`{"operation":"http.get","target":{"url":%q},"arguments":{"stream":true}}`, ts.URL+"/stream"))
	var head struct {
		OperationResult struct {
			StreamID string `json:"stream_id"`
			Status   int    `json:"http_status"`
		} `json:"operation_result"`
	}
	_ = json.Unmarshal([]byte(res), &head)
	if head.OperationResult.StreamID == "" || head.OperationResult.Status != 200 {
		t.Fatalf("stream head: %s", res)
	}
	var text string
	var seqs []int
	for i := 0; i < 10; i++ {
		res, deny = call(fmt.Sprintf(`{"operation":"http.read","target":{"stream_id":%q}}`, head.OperationResult.StreamID))
		if deny != "" {
			t.Fatalf("read denied: %s", deny)
		}
		var chunk struct {
			OperationResult struct {
				Seq     int    `json:"seq"`
				DataB64 string `json:"data_b64"`
				Done    bool   `json:"done"`
				Bytes   int    `json:"bytes"`
			} `json:"operation_result"`
		}
		_ = json.Unmarshal([]byte(res), &chunk)
		data, _ := base64.StdEncoding.DecodeString(chunk.OperationResult.DataB64)
		text += string(data)
		if chunk.OperationResult.Bytes > 0 {
			seqs = append(seqs, chunk.OperationResult.Seq)
		}
		if chunk.OperationResult.Done {
			break
		}
	}
	if text != "chunk 1;chunk 2;chunk 3;" {
		t.Fatalf("chunks reassemble: %q", text)
	}
	for i, s := range seqs {
		if s != i+1 {
			t.Fatalf("numbered in order: %v", seqs)
		}
	}
	if _, deny = call(fmt.Sprintf(`{"operation":"http.read","target":{"stream_id":%q}}`, head.OperationResult.StreamID)); !strings.Contains(deny, "no open stream") {
		t.Fatalf("a finished stream is gone: %s", deny)
	}
	res, _ = call(fmt.Sprintf(`{"operation":"http.get","target":{"url":%q},"arguments":{"stream":true}}`, ts.URL+"/stream"))
	_ = json.Unmarshal([]byte(res), &head)
	res, _ = call(fmt.Sprintf(`{"operation":"http.close","target":{"stream_id":%q}}`, head.OperationResult.StreamID))
	if !strings.Contains(res, `"closed":true`) {
		t.Fatalf("close: %s", res)
	}
}

// Files in the harness: the private root is a temporary directory with
// no grant; -grant files=<dir> stands for the identity's sandbox — a path
// relative to <dir> or absolute inside it, echoed as given, a symlink
// judged where it leads, nothing outside; the private root keeps the
// host's discipline — traversal refused, a symlink refused rather than
// followed, nothing executable.
func TestHarnessAnswersFilesUnderTheHostsRules(t *testing.T) {
	docs := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(docs, "notes.md"), []byte("# notes\nhello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "secret"), []byte("s"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "secret"), filepath.Join(docs, "link")); err != nil {
		t.Skipf("no symlinks here: %v", err)
	}
	if bare, _ := newHarness(nil, nil, nil); bare != nil {
		if _, deny := bare.answer("invoke.call", json.RawMessage(`{"operation":"fs.read","target":{"root":"sandbox","path":"notes.md"}}`)); !strings.Contains(string(deny), "-grant files=") {
			t.Fatalf("without the grant the sandbox is refused, naming it: %s", deny)
		}
	}
	h, err := newHarness([]string{"files=" + docs}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer h.closeFiles()
	call := func(params string) (string, string) {
		res, deny := h.answer("invoke.call", json.RawMessage(params))
		return string(res), string(deny)
	}
	for _, path := range []string{"notes.md", filepath.ToSlash(filepath.Join(docs, "notes.md"))} {
		res, deny := call(`{"operation":"fs.read","target":{"root":"sandbox","path":"` + path + `"}}`)
		if deny != "" || !strings.Contains(res, base64.StdEncoding.EncodeToString([]byte("# notes\nhello"))) || !strings.Contains(res, `"path":"`+path+`"`) {
			t.Fatalf("read %s in the sandbox, echoed as given: %s %s", path, res, deny)
		}
	}
	for _, path := range []string{"link", "../secret", filepath.ToSlash(filepath.Join(outside, "secret"))} {
		if _, deny := call(`{"operation":"fs.read","target":{"root":"sandbox","path":"` + path + `"}}`); !strings.Contains(deny, "FS_OUTSIDE_SANDBOX") {
			t.Fatalf("%s leads outside the sandbox: %s", path, deny)
		}
	}
	if _, deny := call(`{"operation":"fs.read","target":{"root":"private","path":"../secret"}}`); !strings.Contains(deny, "FS_PATH_INVALID") {
		t.Fatalf("traversal in the private root: %s", deny)
	}
	if _, deny := call(`{"operation":"fs.read","target":{"root":"docs","path":"x"}}`); !strings.Contains(deny, "OPERATION_TARGET_INVALID") {
		t.Fatalf("a root that is neither is refused: %s", deny)
	}
	res, deny := call(`{"operation":"fs.write","target":{"root":"sandbox","path":"w.txt"},"arguments":{"data":"w"}}`)
	if deny != "" || !strings.Contains(res, `"bytes":1`) {
		t.Fatalf("the sandbox takes a write: %s %s", res, deny)
	}
	res, _ = call(`{"operation":"fs.delete","target":{"root":"sandbox","path":"w.txt"}}`)
	if !strings.Contains(res, `"deleted":true`) {
		t.Fatalf("delete: %s", res)
	}
	res, deny = call(`{"operation":"fs.write","target":{"root":"private","path":"a/b.txt"},"arguments":{"data":"one"}}`)
	if deny != "" || !strings.Contains(res, `"bytes":3`) {
		t.Fatalf("private write: %s %s", res, deny)
	}
	if h.privateDir == "" {
		t.Fatal("the private directory exists for the run")
	}
	if runtime.GOOS != "windows" {
		if fi, err := os.Stat(filepath.Join(h.privateDir, "a", "b.txt")); err != nil || fi.Mode().Perm()&0o111 != 0 {
			t.Fatalf("never executable: %v %v", fi, err)
		}
	}
	res, _ = call(`{"operation":"fs.write","target":{"root":"private","path":"a/b.txt"},"arguments":{"data":" two","append":true}}`)
	if !strings.Contains(res, `"size":7`) {
		t.Fatalf("append: %s", res)
	}
	res, _ = call(`{"operation":"fs.list","target":{"root":"private","path":"a"}}`)
	if !strings.Contains(res, `"name":"b.txt"`) {
		t.Fatalf("list: %s", res)
	}
	private := h.privateDir
	h.closeFiles()
	if _, err := os.Stat(private); !os.IsNotExist(err) {
		t.Fatal("the private directory dies with the run")
	}
}

// tools.publish in the harness: granted by -grant tools, held to
// the name grammar and the effect classes, withdrawn by name.
func TestHarnessAnswersToolPublication(t *testing.T) {
	h, _ := newHarness(nil, nil, nil)
	h.pluginID = "com.example.mcp"
	if _, deny := h.answer("invoke.call", json.RawMessage(`{"operation":"tools.publish","arguments":{"name":"server.list","summary":"s","effects":"read.external","capabilities":[]}}`)); !strings.Contains(string(deny), "-grant tools") {
		t.Fatalf("without the grant: %s", deny)
	}
	h, _ = newHarness([]string{"tools"}, nil, nil)
	h.pluginID = "com.example.mcp"
	res, deny := h.answer("invoke.call", json.RawMessage(`{"operation":"tools.publish","arguments":{"name":"server.list","summary":"s","effects":"read.external","capabilities":[]}}`))
	if len(deny) != 0 || !strings.Contains(string(res), `"tool":"pl_com_example_mcp_dyn_server_list"`) {
		t.Fatalf("published: %s %s", res, deny)
	}
	if res, _ := h.answer("invoke.call", json.RawMessage(`{"operation":"tools.publish","arguments":{"name":"Server List","summary":"s","effects":"read.external"}}`)); !strings.Contains(string(res), "OPERATION_ARGUMENT_INVALID") {
		t.Fatalf("a bad name: %s", res)
	}
	if res, _ := h.answer("invoke.call", json.RawMessage(`{"operation":"tools.withdraw","target":{"name":"server.list"}}`)); !strings.Contains(string(res), `"withdrawn":true`) {
		t.Fatalf("withdraw: %s", res)
	}
	if res, _ := h.answer("invoke.call", json.RawMessage(`{"operation":"tools.withdraw","target":{"name":"server.list"}}`)); !strings.Contains(string(res), "OPERATION_TARGET_INVALID") {
		t.Fatalf("withdrawing twice: %s", res)
	}
}

// fs.publish in the harness holds the host's contract: whole or
// nothing, the digest as the generation, staged content moved under its
// declared digest, the prior file untouched by any refusal.
func TestHarnessPublishesWholeOrNothing(t *testing.T) {
	h, err := newHarness(nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer h.closeFiles()
	call := func(op, path, args string) (string, string) {
		res, deny := h.answer("invoke.call", json.RawMessage(`{"operation":"`+op+`","target":{"root":"private","path":"`+path+`"},"arguments":`+args+`}`))
		return string(res), string(deny)
	}
	res, deny := call("fs.publish", "snap.json", `{"data":"one","expected_absent":true}`)
	if deny != "" || !strings.Contains(res, `"status":"succeeded"`) || !strings.Contains(res, `"replaced":false`) {
		t.Fatalf("first publication: %s %s", res, deny)
	}
	var first struct {
		OperationResult struct {
			SHA256 string `json:"sha256"`
		} `json:"operation_result"`
	}
	_ = json.Unmarshal([]byte(res), &first)
	res, _ = call("fs.read", "snap.json", `{}`)
	if !strings.Contains(res, `"sha256":"`+first.OperationResult.SHA256+`"`) {
		t.Fatalf("a whole read carries the digest: %s", res)
	}
	res, _ = call("fs.publish", "snap.json", `{"data":"two","expected_sha256":"`+first.OperationResult.SHA256+`"}`)
	if !strings.Contains(res, `"replaced":true`) {
		t.Fatalf("compare-and-replace: %s", res)
	}
	res, _ = call("fs.publish", "snap.json", `{"data":"stale","expected_sha256":"`+first.OperationResult.SHA256+`"}`)
	if !strings.Contains(res, "FS_GENERATION_MISMATCH") {
		t.Fatalf("a stale expectation is refused: %s", res)
	}
	if got, _ := os.ReadFile(filepath.Join(h.privateDir, "snap.json")); string(got) != "two" {
		t.Fatalf("a refusal leaves the file: %q", got)
	}
	call("fs.write", ".staging/snap.json", `{"data":"thr","append":true}`)
	call("fs.write", ".staging/snap.json", `{"data":"ee","append":true}`)
	sum := sha256.Sum256([]byte("three"))
	res, _ = call("fs.publish", "snap.json", `{"from":".staging/snap.json","sha256":"`+hex.EncodeToString(sum[:])+`"}`)
	if !strings.Contains(res, `"status":"succeeded"`) {
		t.Fatalf("staged publication: %s", res)
	}
	if got, _ := os.ReadFile(filepath.Join(h.privateDir, "snap.json")); string(got) != "three" {
		t.Fatalf("the staged bytes took the name: %q", got)
	}
	if _, err := os.Stat(filepath.Join(h.privateDir, ".staging", "snap.json")); !os.IsNotExist(err) {
		t.Fatal("the staged file was moved")
	}
	res, _ = call("fs.publish", "snap.json", `{"from":".staging/snap.json","sha256":"`+hex.EncodeToString(sum[:])+`"}`)
	if !strings.Contains(res, "FS_NOT_FOUND") {
		t.Fatalf("no staged file: %s", res)
	}
}

// The operator's own network: a local grant names a device by
// address, range or name; a public address is refused at parse; the
// harness admits exactly what was named.
func TestHarnessLocalNetworkByScope(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"state":"on"}`)
	}))
	defer ts.Close()
	u, _ := url.Parse(ts.URL)
	call := json.RawMessage(`{"operation":"http.get","target":{"url":"` + ts.URL + `/api"},"arguments":{}}`)
	for _, bad := range []string{"net.local:8.8.8.8:53", "net.local:1.0.0.0/8", "net.local:169.254.169.254", "net.local:", "net.local:dev.local:70000"} {
		if _, err := newHarness2([]string{bad}); err == nil {
			t.Fatalf("%q must be refused: not a device on the local network", bad)
		}
	}
	for _, grant := range []string{"net.local:" + u.Hostname() + ":" + u.Port(), "net.local:127.0.0.0/8:*", "net.local:" + u.Hostname()} {
		h, err := newHarness2([]string{grant})
		if err != nil {
			t.Fatalf("%q: %v", grant, err)
		}
		if res, errObj := h.answer("invoke.call", call); errObj != nil || !strings.Contains(string(res), `"state":"on"`) {
			t.Fatalf("%q admits the device, got %s / %s", grant, res, errObj)
		}
	}
	other, _ := newHarness2([]string{"net.local:" + u.Hostname() + ":1"})
	if res, errObj := other.answer("invoke.call", call); res != nil || !strings.Contains(string(errObj), "net.local:") {
		t.Fatalf("another port is denied and the denial names the local grant, got %s / %s", res, errObj)
	}
}

// fs.list in the harness pages as the host does: `after` names the last entry of the page before,
// the pages together are every entry once, and an argument it does not know is refused.
func TestHarnessListsADirectoryOfAnySizeByPages(t *testing.T) {
	h, _ := newHarness(nil, nil, nil)
	h.pluginID = "com.example.pages"
	call := func(params string) (string, string) {
		res, deny := h.answer("invoke.call", json.RawMessage(params))
		return string(res), string(deny)
	}
	if _, deny := call(`{"operation":"fs.write","target":{"root":"private","path":"big/seed"},"arguments":{"data":"x"}}`); deny != "" {
		t.Fatal(deny)
	}
	defer h.closeFiles()
	for i := range 1100 {
		if err := os.WriteFile(filepath.Join(h.privateDir, "big", fmt.Sprintf("f%05d", i)), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	seen, after := 0, ""
	for page := 0; page < 4; page++ {
		args := ""
		if after != "" {
			args = fmt.Sprintf(`,"arguments":{"after":%q}`, after)
		}
		res, deny := call(`{"operation":"fs.list","target":{"root":"private","path":"big"}` + args + `}`)
		if deny != "" {
			t.Fatal(deny)
		}
		var r struct {
			OperationResult struct {
				Entries []struct {
					Name string `json:"name"`
				} `json:"entries"`
				Truncated bool `json:"truncated"`
			} `json:"operation_result"`
		}
		if err := json.Unmarshal([]byte(res), &r); err != nil {
			t.Fatal(err)
		}
		es := r.OperationResult.Entries
		if after != "" && len(es) > 0 && es[0].Name <= after {
			t.Fatalf("page %d starts at %q, not after %q", page, es[0].Name, after)
		}
		seen += len(es)
		if !r.OperationResult.Truncated {
			break
		}
		after = es[len(es)-1].Name
	}
	if seen != 1101 {
		t.Fatalf("%d of 1101 entries over the pages", seen)
	}
	if res, _ := call(`{"operation":"fs.list","target":{"root":"private","path":"big"},"arguments":{"offset":3}}`); !strings.Contains(res, "NET_UNKNOWN_ARGUMENT") {
		t.Fatalf("an unknown argument is refused by name: %s", res)
	}
}

// An fs.list argument the harness will not take is refused as the host's broker refuses it: an
// execution result whose status is denied, with the host's reason, and never failed. A plugin
// that tells the two apart must meet the same answer here as on the host (aii-os
// internal/broker/files.go, fsList). The first cut answered "failed", and its test read only the
// reason (found by review, SDK-S1, 2026-11-10). An after that is null is one of them: decoded
// into a string it changed nothing and raised no error, so the first page came back as if it
// had been asked for (found by review, A12-C1, 2026-11-10).
func TestHarnessRefusesAListingArgumentAsTheHostDoes(t *testing.T) {
	h, _ := newHarness(nil, nil, nil)
	h.pluginID = "com.example.refusals"
	call := func(params string) (string, string) {
		res, deny := h.answer("invoke.call", json.RawMessage(params))
		return string(res), string(deny)
	}
	if _, deny := call(`{"operation":"fs.write","target":{"root":"private","path":"d/a"},"arguments":{"data":"x"}}`); deny != "" {
		t.Fatal(deny)
	}
	defer h.closeFiles()
	type reply struct {
		Success     bool   `json:"success"`
		OK          bool   `json:"ok"`
		Status      string `json:"status"`
		Reason      string `json:"reason"`
		ReasonCode  string `json:"reasonCode"`
		ReasonSnake string `json:"reason_code"`
		Receipt     struct {
			HostAuthored *bool  `json:"host_authored"`
			Detail       string `json:"detail"`
		} `json:"external_receipt"`
		Result struct {
			Entries []struct {
				Name string `json:"name"`
			} `json:"entries"`
		} `json:"operation_result"`
	}
	list := func(t *testing.T, path, args string) reply {
		t.Helper()
		params := `{"operation":"fs.list","target":{"root":"private","path":"` + path + `"}`
		if args != "" {
			params += `,"arguments":` + args
		}
		res, deny := call(params + `}`)
		if deny != "" {
			t.Fatalf("an execution result was owed, not a capability denial: %s", deny)
		}
		var r reply
		if err := json.Unmarshal([]byte(res), &r); err != nil {
			t.Fatalf("%v: %s", err, res)
		}
		return r
	}
	for name, c := range map[string]struct{ args, reason string }{
		"unknown argument":   {`{"offset":3}`, "NET_UNKNOWN_ARGUMENT"},
		"after not a string": {`{"after":5}`, "OPERATION_ARGUMENT_INVALID"},
		"after null":         {`{"after":null}`, "OPERATION_ARGUMENT_INVALID"},
		"after a path":       {`{"after":"a/b"}`, "OPERATION_ARGUMENT_INVALID"},
		"after with a NUL":   {`{"after":"a\u0000b"}`, "OPERATION_ARGUMENT_INVALID"},
		"after too long":     {fmt.Sprintf(`{"after":%q}`, strings.Repeat("n", harnessPathBytes+1)), "OPERATION_ARGUMENT_INVALID"},
		"arguments a list":   {`["after"]`, "OPERATION_ARGUMENT_INVALID"},
	} {
		t.Run(name, func(t *testing.T) {
			r := list(t, "d", c.args)
			if r.Success || r.OK || r.Status != "denied" {
				t.Fatalf("status %q (success %v, ok %v): the host answers denied", r.Status, r.Success, r.OK)
			}
			if r.Reason != c.reason || r.ReasonCode != c.reason || r.ReasonSnake != c.reason {
				t.Fatalf("reason %q / %q / %q, want %q in all three", r.Reason, r.ReasonCode, r.ReasonSnake, c.reason)
			}
			if r.Receipt.HostAuthored == nil || *r.Receipt.HostAuthored || r.Receipt.Detail == "" {
				t.Fatalf("the refusal keeps the harness's own receipt and says why: %+v", r.Receipt)
			}
		})
	}
	// What is not an argument refusal keeps its own answer: a directory that is not there is a
	// read that failed, and a directory that is there still lists. No arguments, null arguments
	// and an empty after are each the first page, and a name is a continuation after it.
	if r := list(t, "absent", ""); r.Status != "failed" || r.Reason != "FS_NOT_FOUND" {
		t.Fatalf("a missing directory: status %q, reason %q", r.Status, r.Reason)
	}
	for _, args := range []string{"", "null", `{"after":""}`} {
		if r := list(t, "d", args); r.Status != "succeeded" || len(r.Result.Entries) != 1 || r.Result.Entries[0].Name != "a" {
			t.Fatalf("arguments %q are the first page: %+v", args, r)
		}
	}
	if r := list(t, "d", `{"after":"a"}`); r.Status != "succeeded" || len(r.Result.Entries) != 0 {
		t.Fatalf("after the last name the page is empty: %+v", r)
	}
}
