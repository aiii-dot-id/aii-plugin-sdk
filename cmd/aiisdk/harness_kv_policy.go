package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"slices"
	"time"

	"github.com/aiii-dot-id/aii-plugin-sdk/internal/workerdrive"
	"github.com/aiii-dot-id/aii-plugin-sdk/pkg/aiiospkg"
)

const kvCapability = "ring4.kv"
const embeddingsCapability = "model.embeddings"

type packageCallPolicy struct {
	tier       string
	surface    []string
	operations map[string]callScope
}

type callScope struct {
	effect                   string
	unrestrictedCapabilities bool
	capabilities             []string
}

func readPackageCallPolicy(stage fs.FS, variant, manifestHash string, attestation verifiedPackage) (*packageCallPolicy, error) {
	if attestation.tier == "T2" && attestation.reviewed == nil {
		return nil, fmt.Errorf("package call policy: T2 requires the verified attestation")
	}
	data, err := fs.ReadFile(stage, "manifest.json")
	if err != nil {
		return nil, err
	}
	if digest, err := aiiospkg.ManifestHash(data); err != nil || digest != manifestHash {
		return nil, fmt.Errorf("package call policy manifest differs from the verified manifest")
	}
	var m struct {
		Envelope   []string                                `json:"capability_envelope"`
		Interfaces struct{ Core []aiiospkg.PairInterface } `json:"interfaces"`
		Variants   []struct {
			ID         string                  `json:"variant_id"`
			Caps       []string                `json:"variant_capabilities"`
			Implements struct{ Core []string } `json:"implements"`
		} `json:"variants"`
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	for _, v := range m.Variants {
		if v.ID != variant {
			continue
		}
		p := &packageCallPolicy{
			tier:       attestation.tier,
			operations: map[string]callScope{},
		}
		for _, capability := range v.Caps {
			if slices.Contains(m.Envelope, capability) && (attestation.reviewed == nil || slices.Contains(attestation.reviewed, capability)) {
				p.surface = append(p.surface, capability)
			}
		}
		for _, ref := range v.Implements.Core {
			i := slices.IndexFunc(m.Interfaces.Core, func(d aiiospkg.PairInterface) bool { return fmt.Sprintf("%s@%d", d.ID, d.Version) == ref })
			if i == -1 {
				return nil, fmt.Errorf("package call policy: variant %s implements missing interface %s", variant, ref)
			}
			if err := p.readInterface(stage, m.Interfaces.Core[i]); err != nil {
				return nil, err
			}
		}
		return p, nil
	}
	return nil, fmt.Errorf("package call policy: verified manifest has no variant %s", variant)
}

func (p *packageCallPolicy) readInterface(stage fs.FS, iface aiiospkg.PairInterface) error {
	path := "install-root/" + aiiospkg.SchemaFileRel(aiiospkg.AuthorInterface{ID: iface.ID, Version: iface.Version})
	data, err := fs.ReadFile(stage, path)
	if err != nil {
		return err
	}
	if aiiospkg.SHA256Prefixed(data) != iface.SchemaHash {
		return fmt.Errorf("package call policy: descriptor for %s differs from the verified manifest", iface.ID)
	}
	if !json.Valid(data) {
		return fmt.Errorf("package call policy: invalid descriptor for %s", iface.ID)
	}
	for _, method := range iface.Methods {
		if _, present := p.operations[method]; present {
			return fmt.Errorf("package call policy: duplicate method %s", method)
		}
		p.operations[method] = callScope{unrestrictedCapabilities: true}
	}

	if bytes.TrimSpace(data)[0] != '[' {
		return nil
	}
	var descriptors []struct {
		ID           string          `json:"id"`
		Effect       string          `json:"effects"`
		Capabilities json.RawMessage `json:"capabilities"`
	}
	if err := json.Unmarshal(data, &descriptors); err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, d := range descriptors {
		if !slices.Contains(iface.Methods, d.ID) || seen[d.ID] {
			return fmt.Errorf("package call policy: unexpected or duplicate descriptor %q in %s", d.ID, iface.ID)
		}
		seen[d.ID] = true
		scope := callScope{effect: d.Effect, unrestrictedCapabilities: d.Capabilities == nil}
		switch d.Effect {
		case "", "write.local", "write.external", "exec", "read.internal", "read.external":
		default:
			return fmt.Errorf("package call policy: unknown effect %q on %s", d.Effect, d.ID)
		}
		if d.Capabilities != nil {
			if err := json.Unmarshal(d.Capabilities, &scope.capabilities); err != nil {
				return err
			}
		}
		p.operations[d.ID] = scope
	}
	if len(seen) != len(iface.Methods) {
		return fmt.Errorf("package call policy: descriptor is missing a method of %s", iface.ID)
	}
	return nil
}

func (h *harness) invokeCase(invoke func(string, string, json.RawMessage, time.Duration) (*workerdrive.Reply, error), id, name string, args json.RawMessage, timeout time.Duration) (*workerdrive.Reply, error) {
	if h.callPolicy != nil {
		scope, declared := h.callPolicy.operations[name]
		if !declared {
			scope.effect = "undeclared method"
		}
		h.callScope.Store(&scope)
		defer h.callScope.Store(nil)
	}
	return invoke(id, name, args, timeout)
}

func (h *harness) callDenial(op, capability string, granted bool) (reason, detail string) {
	if !h.operatorGrants {
		return "POLICY_DENY", "no operator grant"
	}
	p := h.callPolicy
	if capability == embeddingsCapability {
		if p == nil {
			return "capability_policy_denied", "embeddings require a verified publisher-proven package"
		}
		switch p.tier {
		case "T1", "T2", "T3":
		case "T0":
			if !h.simulatePublisher {
				return "capability_policy_denied", "T0 has no embeddings capability"
			}
		default:
			return "capability_policy_denied", "embeddings require a verified publisher-proven package"
		}
	}
	if !slices.Contains(p.surface, capability) {
		return "CAPABILITY_NOT_IN_STATIC_ENVELOPE", capability + " is outside the verified capability surface"
	}
	if !granted {
		return "POLICY_DENY", "the operator did not grant " + capability
	}
	if scope := h.callScope.Load(); scope != nil {
		switch op {
		case "kv.put", "kv.delete", "memory.remember":
			switch scope.effect {
			case "", "write.local", "write.external", "exec":
			default:
				return "POLICY_DENY", "the invoked operation does not permit a local write"
			}
		case "embeddings.create":
			switch scope.effect {
			case "", "read.external", "write.external", "exec":
			default:
				return "POLICY_DENY", "the invoked operation does not permit an external read"
			}
		}
		if !scope.unrestrictedCapabilities && !slices.Contains(scope.capabilities, capability) {
			return "CAPABILITY_NOT_IN_STATIC_ENVELOPE", "the invoked operation does not declare " + capability
		}
	}
	return "", ""
}
