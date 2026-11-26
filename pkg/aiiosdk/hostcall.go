package aiiosdk

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"
)

type InvokeResult struct {
	Status string

	OperationResult json.RawMessage

	Reason     string
	ReasonCode string

	ExternalReceipt json.RawMessage

	ReceiptTime time.Time

	Raw json.RawMessage
}

func (r *InvokeResult) Succeeded() bool { return r.Status == "succeeded" }

func InvokeCall(operation string, target, arguments any) (*InvokeResult, error) {
	return invokeCall(operation, target, arguments, false)
}

func invokeCall(operation string, target, arguments any, acceptOpaque bool) (*InvokeResult, error) {
	if operation == "" {
		return nil, fmt.Errorf("aiiosdk: InvokeCall requires an operation")
	}

	params := appendJSONString([]byte(`{"operation":`), operation)
	if target != nil {
		raw, err := marshalValue(target)
		if err != nil {
			return nil, fmt.Errorf("aiiosdk: marshal target: %w", err)
		}
		params = append(params, `,"target":`...)
		params = append(params, raw...)
	}
	if arguments != nil {
		raw, err := marshalValue(arguments)
		if err != nil {
			return nil, fmt.Errorf("aiiosdk: marshal arguments: %w", err)
		}
		params = append(params, `,"arguments":`...)
		params = append(params, raw...)
	}
	if acceptOpaque {
		params = append(params, `,"accept_result_encoding":"opaque-v1"`...)
	}
	params = append(params, '}')
	if len(params) > MaxControlFrameBytes {
		return nil, ErrFrameTooLarge
	}

	reply, err := hostInvokeCallRaw(params)
	if err != nil {
		if acceptOpaque && errors.Is(err, ErrOutcomeUnknown) {
			return nil, unreadableBufferedReply(operation, err)
		}
		return nil, err
	}
	if len(reply) > MaxControlFrameBytes {
		if acceptOpaque {
			return nil, unreadableBufferedReply(operation, ErrFrameTooLarge)
		}
		return nil, ErrFrameTooLarge
	}
	res, err := decodeHostReply(reply)
	if acceptOpaque && res == nil && err != nil {
		if _, denied := AsDenied(err); !denied {
			return nil, unreadableBufferedReply(operation, err)
		}
	}
	return res, err
}

func hostErrorShape(members []member) bool {
	return memberByKey(members, "code") != nil && memberByKey(members, "message") != nil &&
		memberByKey(members, "status") == nil && memberByKey(members, "ok") == nil && memberByKey(members, "success") == nil
}

func decodeHostReply(reply []byte) (*InvokeResult, error) {
	if len(reply) == 0 {
		return nil, fmt.Errorf("aiiosdk: host returned an empty reply")
	}

	if err := ValidateStrict(reply); err != nil {
		return nil, fmt.Errorf("aiiosdk: host reply outside the strict JSON domain")
	}
	members, isObject := objectMembers(reply)
	if !isObject {
		return nil, fmt.Errorf("aiiosdk: host reply is not a JSON object")
	}

	statusRaw := memberByKey(members, "status")
	okRaw := memberByKey(members, "ok")
	successRaw := memberByKey(members, "success")

	if hostErrorShape(members) {
		code, err := strconv.Atoi(string(memberByKey(members, "code")))
		if err != nil {
			return nil, fmt.Errorf("aiiosdk: error object code is not an integer")
		}
		msg, ok := decodeJSONString(memberByKey(members, "message"))
		if !ok {
			return nil, fmt.Errorf("aiiosdk: error object message is not a string")
		}
		d := &Denied{Code: code, Message: msg}
		if dataMembers, ok := objectMembers(memberByKey(members, "data")); ok {

			if rc, ok := decodeJSONString(memberByKey(dataMembers, "reasonCode")); ok {
				d.ReasonCode = rc
			} else if rc, ok := decodeJSONString(memberByKey(dataMembers, "reason_code")); ok {
				d.ReasonCode = rc
			}
			if at, ok := decodeJSONString(memberByKey(dataMembers, "denied_at")); ok {
				d.DeniedAt = at
			}
		}
		return nil, d
	}

	status, _ := decodeJSONString(statusRaw)
	if statusRaw != nil && status == "" {
		return nil, fmt.Errorf("aiiosdk: host reply status is not a non-empty string")
	}
	for _, b := range [][]byte{okRaw, successRaw} {
		if b != nil && string(b) != "true" && string(b) != "false" {
			return nil, fmt.Errorf("aiiosdk: host reply success boolean is not a boolean")
		}
	}
	if statusRaw == nil && okRaw == nil && successRaw == nil {
		return nil, fmt.Errorf("aiiosdk: host reply states no outcome (no status, ok or success member)")
	}

	res := &InvokeResult{Raw: cloneBytes(reply), Status: status}
	res.OperationResult = cloneBytes(memberByKey(members, "operation_result"))
	res.ExternalReceipt = cloneBytes(memberByKey(members, "external_receipt"))
	if at, ok := receiptTime(res.ExternalReceipt); ok {
		res.ReceiptTime = at
		lastHostTime.Store(at.UnixNano())
	}
	if r, ok := decodeJSONString(memberByKey(members, "reason")); ok {
		res.Reason = r
	}
	if rc, ok := decodeJSONString(memberByKey(members, "reasonCode")); ok {
		res.ReasonCode = rc
	} else if rc, ok := decodeJSONString(memberByKey(members, "reason_code")); ok {
		res.ReasonCode = rc
	}
	if res.Status == "" {

		if string(okRaw) == "false" || string(successRaw) == "false" {
			res.Status = "failed"
		} else {
			res.Status = "succeeded"
		}
	}
	if res.Status != "succeeded" {

		reason := res.Reason
		if reason == "" || reason == res.ReasonCode {
			if detail, ok := Object(res.ExternalReceipt).String("detail"); ok && detail != "" {
				reason = detail
			}
		}
		return res, &OperationError{Status: res.Status, ReasonCode: res.ReasonCode, Reason: reason}
	}
	return res, nil
}

