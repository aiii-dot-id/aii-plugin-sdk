package aiiosdk

import (
	"encoding/base64"
	"fmt"
	"strconv"
)

func opaqueResultBytes(or Object, kind string) ([]byte, error) {
	if !or.Has("result_encoding") && !or.Has("data_b64") && !or.Has("data_kind") && !or.Has("bytes") {
		return nil, nil
	}
	encoding, _ := or.String("result_encoding")
	actualKind, _ := or.String("data_kind")
	if encoding != "opaque-v1" || actualKind != kind || or.Has("body") || or.Has("value") {
		return nil, fmt.Errorf("aiiosdk: invalid opaque encoding for %s", kind)
	}
	n, err := strconv.ParseUint(string(or.Raw("bytes")), 10, 32)
	if err != nil || n > MaxControlFrameBytes {
		return nil, fmt.Errorf("aiiosdk: invalid opaque byte count for %s", kind)
	}
	payload, ok := or.String("data_b64")
	if !ok || len(payload) != base64.StdEncoding.EncodedLen(int(n)) {
		return nil, fmt.Errorf("aiiosdk: encoded length differs from declared opaque byte count")
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(payload)
	if err != nil || len(raw) != int(n) {
		return nil, fmt.Errorf("aiiosdk: invalid opaque base64 payload")
	}
	return raw, nil
}
