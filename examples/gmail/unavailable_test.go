package main

import (
	"reflect"
	"strings"
	"testing"
)

const ordinaryID = "19am1000000001"
const missingID = "19am1000000002"
const finalID = "19am1000000003"

func TestMissingIndividualMailProducesAStableNoticeThroughAcknowledgement(t *testing.T) {
	g, h, p := inbox(t)
	g.arrive("101", ordinaryID, "first")
	g.arrive("101", missingID, "lost")
	g.arrive("101", finalID, "last")
	g.history = []histRec{{"101", []string{ordinaryID, missingID, finalID}}}
	delete(g.messages, missingID)
	first := arrivalsOf(t, p.invoke(h, "gmail.notify", pushArgs([]string{})))
	if len(first) != 3 || first[0].ID != ordinaryID || first[2].ID != finalID || first[1].ID != "missing:"+missingID || first[1].From != me || !strings.Contains(first[1].Body, missingID) || !strings.Contains(first[1].Body, "not a person's mail") {
		t.Fatalf("expected two real arrivals and a named gap, got %v", ids(first))
	}
	p.kill()
	retry := start(t)
	again := arrivalsOf(t, retry.invoke(h, "gmail.notify", pushArgs([]string{ordinaryID, finalID})))
	if !reflect.DeepEqual(first, again) || h.kv[cursorKey] != "100" {
		t.Fatalf("unacknowledged gap disappeared across restart: %v, cursor %s", ids(again), h.kv[cursorKey])
	}
	after := arrivalsOf(t, retry.invoke(h, "gmail.sync", map[string]any{"recorded": ids(first)}))
	if len(after) != 0 || h.kv[cursorKey] != "101" {
		t.Fatalf("acknowledged gap still pending: %v, cursor %s", ids(after), h.kv[cursorKey])
	}
}
func TestUnverifiedMailResponsesLeaveTheCursorForRecovery(t *testing.T) {
	for _, tc := range []struct {
		name  string
		reply brokerReply
	}{
		{"generic 400", gave(400, gerr(400, "badRequest", "unable to process request"), -1)},
		{"generic 404", gave(404, "{}", -1)},
		{"wrong ID", gave(200, `{"id":"different","payload":{"headers":[]}}`, -1)},
		{"empty MIME object", gave(200, `{"id":"19am1000000001","payload":{}}`, -1)},
		{"no full payload", gave(200, `{"id":"19am1000000001"}`, -1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g, h, p := inbox(t)
			g.arrive("101", ordinaryID, "recovered")
			left := 2
			h.gmail = func(c httpCall) brokerReply {
				if kind(c) == "full" && left > 0 {
					left--
					return tc.reply
				}
				return g.handle(c)
			}
			for i := 0; i < 2; i++ {
				r := p.invoke(h, "gmail.sync", map[string]any{})
				if r.status == "succeeded" || h.kv[cursorKey] != "100" {
					t.Fatalf("unverified body accepted or cursor moved: %s %s", r.status, h.kv[cursorKey])
				}
			}
			r := p.invoke(h, "gmail.sync", map[string]any{})
			if !(r.status == "succeeded" && reflect.DeepEqual(ids(arrivalsOf(t, r)), []string{ordinaryID})) {
				t.Fatalf("recovery failed: %s", r.line())
			}
		})
	}
}