type KVClient struct{}

var KV KVClient

type KVPutResult struct {
	Stored     bool
	Key        string
	ValueBytes int
	Scope      string
}

func (KVClient) Put(key, value string) (KVPutResult, error) {
	var out KVPutResult
	res, err := InvokeCall("kv.put",
		map[string]any{"key": key},
		map[string]any{"value": value})
	if err != nil {
		return out, err
	}
	or := Object(res.OperationResult)
	out.Stored, _ = or.Bool("stored")
	out.Key, _ = or.String("key")
	if n, ok := or.Int("value_bytes"); ok {
		out.ValueBytes = int(n)
	}
	out.Scope, _ = or.String("scope")
	return out, nil
}

func (KVClient) Get(key string) (string, bool, error) {
	res, err := invokeCall("kv.get", map[string]any{"key": key}, nil, true)
	if err != nil {
		if oe, ok := asOperationError(err); ok && oe.ReasonCode == "KV_NOT_FOUND" {
			return "", false, nil
		}
		return "", false, err
	}
	or := Object(res.OperationResult)
	data, err := opaqueResultBytes(or, "kv_value")
	if err != nil {
		return "", false, err
	}
	if data != nil {
		return string(data), true, nil
	}
	value, ok := or.String("value")
	if !ok {
		return "", false, fmt.Errorf("aiiosdk: kv.get result carries no value string")
	}
	return value, true, nil
}

func (KVClient) Delete(key string) (bool, error) {
	res, err := InvokeCall("kv.delete", map[string]any{"key": key}, nil)
	if err != nil {
		return false, err
	}
	deleted, _ := Object(res.OperationResult).Bool("deleted")
	return deleted, nil
}

func (KVClient) List(prefix string, limit int) ([]string, bool, error) {
	target := map[string]any{"prefix": prefix}
	var args map[string]any
	if limit > 0 {
		args = map[string]any{"limit": limit}
	}
	res, err := InvokeCall("kv.list", target, args)
	if err != nil {
		return nil, false, err
	}
	or := Object(res.OperationResult)
	keys, ok := or.StringArray("keys")
	if !ok {
		return nil, false, fmt.Errorf("aiiosdk: kv.list result carries no keys array")
	}
	more, _ := or.Bool("truncated")
	return keys, more, nil
}

type EmbeddingsClient struct{}

var Embeddings EmbeddingsClient

type EmbeddingsResult struct {
	Model      string
	Dimensions int
	Vectors    [][]float32
}

