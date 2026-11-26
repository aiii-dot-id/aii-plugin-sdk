package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestEmbeddingsArgumentContract(t *testing.T) {
	one := strings.Repeat("é", 4096)
	for _, c := range []struct {
		name  string
		raw   string
		count int
	}{
		{"valid", `{"input":["short"]}`, 1},
		{"empty_element", `{"input":[""]}`, 0},
		{"empty_after_valid", `{"input":["short",""]}`, 0},
		{"wrong_type_after_valid", `{"input":["short",12]}`, 0},
		{"wrong_object", `[]`, 0},
		{"absent", `{}`, 0},
		{"empty_list", `{"input":[]}`, 0},
		{"at_batch_limit", `{"input":[` + strings.Repeat(`"x",`, 15) + `"x"]}`, 16},
		{"above_batch_limit", `{"input":[` + strings.Repeat(`"x",`, 16) + `"x"]}`, 0},
		{"at_byte_limit", `{"input":["` + one + `"]}`, 1},
		{"above_byte_limit", `{"input":["` + one + `x"]}`, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			h, err := newHarness([]string{"embeddings"}, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			h.callPolicy = &packageCallPolicy{tier: "T1", surface: []string{kvCapability, embeddingsCapability}}
			raw, rpcError := h.answerEmbeddings(json.RawMessage(c.raw))
			if rpcError != nil {
				t.Fatalf("expected operation result, got %s", rpcError)
			}
			var result struct {
				Status          string
				Reason          string
				OperationResult *struct{ Vectors [][]float32 } `json:"operation_result"`
			}
			if err := json.Unmarshal(raw, &result); err != nil {
				t.Fatal(err)
			}
			if c.count == 0 {
				if result.Status != "denied" || result.Reason != "OPERATION_ARGUMENT_INVALID" || result.OperationResult != nil {
					t.Fatalf("invalid argument: status=%s reason=%s has_result=%v", result.Status, result.Reason, result.OperationResult != nil)
				}
			} else if result.Status != "succeeded" || result.OperationResult == nil || len(result.OperationResult.Vectors) != c.count {
				t.Fatalf("valid input: status=%s, want %d vectors", result.Status, c.count)
			}
		})
	}
}
