//go:build !wasm_unknown

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	sdk "github.com/aiii-dot-id/aii-plugin-sdk/pkg/aiiosdk"
	"io"
	"os"
	"testing"
)

// Drive the real create handler through framed stdio. All host replies are
// fixtures; its complete output must be settings.get, one POST, and a verdict.
func TestCreateRequiresAReceiptForThisIssue(t *testing.T) {
	for _, tc := range []struct {
		name    string
		status  int
		body    string
		success bool
	}{
		{"created", 201, `{"number":7,"html_url":"https://github.com/acme/demo/issues/7"}`, true},
		{"opaque acknowledgement", 201, "null", false},
		{"wrong status", 200, `{"number":7,"html_url":"https://github.com/acme/demo/issues/7"}`, false},
		{"absent number", 201, `{"html_url":"https://github.com/acme/demo/issues/7"}`, false},
		{"different issue", 201, `{"number":8,"html_url":"https://github.com/acme/demo/issues/7"}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			openFile := func(name string) *os.File {
				f, e := os.CreateTemp(t.TempDir(), name)
				if e != nil {
					t.Fatal(e)
				}
				t.Cleanup(func() { _ = f.Close() })
				return f
			}
			in, out := openFile("in"), openFile("out")
			result := fmt.Sprintf(`{"http_status":%d,"body":%s}`, tc.status, tc.body)
			if tc.name == "opaque acknowledgement" {
				result = `{"http_status":201,"result_encoding":"opaque-v1","data_kind":"http_body","bytes":3,"data_b64":"YQBi"}`
			}
			for _, frame := range []string{`{"jsonrpc":"2.0","id":19,"method":"invoke.call","params":{"operation":"issues.create","arguments":{"title":"fixture"}}}`, `{"jsonrpc":"2.0","id":1,"result":{"status":"succeeded","operation_result":{"values":{"repo":"acme/demo"}}}}`, `{"jsonrpc":"2.0","id":2,"result":{"status":"succeeded","external_receipt":{"effect":"performed"},"operation_result":` + result + `}}`} {
				if e := sdk.WriteFrame(in, []byte(frame), sdk.MaxControlFrameBytes); e != nil {
					t.Fatal(e)
				}
			}
			if _, e := in.Seek(0, 0); e != nil {
				t.Fatal(e)
			}
			func() {
				prevIn, prevOut := os.Stdin, os.Stdout
				defer func() { os.Stdin, os.Stdout = prevIn, prevOut }()
				os.Stdin, os.Stdout = in, out
				if err := sdk.New("fixture.issues").Handle("issues.create", create).Serve(""); err != nil {
					t.Fatal(err)
				}
			}()
			if _, e := out.Seek(0, 0); e != nil {
				t.Fatal(e)
			}
			for _, expected := range []string{"settings.get", "http.post", "verdict"} {
				frame, e := sdk.ReadFrame(out, sdk.MaxControlFrameBytes)
				if e != nil {
					t.Fatal(e)
				}
				var msg struct {
					ID     int
					Params struct{ Operation string }
					Result struct {
						Status, ReasonCode string
						Value              json.RawMessage `json:"operation_result"`
					}
				}
				if e = json.Unmarshal(frame, &msg); e != nil {
					t.Fatal(e)
				}
				if expected != "verdict" {
					if msg.Params.Operation != expected {
						t.Fatalf("expected %s, got %s", expected, frame)
					}
					continue
				}
				if msg.ID != 19 || (msg.Result.Status == "succeeded") != tc.success || !tc.success && msg.Result.ReasonCode != "NET_EFFECT_UNKNOWN" {
					t.Fatalf("wrong creation verdict: %s", frame)
				}
				if tc.success {
					n, ok := sdk.Object(msg.Result.Value).Int("number")
					if !ok || n != 7 {
						t.Fatalf("wrong issue receipt: %s", frame)
					}
				}
			}
			if _, e := sdk.ReadFrame(out, sdk.MaxControlFrameBytes); !errors.Is(e, io.EOF) {
				t.Fatal("unexpected extra request", e)
			}
		})
	}
}
