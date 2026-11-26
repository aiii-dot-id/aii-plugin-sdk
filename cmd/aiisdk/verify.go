package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/aiii-dot-id/aii-plugin-sdk/pkg/aiiospkg"
)

type verifiedPackage struct {
	summary    string
	tier       string
	reviewLine string

	reviewed []string
}

func verifyPackageCommand(cmd *exec.Cmd, id, version, packageHash, manifestHash string) (verifiedPackage, string, error) {
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	diagnostics := strings.TrimSpace(stderr.String())
	if err != nil {
		return verifiedPackage{}, diagnostics, fmt.Errorf("verification command failed: %w; stdout: %s", err, strings.TrimSpace(stdout.String()))
	}
	summary, err := verifiedPackageOutput(stdout.String(), id, version, packageHash, manifestHash)
	if err != nil {
		return verifiedPackage{}, diagnostics, fmt.Errorf("%w; stdout: %s", err, strings.TrimSpace(stdout.String()))
	}
	return summary, diagnostics, nil
}

func verifiedPackageOutput(output, id, version, packageHash, manifestHash string) (verifiedPackage, error) {
	lines := strings.Split(strings.TrimSpace(output), "\n")
	if len(lines) < 3 {
		return verifiedPackage{}, fmt.Errorf("unexpected verifier output: expected a verification summary and both package hashes")
	}
	summary := strings.Fields(lines[0])
	if len(summary) != 4 || summary[0] != "VERIFIED" || summary[2] != id || summary[3] != version {
		return verifiedPackage{}, fmt.Errorf("verifier summary does not identify the requested plugin and version")
	}
	wantLines := 3
	switch summary[1] {
	case "T0", "T3":
	case "T1":
		wantLines = 4
	case "T2":
		wantLines = 5
	default:
		return verifiedPackage{}, fmt.Errorf("verifier summary has an unknown trust tier")
	}
	if len(lines) != wantLines {
		return verifiedPackage{}, fmt.Errorf("unexpected verifier output for %s", summary[1])
	}
	if wantLines >= 4 {
		publisher := strings.Fields(lines[3])
		if len(publisher) != 2 || publisher[0] != "publisher" {
			return verifiedPackage{}, fmt.Errorf("verifier publisher line is malformed")
		}
	}
	var reviewLine string
	if wantLines == 5 {
		capabilities := strings.TrimSpace(lines[4])
		if !strings.HasPrefix(capabilities, "reviewed_capabilities [") || !strings.HasSuffix(capabilities, "]") {
			return verifiedPackage{}, fmt.Errorf("verifier reviewed capabilities line is malformed")
		}
		reviewLine = capabilities
	}
	for i, want := range []struct{ label, value string }{{"package_hash", packageHash}, {"manifest_hash", manifestHash}} {
		fields := strings.Fields(lines[i+1])
		if want.value == "" || len(fields) != 2 || fields[0] != want.label || fields[1] != want.value {
			return verifiedPackage{}, fmt.Errorf("verifier %s does not match the staged package", want.label)
		}
	}
	return verifiedPackage{summary: strings.Join(summary, " "), reviewLine: reviewLine, tier: summary[1]}, nil
}

func verifyAuthorPackage(bin, path, id, version, packageHash, manifestHash string) (verifiedPackage, string, error) {
	verify := func(file string) (verifiedPackage, string, error) {
		return verifyPackageCommand(exec.Command(bin, "plugin", "verify", file), id, version, packageHash, manifestHash)
	}
	v, diag, err := verify(path)
	if err != nil || v.tier != "T2" {
		return v, diag, err
	}
	raw, err := readSigningFile(path, aiiospkg.MaxBundleBytes)
	if err != nil {
		return verifiedPackage{}, diag, err
	}
	dir, err := os.MkdirTemp("", "aiisdk-review-")
	if err != nil {
		return verifiedPackage{}, diag, err
	}
	defer os.RemoveAll(dir)
	snapshot := filepath.Join(dir, "review.aiiospkg")
	if err := os.WriteFile(snapshot, raw, 0600); err != nil {
		return verifiedPackage{}, diag, err
	}
	v, diag, err = verify(snapshot)
	if err != nil {
		return verifiedPackage{}, diag, err
	}
	if v.tier != "T2" {
		return verifiedPackage{}, diag, fmt.Errorf("review tier changed during verification")
	}
	tree, err := aiiospkg.ReadBundle(raw)
	if err != nil {
		return verifiedPackage{}, diag, err
	}
	if err := v.readReview(tree.Files["signatures/certifier.attestation"]); err != nil {
		return verifiedPackage{}, diag, err
	}
	return v, diag, nil
}

func (v *verifiedPackage) readReview(raw []byte) error {
	var att struct {
		Payload struct {
			Reviewed []string `json:"reviewed_capabilities"`
		} `json:"payload"`
	}
	if err := json.Unmarshal(raw, &att); err != nil {
		return err
	}
	caps := att.Payload.Reviewed
	if caps == nil || fmt.Sprintf("reviewed_capabilities %v", caps) != v.reviewLine {
		return fmt.Errorf("verified review does not match the attestation")
	}
	v.reviewed = caps
	return nil
}
