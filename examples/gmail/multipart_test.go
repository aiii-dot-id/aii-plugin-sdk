package main

import (
	"reflect"
	"strings"
	"testing"
)

func TestIncompleteMultipartRetriesAcrossRestart(t *testing.T) {
	text := part("text/plain", "", nil, "complete after recovery")
	for _, tc := range []struct {
		name     string
		children any
	}{
		{"wrong field type", "not a list"},
		{"non-object child", []any{text, 17}},
		{"malformed nested part", []any{text, map[string]any{"mimeType": "multipart/alternative", "parts": false}}},
		{"child without MIME type", []any{map[string]any{"body": map[string]any{"size": 0}}}},
		{"absent list", nil}, {"empty list", []any{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g, h, p := inbox(t)
			m := g.arrive("101", ordinaryID, "fixture")
			m.payload = part("multipart/mixed", "", nil, "")
			if tc.children != nil {
				m.payload["parts"] = tc.children
			}
			for i := 0; i < 2; i++ {
				r := p.invoke(h, "gmail.sync", map[string]any{})
				if r.status == "succeeded" || h.kv[cursorKey] != "100" {
					t.Fatalf("incomplete multipart offered or cursor advanced: %s cursor=%s", r.line(), h.kv[cursorKey])
				}
				if i == 0 {
					p.kill()
					p = start(t)
				}
			}
			m.payload["parts"] = []any{text}
			got := arrivalsOf(t, p.invoke(h, "gmail.sync", map[string]any{}))
			if !reflect.DeepEqual(ids(got), []string{ordinaryID}) || !strings.Contains(got[0].Body, "complete after recovery") {
				t.Fatalf("corrected reply: %v", got)
			}
			done := arrivalsOf(t, p.invoke(h, "gmail.sync", map[string]any{"recorded": ids(got)}))
			if len(done) != 0 || h.kv[cursorKey] != "101" {
				t.Fatalf("after recording: %v cursor=%s", done, h.kv[cursorKey])
			}
		})
	}
}

func TestAttachmentOnlyMultipartCanBeAcknowledged(t *testing.T) {
	g, h, p := inbox(t)
	m := g.arrive("101", ordinaryID, "fixture")
	m.payload = part("multipart/mixed", "", nil, "", attachment("photo.jpg", "image/jpeg", 100))
	got := arrivalsOf(t, p.invoke(h, "gmail.sync", map[string]any{}))
	if !reflect.DeepEqual(ids(got), []string{ordinaryID}) || !strings.Contains(got[0].Body, "photo.jpg") {
		t.Fatalf("attachment-only reply: %v", got)
	}
	done := arrivalsOf(t, p.invoke(h, "gmail.sync", map[string]any{"recorded": ids(got)}))
	if len(done) != 0 || h.kv[cursorKey] != "101" {
		t.Fatalf("after recording: %v cursor=%s", done, h.kv[cursorKey])
	}
}
