//go:build !wasm_unknown

package aiiosdk

import (
	"bytes"
	"testing"
)

func TestBufferedMutationDistinguishesUnusableAnswerFromDenial(t *testing.T) {
	unreadable := sdk02Result(200, `"body":{"id":9007199254740993}`)
	denied := []byte(`{"code":-32000,"message":"Denied","data":{"reasonCode":"POLICY_DENY"}}`)
	for _, tc := range []struct {
		name    string
		method  string
		wire    []byte
		unknown bool
	}{
		{"old unreadable write", "http.post", unreadable, true},
		{"old unreadable read", "http.get", unreadable, false},
		{"mutation denied", "http.post", denied, false},
		{"encoded answer malformed", "http.post", sdk02Result(200, `"result_encoding":"opaque-v1"`), true},
		{"no answer body", "http.patch", sdk02Result(200, `"method":"PATCH"`), true},
		{"failed remote", "http.post", sdk02Result(503, `"body":"busy"`), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			withHost(t, func([]byte) ([]byte, error) { calls++; return tc.wire, nil })
			_, err := HTTP.do(tc.method, "https://fixture.invalid", nil)
			if err == nil || calls != 1 || EffectUnknown(err) != tc.unknown || (SendWindow{}).Counts(err) != tc.unknown {
				t.Errorf("calls=%d err=%v uncertain=%t counted=%t", calls, err, EffectUnknown(err), (SendWindow{}).Counts(err))
			}
		})
	}
}
func TestOpaqueBytesNeverBecomeAmbiguousLegacyObject(t *testing.T) {
	b := []byte(`{"ok":true,"ok":false,"result":{"chat":{"id":42},"message_id":7}}`)
	withHost(t, func([]byte) ([]byte, error) { return sdk02Result(200, sdk02Bytes("http_body", b)), nil })
	r, e := HTTP.Post("https://fixture.invalid", nil)
	if e != nil || !bytes.Equal(r.OpaqueBody, b) || Object(r.Body).Has("ok") || ValidateStrict(r.Body) != nil {
		t.Fatalf("err=%v raw=%q legacy=%q", e, r.OpaqueBody, r.Body)
	}
}
