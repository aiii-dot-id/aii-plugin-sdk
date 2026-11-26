//go:build !wasm_unknown

package aiiosdk

import (
	"errors"
	"fmt"
	"io"
	"testing"
)

func TestMutationAccountingAtNativeStdioBoundary(t *testing.T) {
	const result = `{"status":"succeeded","external_receipt":{"effect":"performed"},"operation_result":{"status":201,"body":{"ok":true}}}`
	const denial = `{"code":-32000,"message":"blocked","data":{"reasonCode":"POLICY_DENY"}}`
	for _, tc := range []struct {
		name, reply string
		count       bool
	}{
		{"EOF after write", "", true},
		{"mismatched reply", `{"jsonrpc":"2.0","id":99,"result":{"status":"succeeded"}}`, true},
		{"invalid reply", `!`, true},
		{"duplicate id", `{"jsonrpc":"2.0","id":93,"id":1,"result":` + result + `}`, true},
		{"escaped duplicate id", `{"jsonrpc":"2.0","id":93,"\u0069d":1,"error":` + denial + `}`, true},
		{"duplicate result", `{"jsonrpc":"2.0","id":1,"result":{},"result":` + result + `}`, true},
		{"duplicate error", `{"jsonrpc":"2.0","id":1,"error":{},"error":` + denial + `}`, true},
		{"wrong protocol", `{"jsonrpc":"1.0","id":1,"result":` + result + `}`, true},
		{"no protocol", `{"id":1,"error":` + denial + `}`, true},
		{"wrong case for ID", `{"jsonrpc":"2.0","ID":1,"result":` + result + `}`, true},
		{"request shaped reply", `{"jsonrpc":"2.0","id":1,"method":"other","result":` + result + `}`, true},
		{"result in error", `{"jsonrpc":"2.0","id":1,"error":` + result + `}`, true},
		{"denial in result", `{"jsonrpc":"2.0","id":1,"result":` + denial + `}`, true},
		{"both members", `{"jsonrpc":"2.0","id":1,"result":` + result + `,"error":` + denial + `}`, true},
		{"neither member", `{"jsonrpc":"2.0","id":1}`, true},
		{"host refused", `{"jsonrpc":"2.0","id":1,"error":{"code":-32000,"message":"blocked","data":{"reasonCode":"POLICY_DENY"}}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := make(chan error, 1)
			p := New("fixture.writer").Handle("send", func(Call) (any, error) {
				_, err := HTTP.Post("https://fixture.invalid", nil)
				got <- err
				return "ended", nil
			})
			host, _, await := servePlugin(t, p)
			host.send(t, `{"jsonrpc":"2.0","id":17,"method":"invoke.call","params":{"operation":"send","arguments":{}}}`)
			up := host.recv(t)
			if Object(up["params"]).Raw("operation") == nil || string(Object(up["params"]).Raw("operation")) != `"http.post"` {
				t.Fatal("no POST", up)
			}
			if tc.reply == "" {
				_ = host.toPlugin.Close()
			} else {
				host.send(t, tc.reply)
			}
			end := host.recv(t)
			if string(end["id"]) != "17" {
				t.Fatal("extra call or wrong response", end)
			}
			_ = host.toPlugin.Close()
			if err := await(); err != nil {
				t.Fatal(err)
			}
			err := <-got
			if err == nil || EffectUnknown(err) != tc.count || (SendWindow{}).Counts(err) != tc.count {
				t.Errorf("unknown=%v count=%v err=%v", EffectUnknown(err), (SendWindow{}).Counts(err), err)
			}
			if tc.reply == "" && !errors.Is(err, io.EOF) {
				t.Errorf("lost read error: %v", err)
			}
			if !tc.count {
				if _, ok := AsDenied(err); !ok {
					t.Fatal("lost actual refusal", err)
				}
			}
		})
	}
	_, err := HTTP.Post("https://fixture.invalid", nil)
	if !errors.Is(err, ErrNotInGuest) || EffectUnknown(err) {
		t.Fatal(fmt.Sprintf("wrong before-dispatch classification: %v", err))
	}
}

// Some writers return the last payload bytes and an error together. The host
// has a complete frame in that case. With a partial frame it cannot dispatch.
type faultOnPayload struct {
	writes   int
	complete bool
}

func (w *faultOnPayload) Write(p []byte) (int, error) {
	w.writes++
	if w.writes == 1 {
		return len(p), nil
	}
	if w.complete {
		return len(p), io.ErrClosedPipe
	}
	return len(p) - 1, io.ErrClosedPipe
}

func TestMutationAccountingAtNativeWriteBoundary(t *testing.T) {
	for _, complete := range []bool{false, true} {
		t.Run(fmt.Sprintf("complete=%t", complete), func(t *testing.T) {
			w := &faultOnPayload{complete: complete}
			tr := &stdioTransport{out: w}
			if !nativeTransport.CompareAndSwap(nil, tr) {
				t.Fatal("transport already active")
			}
			defer nativeTransport.CompareAndSwap(tr, nil)
			_, err := HTTP.Post("https://fixture.invalid", nil)
			if w.writes != 2 || !errors.Is(err, io.ErrClosedPipe) || errors.Is(err, ErrOutcomeUnknown) != complete || EffectUnknown(err) != complete || (SendWindow{}).Counts(err) != complete {
				t.Fatalf("complete=%t writes=%d err=%v", complete, w.writes, err)
			}
		})
	}
}
