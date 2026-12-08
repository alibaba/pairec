package eas

import (
	"testing"

	"github.com/alibaba/pairec/v2/algorithm/eas/easyrec"
)

func guardTestTensor(dim []int64, vals []float32) *easyrec.ArrayProto {
	return &easyrec.ArrayProto{
		Dtype:      easyrec.ArrayDataType_DT_FLOAT,
		ArrayShape: &easyrec.ArrayShape{Dim: dim},
		FloatVal:   vals,
	}
}

// A single DT_FLOAT output keeps parsing into TorchrecEmbeddingResponse.
func TestTorchrecEmbeddingResponseFuncSingleOutput(t *testing.T) {
	resp := &easyrec.TorchRecPBResponse{
		MapOutputs: map[string]*easyrec.ArrayProto{
			"user_tower_emb": guardTestTensor([]int64{1, 4}, []float32{0.1, 0.2, 0.3, 0.4}),
		},
	}
	ret, err := torchrecEmbeddingResponseFunc(resp)
	if err != nil {
		t.Fatal(err)
	}
	emb, ok := ret[0].(*TorchrecEmbeddingResponse)
	if !ok {
		t.Fatalf("unexpected response type %T", ret[0])
	}
	if len(emb.GetEmbedding()) != 4 || emb.GetEmbeddingSize() != 4 {
		t.Fatalf("embedding mismatch: %v dim=%d", emb.GetEmbedding(), emb.GetEmbeddingSize())
	}
}

// Multiple outputs only warn: the legacy first-entry parsing stays intact,
// so the response still parses (which tensor is picked remains random).
func TestTorchrecEmbeddingResponseFuncKeepsLegacyOnMultipleOutputs(t *testing.T) {
	resp := &easyrec.TorchRecPBResponse{
		MapOutputs: map[string]*easyrec.ArrayProto{
			"user_tower_emb": guardTestTensor([]int64{1, 4}, []float32{0.1, 0.2, 0.3, 0.4}),
			"aux_logits":     guardTestTensor([]int64{1, 2}, []float32{9, 9}),
		},
	}
	for i := 0; i < 10; i++ {
		ret, err := torchrecEmbeddingResponseFunc(resp)
		if err != nil {
			t.Fatalf("legacy behavior must be preserved, got error: %v", err)
		}
		if _, ok := ret[0].(*TorchrecEmbeddingResponse); !ok {
			t.Fatalf("unexpected response type %T", ret[0])
		}
	}
}

func TestTorchrecMultiEmbeddingResponseFuncKeepsLegacyOnMultipleOutputs(t *testing.T) {
	resp := &easyrec.TorchRecPBResponse{
		MapOutputs: map[string]*easyrec.ArrayProto{
			"user_tower_emb": guardTestTensor([]int64{1, 2, 2}, []float32{0.1, 0.2, 0.3, 0.4}),
			"aux_logits":     guardTestTensor([]int64{1, 2}, []float32{9, 9}),
		},
	}
	for i := 0; i < 10; i++ {
		ret, err := torchrecMultiEmbeddingResponseFunc(resp)
		if err != nil {
			t.Fatalf("legacy behavior must be preserved, got error: %v", err)
		}
		if _, ok := ret[0].(*TorchrecEmbeddingResponse); !ok {
			t.Fatalf("unexpected response type %T", ret[0])
		}
	}
}

// The single-output multi-embedding path stays intact: [1,K,D] yields K rows.
func TestTorchrecMultiEmbeddingResponseFuncSingleOutput(t *testing.T) {
	resp := &easyrec.TorchRecPBResponse{
		MapOutputs: map[string]*easyrec.ArrayProto{
			"user_tower_emb": guardTestTensor([]int64{1, 2, 2}, []float32{0.1, 0.2, 0.3, 0.4}),
		},
	}
	ret, err := torchrecMultiEmbeddingResponseFunc(resp)
	if err != nil {
		t.Fatal(err)
	}
	emb, ok := ret[0].(*TorchrecEmbeddingResponse)
	if !ok {
		t.Fatalf("unexpected response type %T", ret[0])
	}
	rows := emb.GetEmbeddings()
	if len(rows) != 2 || len(rows[0]) != 2 || rows[1][1] != 0.4 {
		t.Fatalf("embeddings mismatch: %v", rows)
	}
}