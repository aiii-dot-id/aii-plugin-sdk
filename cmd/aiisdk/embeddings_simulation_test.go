package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestEmbeddingCallPolicy(t *testing.T) {
	const envelope = "CAPABILITY_NOT_IN_STATIC_ENVELOPE"
	const noTier = "capability_policy_denied"
	for _, tc := range []struct {
		name, tier, effect                           string
		sim, grants, embed, surface, declared, opCap bool
		want                                         string
	}{
		{"publisher", "T1", "read.external", false, true, true, true, true, true, ""},
		{"legacy", "T1", "", false, true, true, true, false, false, ""},
		{"unsigned", "T0", "read.external", false, true, true, true, true, true, noTier},
		{"no_envelope", "T1", "read.external", false, true, true, false, true, true, envelope},
		{"no_grant", "T1", "read.external", false, true, false, true, true, true, "POLICY_DENY"},
		{"internal", "T1", "read.internal", false, true, true, true, true, true, "POLICY_DENY"},
		{"local_write", "T1", "write.local", false, true, true, true, true, true, "POLICY_DENY"},
		{"explicit_empty", "T1", "read.external", false, true, true, true, true, false, envelope},
		{"none_before_tier", "T0", "", false, false, false, false, false, false, "POLICY_DENY"},
		{"simulation", "T0", "write.external", true, true, true, true, true, true, ""},
		{"simulation_no_envelope", "T0", "exec", true, true, true, false, true, true, envelope},
		{"simulation_no_grant", "T0", "exec", true, true, false, true, true, true, "POLICY_DENY"},
		{"simulation_wrong_effect", "T0", "write.local", true, true, true, true, true, true, "POLICY_DENY"},
		{"simulation_no_op_cap", "T0", "exec", true, true, true, true, true, false, envelope},
		{"unknown_tier", "?", "exec", true, true, true, true, true, true, noTier},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &packageCallPolicy{tier: tc.tier}
			if tc.surface {
				p.surface = []string{embeddingsCapability}
			}
			h := &harness{callPolicy: p, simulatePublisher: tc.sim, operatorGrants: tc.grants, embedGranted: tc.embed}
			scope := &callScope{effect: tc.effect, unrestrictedCapabilities: !tc.declared}
			if tc.opCap {
				scope.capabilities = []string{embeddingsCapability}
			}
			h.callScope.Store(scope)
			raw, rpc := h.answer("invoke.call", json.RawMessage(`{"operation":"embeddings.create","arguments":{"input":["sample"]}}`))
			if tc.want == "" {
				if rpc != nil || !strings.Contains(string(raw), `"vectors"`) {
					t.Fatalf("expected vectors: %s / %s", raw, rpc)
				}
			} else {
				var failure struct {
					Data struct {
						Reason string `json:"reasonCode"`
					}
				}
				if raw != nil || json.Unmarshal(rpc, &failure) != nil || failure.Data.Reason != tc.want {
					t.Fatalf("wrong decision %s / %s", raw, rpc)
				}
			}
			frame := raw
			if frame == nil {
				frame = rpc
			}
			var e struct{ Simulation string }
			if err := json.Unmarshal(frame, &e); err != nil {
				t.Fatal(err)
			}
			wantLabel := ""
			if tc.sim {
				wantLabel = embeddingsSimulationNotice
			}
			if e.Simulation != wantLabel {
				t.Fatalf("wrong notice: %q", e.Simulation)
			}
		})
	}
}

func TestSimulationRefusesExternalSurfaces(t *testing.T) {
	// An otherwise granted surface must still stop at the simulation boundary.
	h := &harness{simulatePublisher: true, voiceGranted: true, toolsGranted: true}
	for _, op := range []string{"http.get", "http.post", "fs.write", "tools.publish", "voice.observe"} {
		raw, rpc := h.answer("invoke.call", json.RawMessage(`{"operation":"`+op+`","target":{"url":"https://fixture.invalid"}}`))
		if raw != nil || !strings.Contains(string(rpc), "POLICY_DENY") || !strings.Contains(string(rpc), "this local embeddings simulation serves only") || !strings.Contains(string(rpc), embeddingsSimulationNotice) {
			t.Fatalf("%s: %s / %s", op, raw, rpc)
		}
	}
}
