package main

import (
	"encoding/base64"
	"testing"
)

func TestAmbiguousAndUndeliverableReceiptsCountOneSend(t *testing.T) {
	raw := []byte(`{"ok":true,"ok":false,"result":{"chat":{"id":42},"message_id":7}}`)
	for _, tc := range []struct {
		name  string
		reply brokerReply
	}{
		{"ambiguous acknowledgement", succeededWith(map[string]any{"http_status": 200, "result_encoding": "opaque-v1", "data_kind": "http_body", "data_b64": base64.StdEncoding.EncodeToString(raw), "bytes": len(raw)}, "performed")},
		{"performed but payload missed", failedWith("NET_RESPONSE_TOO_LARGE", map[string]any{"http_status": 200}, "performed")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := &standIn{t: t, handle: "tg", kv: map[string]string{}, telegram: func(httpCall) brokerReply { return tc.reply }}
			got := startAdapter(t).invoke(h, "send", map[string]any{"address": "42", "body": "test"})
			wantCode := "NET_EFFECT_UNKNOWN"
			if tc.name == "performed but payload missed" {
				wantCode = "NET_RESPONSE_TOO_LARGE"
			}
			if got.status != "failed" || got.code != wantCode || len(h.calls) != 1 || h.kv[sendsKey] == "" {
				t.Errorf("verdict=%s calls=%d window=%q", got.line(), len(h.calls), h.kv[sendsKey])
			}
		})
	}
}
