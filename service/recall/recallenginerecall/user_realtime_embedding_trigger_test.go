package recallenginerecall

import (
	"testing"

	"fortio.org/assert"
	"github.com/alibaba/pairec/v2/algorithm"
	"github.com/alibaba/pairec/v2/algorithm/eas"
	"github.com/alibaba/pairec/v2/algorithm/eas/easyrec"
	"github.com/alibaba/pairec/v2/context"
	"github.com/alibaba/pairec/v2/module"
	"github.com/alibaba/pairec/v2/recconf"
)

type stubEmbeddingAlgorithm struct {
	respFuncName string
	pbResp       *easyrec.TorchRecPBResponse
}

func (s *stubEmbeddingAlgorithm) Init(conf *recconf.AlgoConfig) error {
	return nil
}

func (s *stubEmbeddingAlgorithm) Run(algoData interface{}) (interface{}, error) {
	req := &eas.EasRequest{}
	req.SetResponseFunc(s.respFuncName)
	return req.GetResponseFunc()(s.pbResp)
}

func newTestSingleEmbeddingPBResponse(passThrough map[string]string) *easyrec.TorchRecPBResponse {
	return &easyrec.TorchRecPBResponse{
		MapOutputs: map[string]*easyrec.ArrayProto{
			"user_embedding": {
				Dtype:      easyrec.ArrayDataType_DT_FLOAT,
				ArrayShape: &easyrec.ArrayShape{Dim: []int64{1, 3}},
				FloatVal:   []float32{0.1, 0.2, 0.3},
			},
		},
		PassThroughData: passThrough,
	}
}

func newTestMultiEmbeddingPBResponse(passThrough map[string]string) *easyrec.TorchRecPBResponse {
	return &easyrec.TorchRecPBResponse{
		MapOutputs: map[string]*easyrec.ArrayProto{
			"user_embeddings": {
				Dtype:      easyrec.ArrayDataType_DT_FLOAT,
				ArrayShape: &easyrec.ArrayShape{Dim: []int64{1, 2, 2}},
				FloatVal:   []float32{0.1, 0.2, 0.3, 0.4},
			},
		},
		PassThroughData: passThrough,
	}
}

func TestUserRealtimeEmbeddingTriggerBuildAlgoData(t *testing.T) {
	userFeatures := map[string]interface{}{"uid": "user_1", "age": 20}

	t.Run("debug request sets debug level", func(t *testing.T) {
		trigger := &UserRealtimeEmbeddingTrigger{recallAlgoType: eas.Eas_Processor_EASYREC}
		recommendContext := context.NewRecommendContext()
		recommendContext.Debug = true
		recommendContext.RecommendId = "request_1"

		algoData := trigger.buildAlgoData(userFeatures, recommendContext)
		request, ok := algoData.GetFeatures().(*easyrec.PBRequest)
		assert.Equal(t, ok, true)
		assert.Equal(t, request.DebugLevel, int32(realtimeEmbeddingDebugLevel))
		assert.Equal(t, request.MetaData["request_id"], "request_1")
	})

	t.Run("non debug request sets no debug level", func(t *testing.T) {
		trigger := &UserRealtimeEmbeddingTrigger{recallAlgoType: eas.Eas_Processor_EASYREC}
		recommendContext := context.NewRecommendContext()
		recommendContext.RecommendId = "request_2"

		algoData := trigger.buildAlgoData(userFeatures, recommendContext)
		request, ok := algoData.GetFeatures().(*easyrec.PBRequest)
		assert.Equal(t, ok, true)
		assert.Equal(t, request.DebugLevel, int32(0))
		assert.Equal(t, len(request.MetaData), 0)
	})
}

