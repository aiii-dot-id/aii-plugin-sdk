package main

import (
	"reflect"
	"strings"
	"testing"
)

func TestSyncReoffersUnacknowledgedMailAfterEachInterruptedCursorSave(t *testing.T) {
	for _, key := range []string{cursorKey, pendingKey, lastKey} {
		t.Run(key, func(t *testing.T) {
			g, h, p := inbox(t)
			g.arrive("101", "19am1000000001", "accepted")
			first := ids(arrivalsOf(t, p.invoke(h, "gmail.notify", pushArgs([]string{}))))
			if !reflect.DeepEqual(first, []string{"19am1000000001"}) {
				t.Fatalf("first delivery = %v", first)
			}
			g.arrive("102", "19am1000000002", "pending")
			h.failPutKey = key
			bad := p.invoke(h, "gmail.sync", map[string]any{"recorded": first})
			if h.failPutKey != "" || bad.status == "succeeded" {
				t.Fatalf("interrupted write %s was not reported: %+v", key, bad)
			}
			p.kill()
			retry := start(t)
			got := ids(arrivalsOf(t, retry.invoke(h, "gmail.notify", pushArgs(first))))
			if !reflect.DeepEqual(got, []string{"19am1000000002"}) {
				t.Fatalf("restart after %s returned %v", key, got)
			}
			if again := ids(arrivalsOf(t, retry.invoke(h, "gmail.notify", pushArgs(nil)))); !reflect.DeepEqual(again, got) {
				t.Fatalf("unacknowledged arrival changed: %v, originally %v", again, got)
			}
			// The synthetic provider checks the destination and the handle on each call.
			sawGet, sawPut := false, false
			for _, op := range h.asked {
				if strings.HasPrefix(op, "http.") && op != "http.get" {
					t.Fatalf("receive issued %s", op)
				}
				sawGet = sawGet || op == "http.get"
				sawPut = sawPut || op == "kv.put"
			}
			if !sawGet || !sawPut {
				t.Fatalf("missing external read or local save: %v", h.asked)
			}
		})
	}
}
