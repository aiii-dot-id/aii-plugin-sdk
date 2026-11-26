package main

import (
	"errors"
	"strings"

	sdk "github.com/aiii-dot-id/aii-plugin-sdk/pkg/aiiosdk"
)

func init() {
	p := sdk.New("com.aiii.test.frame-boundary")
	p.Handle("probe", func(c sdk.Call) (any, error) {
		bound, _ := c.Args().String("bound")
		size := sdk.MaxControlFrameBytes
		switch bound {
		case "below":
			size--
		case "at":
		case "above":
			size++
		default:
			return nil, errors.New("expected a boundary")
		}
		const empty = `{"operation":"kv.get","target":{"key":""}}`
		key := strings.Repeat("k", size-len(empty))
		_, err := sdk.InvokeCall("kv.get", map[string]any{"key": key}, nil)
		if errors.Is(err, sdk.ErrFrameTooLarge) {
			return "oversize", nil
		}
		if denial, ok := sdk.AsDenied(err); ok {
			return denial.ReasonCode, nil
		}
		return nil, errors.New("expected refusal from the kit or the bare worker")
	})
	p.Run()
}

func main() {}
