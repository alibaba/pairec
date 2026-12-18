package general_rank

import (
	"testing"
	"time"

	"github.com/alibaba/pairec/v2/context"
	"github.com/alibaba/pairec/v2/module"
	"github.com/aliyun/aliyun-pairec-config-go-sdk/v2/common"
	"github.com/aliyun/aliyun-pairec-config-go-sdk/v2/model"
)

type consistencyTestParams map[string]any

func (p consistencyTestParams) GetParameter(name string) any { return p[name] }

func consistencyTestJob(id int, service string) *model.FeatureConsistencyJob {
	now := time.Now().Unix()
	return &model.FeatureConsistencyJob{
		JobId: id, StartTime: now - 60, EndTime: now + 60, Status: common.Feature_Consistency_Job_State_RUNNING,
		SampleRate: 100, SkipFeatureReply: true, EasModelServiceName: service,
	}
}

func TestSkipBackflowCarriesAlgoNameWithoutMutatingUser(t *testing.T) {
	previousBackflow := backflowFeatureConsistencyData
	t.Cleanup(func() { backflowFeatureConsistencyData = previousBackflow })

	records := make(map[string]model.FeatureConsistencyBackflowData)
	backflowFeatureConsistencyData = func(data *model.FeatureConsistencyBackflowData) (any, error) {
		records[data.FeatureConsistencyCheckJobConfigId] = *data
		return nil, nil
	}

	ctx := &context.RecommendContext{
		RecommendId: "req-1",
		Param:       consistencyTestParams{"scene": "feed"},
	}
	service := &FeatureConsistencyJobService{}

	user := module.NewUser("user")
	user.AddProperty("uid", "user-1")
	items := []*module.Item{module.NewItem("item-1")}

	sample := consistencyTestJob(3, "sample_model")
	sample.ModelType = "rank_sample"
	service.logSkipFeatureReplyJobs(user, items, ctx, map[string]*model.FeatureConsistencyJob{
		"coarse_a": consistencyTestJob(1, "model_a"),
		"coarse_b": consistencyTestJob(2, "model_b"),
		"sample":   sample,
	})

	if len(records) != 2 {
		t.Fatalf("backflow records count = %d, want 2 (rank_sample must not backflow): %+v", len(records), records)
	}
	userProps := user.MakeUserFeatures2()
	if got := userProps["_algo_"]; got != nil {
		t.Fatalf("shared user must not be mutated with _algo_: %v", got)
	}
	if got := userProps["_module_"]; got != nil {
		t.Fatalf("shared user must not be mutated with _module_: %v", got)
	}

	for jobID, wantAlgo := range map[string]string{"1": "coarse_a", "2": "coarse_b"} {
		rec, ok := records[jobID]
		if !ok {
			t.Fatalf("missing backflow record for job %s", jobID)
		}
		var userFeatures map[string]struct {
			Type  string `json:"type"`
			Value any    `json:"value"`
		}
		if err := json.Unmarshal([]byte(rec.UserFeatures), &userFeatures); err != nil {
			t.Fatalf("unmarshal UserFeatures for job %s failed: %v", jobID, err)
		}
		if got := userFeatures["_algo_"]; got.Type != "string" || got.Value != wantAlgo {
			t.Fatalf("job %s backflow _algo_ = %+v, want {Type:string Value:%s}", jobID, got, wantAlgo)
		}
		if got := userFeatures["_module_"]; got.Type != "string" || got.Value != "general_rank" {
			t.Fatalf("job %s backflow _module_ = %+v, want {Type:string Value:general_rank}", jobID, got)
		}
		if got := userFeatures["uid"]; got.Type != "string" || got.Value != "user-1" {
			t.Fatalf("job %s backflow uid = %+v, want {Type:string Value:user-1}", jobID, got)
		}
	}
}
