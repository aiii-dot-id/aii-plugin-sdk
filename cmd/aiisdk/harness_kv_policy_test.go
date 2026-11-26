// Copyright 2026 AI Identity Incorporated <james@aiii.id>
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/aiii-dot-id/aii-plugin-sdk/internal/workerdrive"
	"github.com/aiii-dot-id/aii-plugin-sdk/pkg/aiiospkg"
)

const kvSchema = "install-root/interfaces/demo.v1.schema.json"

func kvStage(t *testing.T, envelope, variant []string) (fstest.MapFS, string) {
	t.Helper()
	desc := []byte(`[{"id":"legacy"},{"id":"read","effects":"read.internal","capabilities":["ring4.kv"]},{"id":"empty","capabilities":[]},{"id":"null","capabilities":null},{"id":"write","effects":"write.local","capabilities":["ring4.kv"]}]`)
	m := map[string]any{
		"capability_envelope": envelope,
		"interfaces":          map[string]any{"core": []aiiospkg.PairInterface{{ID: "demo", Version: 1, SchemaHash: aiiospkg.SHA256Prefixed(desc), Methods: []string{"legacy", "read", "empty", "null", "write"}}}},
		"variants":            []any{map[string]any{"variant_id": "selected", "variant_capabilities": variant, "implements": map[string]any{"core": []string{"demo@1"}}}, map[string]any{"variant_id": "other", "variant_capabilities": []string{kvCapability}, "implements": map[string]any{"core": []string{"demo@1"}}}},
	}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	mh, err := aiiospkg.ManifestHash(raw)
	if err != nil {
		t.Fatal(err)
	}
	return fstest.MapFS{"manifest.json": {Data: raw}, kvSchema: {Data: desc}}, mh
}

func TestPackageKVPolicyDecisionsAndStoredEffects(t *testing.T) {
	kv := []string{kvCapability}
	const envelopeDeny = "CAPABILITY_NOT_IN_STATIC_ENVELOPE"
	for _, tc := range []struct {
		name, operation, primitive          string
		grants, envelope, variant, reviewed []string
		denial                              string
	}{
		{"authorized", "write", "kv.put", []string{"kv"}, kv, kv, kv, ""},
		{"legacy", "legacy", "kv.put", []string{"kv"}, kv, kv, nil, ""},
		{"empty_envelope", "write", "kv.put", []string{"kv"}, nil, kv, nil, envelopeDeny},
		{"selected_variant_withheld", "write", "kv.put", []string{"kv"}, kv, nil, nil, envelopeDeny},
		{"empty_review", "write", "kv.put", []string{"kv"}, kv, kv, []string{}, envelopeDeny},
		{"other_review", "write", "kv.put", []string{"kv"}, kv, kv, []string{"fs.private"}, envelopeDeny},
		{"read_effect", "read", "kv.put", []string{"kv"}, kv, kv, nil, "POLICY_DENY"},
		{"read_effect_delete", "read", "kv.delete", []string{"kv"}, kv, kv, nil, "POLICY_DENY"},
		{"read_effect_get", "read", "kv.get", []string{"kv"}, kv, kv, nil, ""},
		{"read_effect_list", "read", "kv.list", []string{"kv"}, kv, kv, nil, ""},
		{"explicit_empty", "empty", "kv.put", []string{"kv"}, kv, kv, nil, envelopeDeny},
		{"explicit_null", "null", "kv.get", []string{"kv"}, kv, kv, nil, envelopeDeny},
		{"unknown", "invented", "kv.put", []string{"kv"}, kv, kv, nil, "POLICY_DENY"},
		{"no_grant", "write", "kv.put", nil, kv, kv, nil, "POLICY_DENY"},
		{"no_grants_or_envelope", "write", "kv.put", nil, nil, nil, nil, "POLICY_DENY"},
		{"unrelated_grant", "write", "kv.put", []string{"voice"}, kv, kv, nil, "POLICY_DENY"},
		{"surface_before_kv_grant", "write", "kv.put", []string{"voice"}, nil, kv, nil, envelopeDeny},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stage, hash := kvStage(t, tc.envelope, tc.variant)
			h, err := newHarness(tc.grants, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			h.callPolicy, err = readPackageCallPolicy(stage, "selected", hash, verifiedPackage{reviewed: tc.reviewed})
			if err != nil {
				t.Fatal(err)
			}
			h.kv["k"] = "before"
			invoke := func(_, _ string, _ json.RawMessage, _ time.Duration) (*workerdrive.Reply, error) {
				result, denied := h.answerKV(tc.primitive, json.RawMessage(`{"key":"k"}`), json.RawMessage(`{"value":"after"}`))
				if tc.denial == "" {
					if denied != nil || !strings.Contains(string(result), `"status":"succeeded"`) {
						t.Fatalf("expected success, got %s / %s", result, denied)
					}
				} else {
					var reply struct {
						Data struct {
							Reason string `json:"reasonCode"`
							At     string `json:"denied_at"`
						} `json:"data"`
					}
					if err := json.Unmarshal(denied, &reply); err != nil || reply.Data.Reason != tc.denial || reply.Data.At != "capability_evaluation" || result != nil {
						t.Fatalf("wrong refusal: %s / %s", result, denied)
					}
				}
				return nil, nil
			}
			if _, err := h.invokeCase(invoke, "1", tc.operation, nil, time.Second); err != nil {
				t.Fatal(err)
			}
			want := "before"
			if tc.primitive == "kv.put" && tc.denial == "" {
				want = "after"
			}
			if val := h.kv["k"]; val != want {
				t.Fatalf("stored %q, want %q", val, want)
			}
		})
	}
}

