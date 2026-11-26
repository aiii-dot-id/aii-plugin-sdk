//go:build !wasm_unknown

package aiiosdk

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func sdk02Result(status int, fields string) []byte {
	state, reason := "succeeded", ""
	if status >= 400 {
		state, reason = "failed", `,"reasonCode":"NET_REMOTE_OUTCOME_FAILED"`
	}
	return []byte(fmt.Sprintf(`{"status":%q%s,"operation_result":{"http_status":%d,%s},"external_receipt":{"effect":"performed","id":"fixture","audit_persisted":true}}`, state, reason, status, fields))
}
func sdk02Bytes(kind string, b []byte) string {
	return fmt.Sprintf(`"result_encoding":"opaque-v1","data_kind":%q,"bytes":%d,"data_b64":%q`, kind, len(b), base64.StdEncoding.EncodeToString(b))
}

func TestExceptionalHTTPRequiresOneCallAndRecoversBytes(t *testing.T) {
	payload := []byte("{ \"n\" : 9007199254740993, \"n\":2 }")
	for _, status := range []int{200, 503} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			calls := 0
			withHost(t, func(params []byte) ([]byte, error) {
				calls++
				if format, _ := Object(params).String("accept_result_encoding"); format != "opaque-v1" || Object(params).Object("arguments").Has("accept_result_encoding") {
					t.Error("missing or misplaced encoding request")
				}
				return sdk02Result(status, sdk02Bytes("http_body", payload)), nil
			})
			got, err := HTTP.Post("https://fixture.invalid", nil)
			if status == 503 {
				oe, ok := AsOperationError(err)
				if !ok || oe.ReasonCode != "NET_REMOTE_OUTCOME_FAILED" {
					t.Fatal("lost remote failure", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			if calls != 1 || got.Status != status || got.Effect != "performed" || !bytes.Equal(got.OpaqueBody, payload) || Object(got.Body).Has("n") {
				t.Fatalf("wrong result: calls=%d http=%d effect=%q body=%q", calls, got.Status, got.Effect, got.Body)
			}
		})
	}
}

func TestExceptionalExistingKVIsExact(t *testing.T) {
	withHost(t, func(p []byte) ([]byte, error) {
		if f, _ := Object(p).String("accept_result_encoding"); f != "opaque-v1" {
			t.Error("missing opt-in")
		}
		return sdk02Result(200, sdk02Bytes("kv_value", []byte("a\x00b"))), nil
	})
	s, found, err := KV.Get("key")
	if err != nil || !found || s != "a\x00b" {
		t.Fatalf("got %q %v %v", s, found, err)
	}
}

func TestExceptionalReplyRejectsMalformedBytes(t *testing.T) {
	good := sdk02Bytes("http_body", []byte("f"))
	cases := map[string]string{
		"legacy collision": good + `,"body":"legacy"`, "KV field collision": good + `,"value":"legacy"`,
		"wrapped result for another operation": strings.Replace(good, "http_body", "kv_value", 1),
		"unknown format":                       strings.Replace(good, "opaque-v1", "opaque-v2", 1),
		"missing tag":                          `"data_b64":"Zg==","bytes":1,"data_kind":"http_body"`,
		"wrong count":                          strings.Replace(good, `"bytes":1`, `"bytes":0`, 1),
		"quoted count":                         strings.Replace(good, `"bytes":1`, `"bytes":"1"`, 1),
		"excess count":                         strings.Replace(good, `"bytes":1`, `"bytes":1048577`, 1),
		"noncanonical bits":                    strings.Replace(good, "Zg==", "Zh==", 1),
		"invalid base64":                       strings.Replace(good, "Zg==", "!!!!", 1),
	}
	for name, fields := range cases {
		t.Run(name, func(t *testing.T) {
			calls := 0
			withHost(t, func([]byte) ([]byte, error) { calls++; return sdk02Result(200, fields), nil })
			r, err := HTTP.Post("https://fixture.invalid", nil)
			if err == nil || len(r.Body) != 0 || r.Effect != "performed" || r.Status != 200 || calls != 1 {
				t.Fatalf("malformed answer: err=%v result=%+v calls=%d", err, r, calls)
			}
		})
	}
}

func TestLegacyHostAnswersOnceToOptedInKit(t *testing.T) {
	for _, tc := range []struct {
		name    string
		body    []byte
		wantErr bool
	}{
		{"ordinary", sdk02Result(200, `"body":{"x":1}`), false},
		{"unreadable", sdk02Result(200, `"body":{"x":9007199254740993}`), true},
		{"bad envelope", []byte(`{"status":"succeeded","status":"failed"}`), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := 0
			withHost(t, func([]byte) ([]byte, error) { n++; return tc.body, nil })
			r, err := HTTP.Post("https://fixture.invalid", nil)
			if n != 1 || (err != nil) != tc.wantErr {
				t.Fatal(n, err)
			}
			if !tc.wantErr && (r.Effect != "performed" || string(r.Body) != `{"x":1}`) {
				t.Fatal(r)
			}
		})
	}
}

func TestExceptionalHTTPBytesRemainExactForBinaryAndText(t *testing.T) {
	for _, b := range [][]byte{[]byte{0xff, 0x00, 'a'}, []byte("line\x00end"), []byte(""), []byte("{ \"v\": 9007199254740993 }")} {
		t.Run(fmt.Sprintf("%x", b), func(t *testing.T) {
			withHost(t, func([]byte) ([]byte, error) { return sdk02Result(200, sdk02Bytes("http_body", b)), nil })
			r, err := HTTP.Get("https://fixture.invalid", nil)
			if err != nil || r.OpaqueBody == nil || !bytes.Equal(r.OpaqueBody, b) || !json.Valid(r.Body) {
				t.Fatalf("bad exact bytes or JSON body: raw=%x view=%q err=%v", r.OpaqueBody, r.Body, err)
			}
		})
	}
}

func TestMalformedOpaqueRemoteFailureKeepsStatusReasonAndEffect(t *testing.T) {
	calls := 0
	withHost(t, func([]byte) ([]byte, error) {
		calls++
		return sdk02Result(503, `"result_encoding":"opaque-v1","bytes":1,"data_kind":"http_body","data_b64":"!!!!"`), nil
	})
	r, err := HTTP.Post("https://fixture.invalid", nil)
	oe, ok := AsOperationError(err)
	if !ok || oe.ReasonCode != "NET_REMOTE_OUTCOME_FAILED" || r.Status != 503 || r.Effect != "performed" || len(r.Body) != 0 || calls != 1 {
		t.Fatal(r, err, calls)
	}
}
func TestIncompleteBufferedSuccessFailsClosed(t *testing.T) {
	for _, field := range []string{`"bytes":1`, `"content_type":"text/plain"`} {
		t.Run(field, func(t *testing.T) {
			withHost(t, func([]byte) ([]byte, error) { return sdk02Result(200, field), nil })
			r, err := HTTP.Get("https://fixture.invalid", nil)
			if err == nil || r.Status != 200 || r.Effect != "performed" || r.Body != nil {
				t.Fatal(r, err)
			}
		})
	}
}