func (EmbeddingsClient) Create(inputs []string) (EmbeddingsResult, error) {
	var out EmbeddingsResult
	res, err := InvokeCall("embeddings.create", nil, map[string]any{"input": inputs})
	if err != nil {
		return out, err
	}
	or := Object(res.OperationResult)
	out.Model, _ = or.String("model")
	if n, ok := or.Int("dimensions"); ok {
		out.Dimensions = int(n)
	}
	vectors, ok := or.FloatMatrix("vectors")
	if !ok {
		return out, fmt.Errorf("aiiosdk: embeddings.create result carries no vectors")
	}
	out.Vectors = vectors
	return out, nil
}

type HTTPClient struct{}

var HTTP HTTPClient

const CredentialPlaceholder = "{credential}"

type HTTPOptions struct {
	TimeoutMS int

	AuthProfile string

	Body string

	ContentType string

	Headers map[string]string

	FollowRedirects *bool

	Idempotent bool
}

func (o *HTTPOptions) args(stream bool) map[string]any {
	args := map[string]any{}
	if o != nil {
		if o.TimeoutMS > 0 {
			args["timeout_ms"] = o.TimeoutMS
		}
		if o.AuthProfile != "" {
			args["auth_profile"] = o.AuthProfile
		}
		if o.Body != "" || o.ContentType != "" {
			args["body"] = o.Body
			args["content_type"] = o.ContentType
		}
		if len(o.Headers) > 0 {
			hs := map[string]any{}
			for k, v := range o.Headers {
				hs[k] = v
			}
			args["headers"] = hs
		}
		if o.FollowRedirects != nil {
			args["follow_redirects"] = *o.FollowRedirects
		}
		if o.Idempotent {
			args["idempotent"] = true
		}
	}
	if stream {
		args["stream"] = true
	}
	return args
}

type HTTPResult struct {
	Status      int
	ContentType string
	Location    string
	Body        json.RawMessage

	OpaqueBody []byte

	Effect string

	RetryAfterS *int64
}

func (c HTTPClient) Get(url string, opts *HTTPOptions) (HTTPResult, error) {
	return c.do("http.get", url, opts)
}

func (c HTTPClient) Post(url string, opts *HTTPOptions) (HTTPResult, error) {
	return c.do("http.post", url, opts)
}

func (c HTTPClient) Put(url string, opts *HTTPOptions) (HTTPResult, error) {
	return c.do("http.put", url, opts)
}

func (c HTTPClient) Patch(url string, opts *HTTPOptions) (HTTPResult, error) {
	return c.do("http.patch", url, opts)
}

func (c HTTPClient) Delete(url string, opts *HTTPOptions) (HTTPResult, error) {
	return c.do("http.delete", url, opts)
}

func (HTTPClient) do(op, url string, opts *HTTPOptions) (HTTPResult, error) {
	var out HTTPResult
	res, err := invokeCall(op, map[string]any{"url": url}, opts.args(false), true)
	if res != nil && len(res.OperationResult) > 0 {
		or := Object(res.OperationResult)
		if n, ok := or.Int("http_status"); ok {
			out.Status = int(n)
		}
		out.ContentType, _ = or.String("content_type")
		out.Location, _ = or.String("location")
		if n, ok := or.Int("retry_after_s"); ok && n >= 0 {
			out.RetryAfterS = &n
		}
		out.Body = or.Raw("body")
	}
	if res != nil && len(res.ExternalReceipt) > 0 {
		out.Effect, _ = Object(res.ExternalReceipt).String("effect")
	}
	if res != nil {
		if oe, ok := AsOperationError(err); ok && oe.Status == "failed" && out.Status < 400 && out.Effect == "performed" &&
			(oe.ReasonCode == "RESULT_ENCODING_UNSUPPORTED" || oe.ReasonCode == "NET_RESPONSE_TOO_LARGE") {

			err = unreadableBufferedReply(op, err)
		}
		data, decodeErr := opaqueResultBytes(Object(res.OperationResult), "http_body")
		if decodeErr != nil {
			out.Body = nil
			if err != nil {
				return out, fmt.Errorf("%s: %w", decodeErr, err)
			}
			return out, unreadableBufferedReply(op, decodeErr)
		}
		if data == nil && err == nil && out.Body == nil {
			return out, unreadableBufferedReply(op, fmt.Errorf("aiiosdk: buffered HTTP response carries no body"))
		}
		if data != nil {
			out.OpaqueBody = data
			out.Body = json.RawMessage("null")
			if ValidateStrict(data) == nil {
				out.Body = data
			}
		}
	}
	return out, err
}

type unreadableMutationError struct{ cause error }

