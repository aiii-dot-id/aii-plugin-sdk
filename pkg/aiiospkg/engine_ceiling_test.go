package aiiospkg

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// AN ENGINE FILE IS UNPACKED NO FURTHER THAN THE PACKAGE READER'S CEILING.
// ReadEngineFile bounded the compressed file but hashed every member and
// drained the stream to its end, so a small file that inflated without end
// was read to it. It is now held to the tar
// ceiling ReadBundle keeps, and refused there, naming it. The control half:
// the same engine within the ceiling reads.
func TestAnEngineFileIsUnpackedNoFurtherThanTheCeiling(t *testing.T) {
	var raw bytes.Buffer
	z := gzip.NewWriter(&raw)
	tw := tar.NewWriter(z)
	member := func(name string, body []byte) {
		t.Helper()
		typ, mode := byte(tar.TypeReg), int64(0o644)
		if strings.HasSuffix(name, "/") {
			typ, mode = tar.TypeDir, 0o755
		}
		if err := tw.WriteHeader(&tar.Header{Name: name, Typeflag: typ, Mode: mode, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	member("engine/", nil)
	member("engine/manifest.json", []byte(`{"kind":"engine","id":"org.example.engine","version":"1.0.0"}`))
	member("engine/install-root/weights.bin", make([]byte, 4<<20)) // zeros: kilobytes compressed
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "engine.aiiosengine")
	if err := os.WriteFile(path, raw.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readEngineFile(path, 1<<20); err == nil || !strings.Contains(err.Error(), "unpacks past the 1048576-byte tar ceiling") {
		t.Fatalf("an engine that inflates past the ceiling must be refused there, naming it: %v", err)
	}
	if ef, err := readEngineFile(path, 8<<20); err != nil || ef.ID != "org.example.engine" {
		t.Fatalf("the same engine within the ceiling reads: %+v, %v", ef, err)
	}
	if ef, err := ReadEngineFile(path); err != nil || ef.ID != "org.example.engine" {
		t.Fatalf("the exported reader keeps the package ceiling, far above this engine: %+v, %v", ef, err)
	}
}

// AN ENGINE FILE IS READ AS FAR AS ITS SIZE WHEN OPENED. Past the gzip
// stream the rest of the file was drained into the digest without a bound,
// while the size returned stayed the one first read. Bytes after the stream are now digested only up to
// that size, the digest and the size are of the same bytes, and a file
// that grows while it is read is refused.
func TestAnEngineFileIsReadAsFarAsItsSizeWhenOpened(t *testing.T) {
	var raw bytes.Buffer
	z := gzip.NewWriter(&raw)
	tw := tar.NewWriter(z)
	for _, m := range []struct{ name, body string }{{"engine/", ""}, {"engine/manifest.json", `{"kind":"engine","id":"org.example.engine","version":"1.0.0"}`}} {
		typ, mode := byte(tar.TypeReg), int64(0o644)
		if strings.HasSuffix(m.name, "/") {
			typ, mode = tar.TypeDir, 0o755
		}
		if err := tw.WriteHeader(&tar.Header{Name: m.name, Typeflag: typ, Mode: mode, Size: int64(len(m.body))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(m.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	body := append(raw.Bytes(), "trailing bytes after the stream"...)
	path := filepath.Join(t.TempDir(), "engine.aiiosengine")
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatal(err)
	}
	ef, err := ReadEngineFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(body)
	if ef.Size != int64(len(body)) || ef.SHA256 != "sha256:"+hex.EncodeToString(sum[:]) {
		t.Fatalf("the size and the digest must be of the same bytes: %d %s, want %d sha256:%x", ef.Size, ef.SHA256, len(body), sum)
	}
}