func TestUserRealtimeEmbeddingTriggerIgnoreModelVersion(t *testing.T) {
	const (
		algoSingleVersion      = "test_realtime_emb_single_version"
		algoSingleModelVersion = "test_realtime_emb_single_model_version"
		algoMultiVersion       = "test_realtime_emb_multi_version"
	)

	algorithm.RegisterAlgorithm(algoSingleVersion, &stubEmbeddingAlgorithm{
		respFuncName: "torchrecEmbeddingResponseFunc",
		pbResp: newTestSingleEmbeddingPBResponse(map[string]string{
			"version":       "v1",
			"model_version": "v2",
		}),
	})
	algorithm.RegisterAlgorithm(algoSingleModelVersion, &stubEmbeddingAlgorithm{
		respFuncName: "torchrecEmbeddingResponseFunc",
		pbResp: newTestSingleEmbeddingPBResponse(map[string]string{
			"model_version": "v3",
		}),
	})
	algorithm.RegisterAlgorithm(algoMultiVersion, &stubEmbeddingAlgorithm{
		respFuncName: "torchrecMultiEmbeddingResponseFunc",
		pbResp: newTestMultiEmbeddingPBResponse(map[string]string{
			"model_version": "v4",
		}),
	})

	user := module.NewUser("user_1")
	ctx := context.NewRecommendContext()
	ctx.RecommendId = "req_ignore_model_version"

	t.Run("default passes through version from EAS", func(t *testing.T) {
		recall := NewRecallEngineVectorRecall(nil, recconf.RecallEngineConfig{
			ServiceName: "svc",
			RecallEngineParams: []recconf.RecallEngineParam{{
				Count:       100,
				RecallType:  recconf.RecallEngine_RecallType_Vector,
				RecallName:  "vector_recall",
				TriggerType: "user_realtime_embedding",
				VersionId:   "static_v1",
				UserRealtimeEmbeddingTrigger: recconf.UserRealtimeEmbeddingTriggerConfig{
					RecallAlgo: algoSingleVersion,
				},
			}},
		})

		conf := recall.BuildQueryParams(user, ctx)
		assert.Equal(t, conf.Trigger, "0.1,0.2,0.3")
		assert.Equal(t, conf.Count, 100)
		assert.Equal(t, conf.VersionId, "v1")
	})

	t.Run("default falls back to model_version from EAS", func(t *testing.T) {
		recall := NewRecallEngineVectorRecall(nil, recconf.RecallEngineConfig{
			ServiceName: "svc",
			RecallEngineParams: []recconf.RecallEngineParam{{
				Count:       100,
				RecallType:  recconf.RecallEngine_RecallType_Vector,
				RecallName:  "vector_recall",
				TriggerType: "user_realtime_embedding",
				UserRealtimeEmbeddingTrigger: recconf.UserRealtimeEmbeddingTriggerConfig{
					RecallAlgo: algoSingleModelVersion,
				},
			}},
		})

		conf := recall.BuildQueryParams(user, ctx)
		assert.Equal(t, conf.Trigger, "0.1,0.2,0.3")
		assert.Equal(t, conf.VersionId, "v3")
	})

	t.Run("ignore model version leaves version_id empty when static version not set", func(t *testing.T) {
		recall := NewRecallEngineVectorRecall(nil, recconf.RecallEngineConfig{
			ServiceName: "svc",
			RecallEngineParams: []recconf.RecallEngineParam{{
				Count:       100,
				RecallType:  recconf.RecallEngine_RecallType_Vector,
				RecallName:  "vector_recall",
				TriggerType: "user_realtime_embedding",
				UserRealtimeEmbeddingTrigger: recconf.UserRealtimeEmbeddingTriggerConfig{
					RecallAlgo:         algoSingleVersion,
					IgnoreModelVersion: true,
				},
			}},
		})

		conf := recall.BuildQueryParams(user, ctx)
		assert.Equal(t, conf.Trigger, "0.1,0.2,0.3")
		assert.Equal(t, conf.Count, 100)
		assert.Equal(t, conf.VersionId, "")
	})

	t.Run("ignore model version preserves static version_id", func(t *testing.T) {
		recall := NewRecallEngineVectorRecall(nil, recconf.RecallEngineConfig{
			ServiceName: "svc",
			RecallEngineParams: []recconf.RecallEngineParam{{
				Count:       100,
				RecallType:  recconf.RecallEngine_RecallType_Vector,
				RecallName:  "vector_recall",
				TriggerType: "user_realtime_embedding",
				VersionId:   "static_v1",
				UserRealtimeEmbeddingTrigger: recconf.UserRealtimeEmbeddingTriggerConfig{
					RecallAlgo:         algoSingleModelVersion,
					IgnoreModelVersion: true,
				},
			}},
		})

		conf := recall.BuildQueryParams(user, ctx)
		assert.Equal(t, conf.Trigger, "0.1,0.2,0.3")
		assert.Equal(t, conf.VersionId, "static_v1")
	})

	t.Run("ignore model version works with multi-embedding response", func(t *testing.T) {
		recall := NewRecallEngineVectorRecall(nil, recconf.RecallEngineConfig{
			ServiceName: "svc",
			RecallEngineParams: []recconf.RecallEngineParam{{
				Count:       100,
				RecallType:  recconf.RecallEngine_RecallType_Vector,
				RecallName:  "vector_recall_multi",
				TriggerType: "user_realtime_embedding",
				UserRealtimeEmbeddingTrigger: recconf.UserRealtimeEmbeddingTriggerConfig{
					RecallAlgo:         algoMultiVersion,
					IgnoreModelVersion: true,
				},
			}},
		})

		conf := recall.BuildQueryParams(user, ctx)
		assert.Equal(t, len(conf.Queries), 2)
		assert.Equal(t, conf.Count, 100)
		assert.Equal(t, conf.VersionId, "")
	})

	t.Run("clone with config honors ignore model version", func(t *testing.T) {
		base := NewRecallEngineVectorRecall(nil, recconf.RecallEngineConfig{
			ServiceName: "svc",
			RecallEngineParams: []recconf.RecallEngineParam{{
				Count:       100,
				RecallType:  recconf.RecallEngine_RecallType_Vector,
				RecallName:  "vector_recall",
				TriggerType: "user_realtime_embedding",
				UserRealtimeEmbeddingTrigger: recconf.UserRealtimeEmbeddingTriggerConfig{
					RecallAlgo: algoSingleVersion,
				},
			}},
		})

		cloned := base.CloneWithConfig(map[string]interface{}{
			"Count":       50,
			"TriggerType": "user_realtime_embedding",
			"UserRealtimeEmbeddingTrigger": map[string]interface{}{
				"RecallAlgo":         algoSingleVersion,
				"IgnoreModelVersion": true,
			},
		})

		conf := cloned.BuildQueryParams(user, ctx)
		assert.Equal(t, conf.Trigger, "0.1,0.2,0.3")
		assert.Equal(t, conf.Count, 50)
		assert.Equal(t, conf.VersionId, "")
	})
}