func (e *unreadableMutationError) Error() string {
	return "aiiosdk: mutation outcome unavailable from host reply; check before retrying: " + e.cause.Error()
}
func (e *unreadableMutationError) Unwrap() error { return e.cause }

func unreadableBufferedReply(operation string, cause error) error {
	switch operation {
	case "http.post", "http.put", "http.patch", "http.delete":
		return &unreadableMutationError{cause}
	default:
		return fmt.Errorf("aiiosdk: operation outcome unavailable from host reply: %w", cause)
	}
}

func EffectUnknown(err error) bool {
	for e := err; e != nil; e = unwrapOnce(e) {
		switch v := e.(type) {
		case *unreadableMutationError:
			return true
		case *OperationError:
			return v.ReasonCode == "NET_EFFECT_UNKNOWN"
		}
	}
	return false
}

type HTTPStream struct {
	id string

	Status      int
	ContentType string
	Location    string

	ChunkMax int
	Total    int
	Chunks   int
	done     bool
}

func (HTTPClient) Stream(method, url string, opts *HTTPOptions) (*HTTPStream, error) {
	var op string
	switch method {
	case "GET":
		op = "http.get"
	case "POST":
		op = "http.post"
	case "PUT":
		op = "http.put"
	case "PATCH":
		op = "http.patch"
	case "DELETE":
		op = "http.delete"
	default:
		return nil, fmt.Errorf("aiiosdk: Stream method must be GET, POST, PUT, PATCH or DELETE, got %q", method)
	}
	res, err := InvokeCall(op, map[string]any{"url": url}, opts.args(true))
	if err != nil {
		return nil, err
	}
	or := Object(res.OperationResult)
	id, ok := or.String("stream_id")
	if !ok || id == "" {
		return nil, fmt.Errorf("aiiosdk: the host answered whole, not as a stream")
	}
	s := &HTTPStream{id: id}
	if n, ok := or.Int("http_status"); ok {
		s.Status = int(n)
	}
	if n, ok := or.Int("chunk_max_bytes"); ok {
		s.ChunkMax = int(n)
	}
	s.ContentType, _ = or.String("content_type")
	s.Location, _ = or.String("location")
	return s, nil
}

func (s *HTTPStream) Next() (chunk []byte, done bool, err error) {
	if s.done {
		return nil, true, nil
	}
	res, err := InvokeCall("http.read", map[string]any{"stream_id": s.id}, nil)
	if res != nil && len(res.OperationResult) > 0 {
		or := Object(res.OperationResult)
		if b64, ok := or.String("data_b64"); ok && b64 != "" {
			decoded, derr := base64.StdEncoding.DecodeString(b64)
			if derr != nil {

				s.done = true
				return nil, true, fmt.Errorf("aiiosdk: http.read answered a chunk that is not base64: %w", derr)
			}
			chunk = decoded
		}
		if d, ok := or.Bool("done"); ok {
			done = d
		}
		if n, ok := or.Int("total_bytes"); ok {
			s.Total = int(n)
		}
		if n, ok := or.Int("seq"); ok {
			s.Chunks = int(n)
		}
	}
	if err != nil {
		done = true
	}
	if done {
		s.done = true
	}
	return chunk, done, err
}

func (s *HTTPStream) Close() error {
	if s.done {
		return nil
	}
	s.done = true
	_, err := InvokeCall("http.close", map[string]any{"stream_id": s.id}, nil)
	return err
}

func (s *HTTPStream) ReadAll(limit int) ([]byte, error) {
	var out []byte
	for {
		chunk, done, err := s.Next()
		out = append(out, chunk...)
		if err != nil {
			return out, err
		}
		if limit > 0 && len(out) > limit {
			_ = s.Close()
			return out, fmt.Errorf("aiiosdk: stream exceeds the %d-byte limit this plugin set", limit)
		}
		if done {
			return out, nil
		}
	}
}

func asOperationError(err error) (*OperationError, bool) {
	for e := err; e != nil; e = unwrapOnce(e) {
		if oe, ok := e.(*OperationError); ok {
			return oe, true
		}
	}
	return nil, false
}

func AsDenied(err error) (*Denied, bool) {
	for e := err; e != nil; e = unwrapOnce(e) {
		if d, ok := e.(*Denied); ok {
			return d, true
		}
	}
	return nil, false
}

func AsOperationError(err error) (*OperationError, bool) { return asOperationError(err) }
