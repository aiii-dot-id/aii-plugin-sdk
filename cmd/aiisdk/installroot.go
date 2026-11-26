package main

import (
	"bytes"
	"fmt"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/aiii-dot-id/aii-plugin-sdk/pkg/aiiospkg"
)

type memberRole string

const (
	roleInterface     memberRole = "interface's descriptors"
	roleArtifact      memberRole = "variant's artifact"
	roleSettings      memberRole = "settings declaration"
	roleWebhooks      memberRole = "webhook declaration"
	roleSchedule      memberRole = "schedule declaration"
	roleSubscriptions memberRole = "subscription declaration"
	roleAccelerator   memberRole = "accelerator declaration"
	roleModels        memberRole = "model declaration"
	roleEmbeddings    memberRole = "embeddings declaration"
	roleRuntimes      memberRole = "runtime declaration"
	roleSchema        memberRole = "operation schema"
	roleValidation    memberRole = "checks declaration"
	roleRecording     memberRole = "session check's recording"
	roleLicense       memberRole = "license notice"
)

type installRoot struct {
	files map[string][]byte
	held  map[string]heldMember
	dirs  map[string]string
}

type heldMember struct {
	name string
	role memberRole
}

func newInstallRoot() *installRoot {
	return &installRoot{files: map[string][]byte{}, held: map[string]heldMember{}, dirs: map[string]string{}}
}

func memberKey(rel string) string {
	return strings.Map(func(r rune) rune {
		least := r
		for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
			if f < least {
				least = f
			}
		}
		return least
	}, path.Clean(rel))
}

func parentDirs(clean string) []string {
	var dirs []string
	for d := path.Dir(clean); d != "." && d != "/"; d = path.Dir(d) {
		dirs = append([]string{d}, dirs...)
	}
	return dirs
}

func (r *installRoot) stage(rel string, role memberRole, b []byte) error {
	for i := 0; i < len(rel); i++ {
		if rel[i] >= utf8.RuneSelf {
			return fmt.Errorf("install-root member %q, the %s: a name outside ASCII is refused, because macOS and Windows volumes take some different spellings of one Unicode name for one file; use an ASCII name", rel, role)
		}
	}

	if err := aiiospkg.CheckMemberPath(rel); err != nil {
		return fmt.Errorf("the %s: %w", role, err)
	}
	key := memberKey(rel)
	if h, ok := r.held[key]; ok {
		switch {
		case h.name != rel && h.role != role:
			return fmt.Errorf("install-root members %s, the %s, and %s, the %s, are one file where names are compared without case; one path carries one role", h.name, h.role, rel, role)
		case h.role != role:
			return fmt.Errorf("install-root member %s is staged as the %s and again as the %s; one path carries one role", h.name, h.role, role)
		case h.name != rel:
			return fmt.Errorf("install-root members %s and %s, both the %s, are one file where names are compared without case or as cleaned paths; one member has one path", h.name, rel, role)
		case !bytes.Equal(r.files[rel], b):
			return fmt.Errorf("install-root member %s is staged twice as the %s, with different bytes", rel, role)
		}
		return nil
	}
	if spelled, ok := r.dirs[key]; ok {
		return fmt.Errorf("install-root member %s, the %s, is the path of the directory %s; a path is a member or a directory", rel, role, spelled)
	}
	dirs := parentDirs(path.Clean(rel))
	for _, d := range dirs {
		dk := memberKey(d)
		if h, ok := r.held[dk]; ok {
			return fmt.Errorf("install-root member %s, the %s, puts a directory at %s, which holds the %s; a path is a member or a directory", rel, role, h.name, h.role)
		}
		if spelled, ok := r.dirs[dk]; ok && spelled != d {
			return fmt.Errorf("install-root member %s, the %s, names the directory %s, which is %s where names are compared without case; one directory has one spelling", rel, role, d, spelled)
		}
	}
	for _, d := range dirs {
		r.dirs[memberKey(d)] = d
	}
	r.held[key] = heldMember{name: rel, role: role}
	r.files[rel] = b
	return nil
}

func (r *installRoot) heldAt(rel string) (heldMember, bool) {
	h, ok := r.held[memberKey(rel)]
	return h, ok
}

func (r *installRoot) complete() error {
	for rel := range r.files {
		if h, ok := r.held[memberKey(rel)]; !ok || h.name != rel {
			return fmt.Errorf("install-root member %s was staged without a role", rel)
		}
	}
	return nil
}
