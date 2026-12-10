package eas

import (
	"reflect"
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
	if len(emb.GetEmbedding()) != 4 || emb.GetEmbeddingSize() != 4 || emb.GetOutputCount() != 1 {
		t.Fatalf("embedding mismatch: %v dim=%d", emb.GetEmbedding(), emb.GetEmbeddingSize())
	}
}

// Public parsers preserve first-entry selection; consumers enforce their own contract.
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
		if emb, ok := ret[0].(*TorchrecEmbeddingResponse); !ok || emb.GetOutputCount() != 2 {
			t.Fatalf("unexpected response or lost output count: %v", ret)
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
		if emb, ok := ret[0].(*TorchrecEmbeddingResponse); !ok || emb.GetOutputCount() != 2 {
			t.Fatalf("unexpected response or lost output count: %v", ret)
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
	if len(rows) != 2 || len(rows[0]) != 2 || rows[1][1] != 0.4 || emb.GetOutputCount() != 1 {
		t.Fatalf("embeddings mismatch: %v", rows)
	}
}

func TestTorchrecResponseFuncSelectionPreservesParsing(t *testing.T) {
	for _, name := range []string{"torchrecEmbeddingResponseFunc", "torchrecMultiEmbeddingResponseFunc"} {
		t.Run(name, func(t *testing.T) {
			r := &EasRequest{serviceName: "test_model"}
			r.SetResponseFunc(name)
			for _, outputs := range []int{1, 2} {
				resp := &easyrec.TorchRecPBResponse{MapOutputs: map[string]*easyrec.ArrayProto{
					"user_emb": guardTestTensor([]int64{1, 2}, []float32{0.1, 0.2}),
				}}
				if outputs == 2 {
					resp.MapOutputs["aux"] = guardTestTensor([]int64{1, 2}, []float32{0.1, 0.2})
				}
				for i := 0; i < 10; i++ {
					ret, err := r.GetResponseFunc()(resp)
					if err != nil || len(ret) != 1 {
						t.Fatalf("response registration changed parsing: ret=%v err=%v", ret, err)
					}
					emb := ret[0].(*TorchrecEmbeddingResponse)
					if emb.GetOutputCount() != outputs {
						t.Fatalf("want %d outputs, got %d", outputs, emb.GetOutputCount())
					}
					if name == "torchrecEmbeddingResponseFunc" {
						if !reflect.DeepEqual(emb.GetEmbedding(), []float32{0.1, 0.2}) {
							t.Fatalf("single vector changed: %v", emb.GetEmbedding())
						}
					} else if !reflect.DeepEqual(emb.GetEmbeddings(), [][]float32{{0.1, 0.2}}) {
						t.Fatalf("multi vector changed: %v", emb.GetEmbeddings())
					}
				}
			}
			if _, err := r.GetResponseFunc()("invalid"); err == nil {
				t.Fatal("response registration swallowed the parser error")
			}
		})
	}
}
