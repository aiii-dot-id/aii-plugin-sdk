//go:build !wasm_unknown

package aiiosdk

import (
	"fmt"
	"io"
	"os"
	"runtime/debug"
	"strconv"
	"strings"
	"sync/atomic"
	"unicode"
)

var nativeTransport atomic.Pointer[stdioTransport]

type stdioTransport struct {
	in     io.Reader
	out    io.Writer
	nextID atomic.Uint64
}

func (p *Plugin) Serve(readyMark string) error {
	if describeAsked() {
		return p.writeDescriptors(os.Stdout)
	}
	return p.serve(os.Stdin, os.Stdout, os.Stderr, readyMark)
}

const DescribeEnv = "AIISDK_DESCRIBE"

func describeAsked() bool { return os.Getenv(DescribeEnv) == "1" }

func (p *Plugin) writeDescriptors(w io.Writer) error {
	out, err := p.DescriptorsJSON()
	if err != nil {
		return err
	}
	_, err = w.Write(out)
	return err
}

type ReadyReport struct {
	ModelsLoaded int
	Accelerator  string
	ProbeMS      int
}

func ReadyLine(mark string, r ReadyReport) string {
	return fmt.Sprintf("%s event=ready models_loaded=%d accelerator=%s probe_ms=%d sdk=%s", mark, r.ModelsLoaded, r.Accelerator, r.ProbeMS, kitVersion(debug.ReadBuildInfo()))
}

const kitModule = "github.com/aiii-dot-id/aii-plugin-sdk"

func kitVersion(bi *debug.BuildInfo, ok bool) string {
	if !ok || bi == nil {
		return "unknown"
	}
	m := &bi.Main
	if m.Path != kitModule {
		m = nil
		for _, d := range bi.Deps {
			if d.Path == kitModule {
				m = d
				break
			}
		}
	}
	if m == nil {
		return "unknown"
	}
	v := m.Version
	if r := m.Replace; r != nil {
		v = "(devel)"
		if r.Version != "" && r.Version != "(devel)" {
			v = r.Path + "@" + r.Version
		}
	}
	if v == "" || strings.ContainsFunc(v, unicode.IsSpace) {
		return "unknown"
	}
	return v
}

func (p *Plugin) ServeReady(mark string, r ReadyReport) error {
	if describeAsked() {
		return p.writeDescriptors(os.Stdout)
	}
	return p.serve(os.Stdin, os.Stdout, os.Stderr, ReadyLine(mark, r))
}

func (p *Plugin) serve(in io.Reader, out, errw io.Writer, readyMark string) error {
	t := &stdioTransport{in: in, out: out}
	if !nativeTransport.CompareAndSwap(nil, t) {
		return fmt.Errorf("aiiosdk: Serve called twice; one process carries one plugin")
	}
	defer nativeTransport.Store(nil)

	if readyMark != "" {

		if _, err := fmt.Fprintf(errw, "%s\n", readyMark); err != nil {
			return fmt.Errorf("aiiosdk: announce readiness: %w", err)
		}
	}

	for {
		frame, err := ReadFrame(in, MaxControlFrameBytes)
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("aiiosdk: read frame: %w", err)
		}

		reply := p.respond(frame)
		if len(reply) == 0 {

			reply = errorResponse(bestEffortID(frame), codeInternal, msgNotRegistered, reasonNotRegistered)
		}
		if err := WriteFrame(out, reply, MaxControlFrameBytes); err != nil {
			return fmt.Errorf("aiiosdk: write reply: %w", err)
		}
	}
}

func (t *stdioTransport) hostInvokeNative(params []byte) ([]byte, error) {
	id := t.nextID.Add(1)
	req := append([]byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"invoke.call","params":`, id)), params...)
	req = append(req, '}')
	w := frameWriteCount{out: t.out}
	err := WriteFrame(&w, req, MaxControlFrameBytes)
	if w.n != FrameHeaderBytes+len(req) {
		return nil, fmt.Errorf("aiiosdk: write hostcall: %w", err)
	}
	var reply []byte
	if err == nil {
		reply, err = t.readHostReply(id)
	}
	if err != nil {

		return nil, &hostCallError{msg: err.Error(), outcome: ErrOutcomeUnknown, cause: err}
	}
	return reply, nil
}

type frameWriteCount struct {
	out io.Writer
	n   int
}

func (w *frameWriteCount) Write(p []byte) (int, error) {
	n, err := w.out.Write(p)
	w.n += n
	if err == nil && n != len(p) {
		err = io.ErrShortWrite
	}
	return n, err
}

func (t *stdioTransport) readHostReply(id uint64) ([]byte, error) {
	frame, err := ReadFrame(t.in, MaxControlFrameBytes)
	if err != nil {
		return nil, fmt.Errorf("aiiosdk: read hostcall reply: %w", err)
	}

	if err := ValidateStrict(frame); err != nil {
		return nil, fmt.Errorf("aiiosdk: invalid hostcall reply envelope: %w", err)
	}
	m, ok := objectMembers(frame)
	if !ok {
		return nil, fmt.Errorf("aiiosdk: hostcall reply is not an object")
	}
	version, _ := decodeJSONString(memberByKey(m, "jsonrpc"))
	if version != "2.0" || memberByKey(m, "method") != nil {
		return nil, fmt.Errorf("aiiosdk: expected a JSON-RPC 2.0 response to the hostcall")
	}
	rawID := memberByKey(m, "id")
	gotID, err := strconv.ParseUint(string(rawID), 10, 64)
	if err != nil || gotID != id {
		return nil, fmt.Errorf("aiiosdk: hostcall reply id %s does not match request %d", rawID, id)
	}
	result, rpcError := memberByKey(m, "result"), memberByKey(m, "error")
	if (result == nil) == (rpcError == nil) {
		return nil, fmt.Errorf("aiiosdk: hostcall reply must have exactly one result or error")
	}
	value := result
	if rpcError != nil {
		value = rpcError
	}
	fields, ok := objectMembers(value)
	if !ok || hostErrorShape(fields) != (rpcError != nil) {
		return nil, fmt.Errorf("aiiosdk: hostcall reply value does not match its result or error member")
	}
	return value, nil
}
