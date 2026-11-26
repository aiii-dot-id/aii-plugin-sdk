//go:build e2e

package e2e

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestWASMHostCallFrameBoundary(t *testing.T) {
	module := filepath.Join(t.TempDir(), "boundary.wasm")
	build := exec.Command(findTinygo(t), "build", "-target=wasm-unknown", "-scheduler=none", "-gc=conservative", "-no-debug", "-o", module, "./testdata/frame-boundary")
	build.Env = append(os.Environ(), "GOFLAGS=-buildvcs=false")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build boundary guest: %v\n%s", err, out)
	}
	worker := startOracle(t, buildWorker(t), module)
	for _, tc := range []struct{ bound, want string }{
		{"below", "POLICY_DENY"}, {"at", "POLICY_DENY"}, {"above", "oversize"}, {"at", "POLICY_DENY"},
	} {
		req := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"invoke.call","params":{"operation":"probe","arguments":{"bound":%q}}}`, tc.bound)
		reply := worker.roundTrip(t, []byte(req))
		result, _ := decodeResponse(t, reply, "1")
		if result.Status != "succeeded" || string(result.OperationResult) != fmt.Sprintf("%q", tc.want) {
			t.Fatalf("%s: want %q, got %s", tc.bound, tc.want, reply)
		}
	}
}