// The last two messages share one Gmail history record. Neither arrival
// from that record may be handed out on its own if a later read fails.
func TestPartialHistoryPreservesEarlierRecordsWithoutRepeatingAcknowledgedMail(t *testing.T) {
	for _, route := range []string{"gmail.notify", "gmail.sync"} {
		t.Run(route, func(t *testing.T) {
			g, h, p := inbox(t)
			g.arrive("101", ordinaryID, "previous complete record")
			g.arrive("102", missingID, "first in group")
			g.arrive("102", finalID, "second in group")
			g.history = []histRec{{"101", []string{ordinaryID}}, {"102", []string{missingID, finalID}}}
			remaining := 2
			h.gmail = func(c httpCall) brokerReply {
				if kind(c) == "full" && strings.HasSuffix(c.path(), "/"+finalID) && remaining > 0 {
					remaining--
					return backend
				}
				return g.handle(c)
			}
			recv := func(p *proc, recorded []string) reply {
				if route == "gmail.notify" {
					return p.invoke(h, route, pushArgs(recorded))
				}
				return p.invoke(h, route, map[string]any{"recorded": recorded})
			}
			first := recv(p, []string{})
			if got := ids(arrivalsOf(t, first)); !reflect.DeepEqual(got, []string{ordinaryID}) {
				t.Fatalf("an incomplete record leaked into the offer: %v", got)
			}
			if route == "gmail.notify" && statusOf(t, first) != 503 {
				t.Fatalf("webhook did not request another delivery: %s", first.line())
			}
			p.kill()
			p = start(t)
			if bad := recv(p, []string{ordinaryID}); bad.status == "succeeded" {
				t.Fatalf("failed read with no new complete record appeared complete: %s", bad.line())
			}
			if h.kv[cursorKey] != "101" {
				t.Fatalf("a failed subsequent read discarded the previous acknowledgement: cursor=%s", h.kv[cursorKey])
			}
			good := recv(p, []string{})
			if got := ids(arrivalsOf(t, good)); !reflect.DeepEqual(got, []string{missingID, finalID}) {
				t.Fatalf("after recovery, offered %v", got)
			}
			if next := ids(arrivalsOf(t, recv(p, []string{missingID, finalID}))); len(next) != 0 || h.kv[cursorKey] != "102" {
				t.Fatalf("after acknowledged recovery: %v %s", next, h.kv[cursorKey])
			}
		})
	}
}
func TestMissingMessageDuringBackfillIsDistinctFromTheHistoryGap(t *testing.T) {
	g, h, p := inbox(t)
	g.gone = true
	g.historyID = "700"
	g.received(missingID, fromRecipient("unavailable", field{"Authentication-Results", verifiedA}), "body", nil)
	h.gmail = func(c httpCall) brokerReply {
		if kind(c) == "full" && strings.HasSuffix(c.path(), "/"+missingID) {
			return notFound
		}
		return g.handle(c)
	}
	got := arrivalsOf(t, p.invoke(h, "gmail.sync", map[string]any{}))
	want := []string{"gap-100", "missing:" + missingID}
	if !reflect.DeepEqual(ids(got), want) || h.kv[cursorKey] != "100" {
		t.Fatalf("inbox backfill got %v, cursor=%s", ids(got), h.kv[cursorKey])
	}
	p.kill()
	p = start(t)
	again := arrivalsOf(t, p.invoke(h, "gmail.sync", map[string]any{"recorded": []string{"gap-100"}}))
	if !reflect.DeepEqual(ids(again), want) {
		t.Fatalf("individual gap lost on restart: %v", ids(again))
	}
	g.gone = false
	done := arrivalsOf(t, p.invoke(h, "gmail.sync", map[string]any{"recorded": want}))
	if len(done) != 0 || h.kv[cursorKey] != "700" {
		t.Fatalf("backfill acknowledgement got %v cursor=%s", ids(done), h.kv[cursorKey])
	}
}

func TestUnacknowledgedBackfillKeepsItsSearchWindowAcrossRestart(t *testing.T) {
	g, h, p := inbox(t)
	g.gone = true
	g.historyID = "700"
	g.arrive("700", ordinaryID, "still waiting for durable receipt")
	h.gmail = func(c httpCall) brokerReply {
		if kind(c) == "list" && strings.Contains(c.query().Get("q"), "after:1790000000") {
			return gave(200, `{"messages":[]}`, -1)
		}
		return g.handle(c)
	}
	first := ids(arrivalsOf(t, p.invoke(h, "gmail.sync", map[string]any{})))
	want := []string{"gap-100", ordinaryID}
	if !reflect.DeepEqual(first, want) {
		t.Fatalf("first offer %v", first)
	}
	p.kill()
	again := ids(arrivalsOf(t, start(t).invoke(h, "gmail.sync", map[string]any{"recorded": []string{"gap-100"}})))
	if !reflect.DeepEqual(again, want) {
		t.Fatalf("search skipped unacknowledged mail: %v", again)
	}
}