func TestPackageKVPolicyClearsFailedInvocation(t *testing.T) {
	stage, hash := kvStage(t, []string{kvCapability}, []string{kvCapability})
	h, _ := newHarness([]string{"kv"}, nil, nil)
	var err error
	h.callPolicy, err = readPackageCallPolicy(stage, "selected", hash, verifiedPackage{})
	if err != nil {
		t.Fatal(err)
	}
	check := func(want string, fail bool) func(string, string, json.RawMessage, time.Duration) (*workerdrive.Reply, error) {
		return func(_, _ string, _ json.RawMessage, _ time.Duration) (*workerdrive.Reply, error) {
			if got, _ := h.callDenial("kv.put", kvCapability, h.kvGranted); got != want {
				t.Fatalf("got %q, want %q", got, want)
			}
			if fail {
				return nil, errors.New("fixture worker error")
			}
			return nil, nil
		}
	}
	if _, err := h.invokeCase(check("", true), "1", "write", nil, time.Second); err == nil || h.callScope.Load() != nil {
		t.Fatal("failed invocation retained its scope or lost its error")
	}
	if _, err := h.invokeCase(check("POLICY_DENY", false), "2", "read", nil, time.Second); err != nil || h.callScope.Load() != nil {
		t.Fatal("second invocation did not finish cleanly")
	}
}

func TestPackageKVUsesVerifiedBytesAndReviewPresence(t *testing.T) {
	for _, tc := range []struct {
		line, payload string
		allow         bool
	}{
		{"[]", `[]`, false}, {"[ring4.kv]", `["ring4.kv"]`, true},
		{"[fs.private ring4.kv]", `["fs.private","ring4.kv"]`, true},
		{"[fs.private ring4.kv]", `["fs.private ring4.kv"]`, false},
	} {
		text := strings.Replace(verificationFixture, "T0", "T2", 1) + "  publisher id.publisher\n  reviewed_capabilities " + tc.line + "\n"
		v, err := verifiedPackageOutput(text, "id.example.plugin", "1.2.3", "sha256:package", "sha256:manifest")
		if err != nil {
			t.Fatal(err)
		}
		stage, hash := kvStage(t, []string{kvCapability}, []string{kvCapability})
		if _, err := readPackageCallPolicy(stage, "selected", hash, v); err == nil {
			t.Fatal("accepted human-readable review alone")
		}
		if err := v.readReview([]byte(`{"payload":{"reviewed_capabilities":` + tc.payload + `}}`)); err != nil {
			t.Fatal(err)
		}
		p, err := readPackageCallPolicy(stage, "selected", hash, v)
		if err != nil || v.reviewed == nil || slices.Contains(p.surface, kvCapability) != tc.allow {
			t.Fatalf("wrong permission for %s: %+v, %v", tc.payload, p, err)
		}
	}
	for _, file := range []string{"manifest.json", kvSchema} {
		stage, hash := kvStage(t, []string{kvCapability}, []string{kvCapability})
		stage["plugin.json"] = &fstest.MapFile{Data: []byte(`{"capability_envelope":[]}`)}
		p, err := readPackageCallPolicy(stage, "selected", hash, verifiedPackage{})
		if err != nil || !slices.Contains(p.surface, kvCapability) {
			t.Fatalf("adjacent author file influenced policy: %v", err)
		}
		stage[file] = &fstest.MapFile{Data: []byte(`{}`)}
		if _, err := readPackageCallPolicy(stage, "selected", hash, verifiedPackage{}); err == nil {
			t.Fatalf("accepted changed %s", file)
		}
	}
}
