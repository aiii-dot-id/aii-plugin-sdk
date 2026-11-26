package main

import (
	"reflect"
	"strings"
	"testing"

	sdk "github.com/aiii-dot-id/aii-plugin-sdk/pkg/aiiosdk"
)

func TestReceiveAdmitsItsLocalCursorWrite(t *testing.T) {
	for _, d := range adapter.Descriptors() {
		if d.ID == "receive" {
			if d.Effects != sdk.EffectsWriteExternal || !reflect.DeepEqual(d.Capabilities, []string{host, "ring4.kv"}) {
				t.Fatalf("receive effects=%s capabilities=%v", d.Effects, d.Capabilities)
			}
			return
		}
	}
	t.Fatal("no receive descriptor")
}

func TestReceiveRetriesTheCursorBeforeConfirmingMoreUpdates(t *testing.T) {
	q := &telegramQueue{pending: []queued{{100, message(42, 7, "first")}, {101, message(42, 8, "second")}}}
	h := &standIn{t: t, handle: "tg", kv: map[string]string{}, telegram: q.serve}
	p := startAdapter(t)
	first := h.ack(p.invoke(h, "receive", told([]any{})))
	h.failNextKV = "kv.put"
	failed := p.invoke(h, "receive", told(first))
	if failed.status == "succeeded" || len(q.asked) != 1 || h.kv[offsetKey] != "" {
		t.Fatalf("failed save still polled or advanced durable state: %+v %v %v", failed, q.asked, h.kv)
	}
	second := h.ack(p.invoke(h, "receive", told([]any{})))
	if !reflect.DeepEqual(second, []any{"42:8"}) || h.kv[offsetKey] != "101" {
		t.Fatalf("retry lost cursor or next unacknowledged item: %v %v", second, h.kv)
	}
	for _, c := range h.calls {
		if c.op != "http.get" || !strings.HasPrefix(c.url, api) {
			t.Fatalf("unexpected remote effect: %+v", c)
		}
	}
}

func TestReceiveDoesNotRewindWhenStorageComesBack(t *testing.T) {
	q := &telegramQueue{pending: []queued{{100, message(42, 7, "first")}, {101, message(42, 8, "second")}}}
	h := &standIn{t: t, handle: "tg", telegram: q.serve} // initially without a KV grant
	p := startAdapter(t)
	first := h.ack(p.invoke(h, "receive", told([]any{})))
	h.kv = map[string]string{offsetKey: "57"}
	h.failNextKV = "kv.get"
	failed := p.invoke(h, "receive", told(first))
	if failed.status == "succeeded" || len(q.asked) != 1 {
		t.Fatalf("transient read fault still polled: %+v %v", failed, q.asked)
	}
	second := h.ack(p.invoke(h, "receive", told([]any{})))
	if !reflect.DeepEqual(second, []any{"42:8"}) || !reflect.DeepEqual(q.asked, []int64{0, 101}) || h.kv[offsetKey] != "101" {
		t.Fatalf("stale persisted offset displaced acknowledged position: %v %v %v", second, q.asked, h.kv)
	}
}