func TestMissingNoticeSurvivesALongIDAndAnIncompleteProfile(t *testing.T) {
	id := strings.Repeat("a", 256)
	g, h, p := inbox(t)
	g.arrive("101", id, "unavailable")
	delete(g.messages, id)
	complete := false
	h.gmail = func(c httpCall) brokerReply {
		if kind(c) == "profile" && !complete {
			return gave(200, `{"historyId":"101"}`, -1)
		}
		return g.handle(c)
	}
	if bad := p.invoke(h, "gmail.sync", map[string]any{}); bad.status == "succeeded" || h.kv[cursorKey] != "100" {
		t.Fatalf("accepted notice without a sender: %s", bad.line())
	}
	complete = true
	first := arrivalsOf(t, p.invoke(h, "gmail.sync", map[string]any{}))
	if len(first) != 1 || !strings.HasPrefix(first[0].ID, "missing:sha256:") || len(first[0].ID) > 128 || !strings.Contains(first[0].Body, id) {
		t.Fatalf("unrecordable missing-message notice: %v", first)
	}
	again := arrivalsOf(t, p.invoke(h, "gmail.sync", map[string]any{}))
	if !reflect.DeepEqual(first, again) {
		t.Fatalf("notice ID changed: %v vs %v", ids(first), ids(again))
	}
}

func TestIncompleteInlineTextIsRetriedUntilTheContentIsReadable(t *testing.T) {
	for _, tc := range []struct {
		name, mime string
		body       map[string]any
	}{
		{"missing bytes", "text/plain", map[string]any{"size": 17}},
		{"invalid bytes", "text/html", map[string]any{"size": 3, "data": "%%%"}},
		{"short decoded body", "text/plain", map[string]any{"size": 10, "data": b64("abc")}},
		{"padding without data", "text/plain", map[string]any{"size": 0, "data": "==="}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g, h, p := inbox(t)
			msg := g.arrive("101", ordinaryID, "recoverable")
			orig := msg.payload
			msg.payload = map[string]any{"mimeType": tc.mime, "body": tc.body}
			for i := 0; i < 2; i++ {
				r := p.invoke(h, "gmail.sync", map[string]any{})
				if r.status == "succeeded" || h.kv[cursorKey] != "100" {
					t.Fatalf("incomplete text acknowledged: %s cursor %s", r.line(), h.kv[cursorKey])
				}
			}
			msg.payload = orig
			p.kill()
			p = start(t)
			got := arrivalsOf(t, p.invoke(h, "gmail.sync", map[string]any{}))
			if len(got) != 1 || !strings.Contains(got[0].Body, "text of recoverable") {
				t.Fatalf("recovered content: %v", got)
			}
			next := arrivalsOf(t, p.invoke(h, "gmail.sync", map[string]any{"recorded": ids(got)}))
			if len(next) != 0 || h.kv[cursorKey] != "101" {
				t.Fatalf("cursor %s after recovery: %v", h.kv[cursorKey], next)
			}
		})
	}
}
func TestEmptyAndSeparatelyStoredTextRemainDeliverable(t *testing.T) {
	for _, body := range []map[string]any{{"size": 0}, {"size": 9, "attachmentId": "opaque"}} {
		g, h, p := inbox(t)
		m := g.arrive("101", ordinaryID, "fixture")
		m.payload["body"] = body
		got := arrivalsOf(t, p.invoke(h, "gmail.sync", map[string]any{}))
		if len(got) != 1 || got[0].ID != ordinaryID {
			t.Fatalf("bad delivery: %v", got)
		}
		for _, call := range g.calls {
			if strings.Contains(call.path(), "/attachments/") {
				t.Fatal("fetched detached bytes")
			}
		}
	}
}
