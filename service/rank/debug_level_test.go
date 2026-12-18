package rank

import (
	"encoding/json"
	"math"
	"sync"
	"testing"
	"time"

	"github.com/alibaba/pairec/v2/algorithm/eas"
	"github.com/alibaba/pairec/v2/algorithm/eas/easyrec"
	"github.com/alibaba/pairec/v2/context"
	"github.com/alibaba/pairec/v2/module"
	"github.com/alibaba/pairec/v2/recconf"
	"github.com/aliyun/aliyun-pairec-config-go-sdk/v2/common"
	"github.com/aliyun/aliyun-pairec-config-go-sdk/v2/model"
)

func TestResolveDebugLevel(t *testing.T) {
	cases := []struct {
		name         string
		requestLevel int
		want         int
	}{
		{"unset keeps default", 0, DefaultDebugLevel},
		{"negative keeps default", -1, DefaultDebugLevel},
		{"features without prediction", 1, 1},
		{"features and tensors with prediction", 2, 2},
		{"output features without prediction", 3, 3},
		{"save prediction request", DefaultDebugLevel, DefaultDebugLevel},
		{"vector recall debug", 102, 102},
		{"per stage prediction time", 903, 903},
		{"missing feature fields log", 904, 904},
		{"undocumented level keeps default", 6, DefaultDebugLevel},
		{"unknown level keeps default", 4, DefaultDebugLevel},
		{"max int32 keeps default", math.MaxInt32, DefaultDebugLevel},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := ResolveDebugLevel(c.requestLevel); got != c.want {
				t.Fatalf("ResolveDebugLevel(%d) = %d, want %d", c.requestLevel, got, c.want)
			}
		})
	}
}

func TestEasyrecAlgoDataGeneratorDebugLevel(t *testing.T) {
	newGenerator := func() *EasyrecAlgoDataGenerator {
		generator := NewEasyrecAlgoDataGenerator(nil)
		generator.SetItemFeatures(nil)
		generator.AddFeatures(module.NewItem("item_1"), map[string]interface{}{"price": 1.5},
			map[string]interface{}{"uid": "user_1"})
		return generator
	}
	meta := map[string]string{"request_id": "request_1"}

	t.Run("normal request keeps debug level and meta unset", func(t *testing.T) {
		request := newGenerator().GeneratorAlgoData().GetFeatures().(*easyrec.PBRequest)
		if request.DebugLevel != 0 {
			t.Fatalf("debug_level = %d, want 0", request.DebugLevel)
		}
		if len(request.MetaData) != 0 {
			t.Fatalf("meta_data = %v, want empty", request.MetaData)
		}
	})

	t.Run("debug request carries request level and request id", func(t *testing.T) {
		level := ResolveDebugLevel(2)
		request := newGenerator().GeneratorAlgoDataDebugWithLevel(level, meta).GetFeatures().(*easyrec.PBRequest)
		if request.DebugLevel != int32(2) {
			t.Fatalf("debug_level = %d, want 2", request.DebugLevel)
		}
		if request.MetaData["request_id"] != "request_1" {
			t.Fatalf("meta_data = %v, want request_id=request_1", request.MetaData)
		}
	})

	t.Run("debug request with undocumented level keeps default", func(t *testing.T) {
		level := ResolveDebugLevel(6)
		request := newGenerator().GeneratorAlgoDataDebugWithLevel(level, meta).GetFeatures().(*easyrec.PBRequest)
		if request.DebugLevel != int32(DefaultDebugLevel) {
			t.Fatalf("debug_level = %d, want %d", request.DebugLevel, DefaultDebugLevel)
		}
	})

	t.Run("debug request without request level keeps default", func(t *testing.T) {
		level := ResolveDebugLevel(0)
		request := newGenerator().GeneratorAlgoDataDebugWithLevel(level, meta).GetFeatures().(*easyrec.PBRequest)
		if request.DebugLevel != int32(DefaultDebugLevel) {
			t.Fatalf("debug_level = %d, want %d", request.DebugLevel, DefaultDebugLevel)
		}
	})
}

func TestSkipFeatureReplyJobsAreLocalAndPreserveDebug(t *testing.T) {
	ctx := context.NewRecommendContext()
	ctx.Config = &recconf.RecommendConfig{AlgoConfs: []recconf.AlgoConfig{
		consistencyTestAlgo("coarse", "coarse_model"), consistencyTestAlgo("fine", "fine_model"),
	}}
	coarseJob := consistencyTestJob(1, "coarse_model")
	fineJob := consistencyTestJob(2, "fine_model")
	jobs := []*model.FeatureConsistencyJob{coarseJob, fineJob}

	coarse := matchSkipFeatureReplyJobs(ctx, "feed", []string{"coarse"}, jobs)
	miss := matchSkipFeatureReplyJobs(ctx, "feed", []string{"not_configured"}, jobs)
	fine := matchSkipFeatureReplyJobs(ctx, "feed", []string{"fine"}, jobs)
	if len(coarse) != 1 || coarse["coarse"] != coarseJob || len(miss) != 0 || len(fine) != 1 || fine["fine"] != fineJob {
		t.Fatalf("unexpected scoring decisions: coarse=%v miss=%v fine=%v", coarse, miss, fine)
	}
	if got := ctx.GetContextParam("_fcj_skip_job_id_"); got != nil {
		t.Fatalf("scoring mutated the shared context: %v", got)
	}

	ctx.Debug = true
	if got := matchSkipFeatureReplyJobs(ctx, "feed", []string{"fine"}, jobs); len(got) != 0 {
		t.Fatalf("100%% consistency sampling must not override request debug: %v", got)
	}
}

func TestFindSampleRankAlgoUsesEffectiveStageConfigs(t *testing.T) {
	const scene = "feed"
	fine := recconf.RankConfig{Processor: eas.Eas_Processor_EASYREC, RankAlgoList: []string{"fine"}, ItemFeatures: []string{"fine_feature"}}
	coarse := recconf.RankConfig{Processor: eas.Eas_Processor_EASYREC, RankAlgoList: []string{"coarse"}, ItemFeatures: []string{"coarse_feature"}}
	cfg := &recconf.RecommendConfig{
		AlgoConfs: []recconf.AlgoConfig{
			consistencyTestAlgo("inactive_alias", "model"), consistencyTestAlgo("coarse", "model"),
			consistencyTestAlgo("fine", "model"), consistencyTestAlgo("inactive", "other_model"),
		},
		RankConf:         map[string]recconf.RankConfig{scene: fine},
		GeneralRankConfs: map[string]recconf.GeneralRankConfig{scene: {RankConf: coarse}},
	}
	previous := recconf.Config
	t.Cleanup(func() { recconf.Config = previous })
	recconf.Config = cfg
	r := &FeatureConsistencyJobService{}

	for _, tc := range []struct {
		name, service, wantAlgo, wantFeature string
		params                               map[string]any
	}{
		{name: "prefer effective fine alias", service: "model", wantAlgo: "fine", wantFeature: "fine_feature"},
		{name: "fallback only to active coarse alias", service: "model", wantAlgo: "coarse", wantFeature: "coarse_feature", params: map[string]any{"rankconf": recconf.RankConfig{}}},
		{name: "ignore globally configured model", service: "other_model"},
		{name: "AB disables both stages", service: "model", params: map[string]any{"rankconf": recconf.RankConfig{}, "generalRankConf": recconf.GeneralRankConfig{}}},
		{name: "AB enables another model", service: "other_model", wantAlgo: "inactive", wantFeature: "ab_feature", params: map[string]any{
			"rankconf": recconf.RankConfig{Processor: eas.Eas_Processor_EASYREC, RankAlgoList: []string{"inactive"}, ItemFeatures: []string{"ab_feature"}},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := &context.RecommendContext{Config: cfg, ExperimentResult: model.NewExperimentResult(scene, nil)}
			for key, value := range tc.params {
				ctx.ExperimentResult.GetExperimentParams().AddParam(key, value)
			}
			algo, rankConf := r.findSampleRankAlgo(scene, ctx, &model.FeatureConsistencyJob{EasModelServiceName: tc.service})
			if algo != tc.wantAlgo {
				t.Fatalf("matched algo %q, want %q", algo, tc.wantAlgo)
			}
			if tc.wantFeature != "" && (len(rankConf.ItemFeatures) != 1 || rankConf.ItemFeatures[0] != tc.wantFeature) {
				t.Fatalf("matched item features %v, want [%q]", rankConf.ItemFeatures, tc.wantFeature)
			}
		})
	}
}

func TestSkipRankSampleScoringModeDoesNotBackflow(t *testing.T) {
	const scene = "feed"
	cfg := &recconf.RecommendConfig{
		AlgoConfs: []recconf.AlgoConfig{consistencyTestAlgo("fine", "model")},
		RankConf:  map[string]recconf.RankConfig{scene: {Processor: eas.Eas_Processor_EASYREC, RankAlgoList: []string{"fine"}}},
	}
	previous, previousMode := recconf.Config, sampleConsistencyFinalRequest
	t.Cleanup(func() { recconf.Config, sampleConsistencyFinalRequest = previous, previousMode })
	recconf.Config, sampleConsistencyFinalRequest = cfg, false
	ctx := &context.RecommendContext{Config: cfg, Param: consistencyTestParams{"scene": scene}}
	job := consistencyTestJob(1, "model")
	job.ModelType = "rank_sample"
	jobs := []*model.FeatureConsistencyJob{job}
	user := module.NewUser("user")
	if got := matchSkipFeatureReplyJobs(ctx, scene, []string{"fine"}, jobs); got["fine"] != job {
		t.Fatalf("scoring should still select the sample dump: %v", got)
	}

	(&FeatureConsistencyJobService{}).logSampleJobs(user, nil, ctx, jobs)
	if got := user.MakeUserFeatures2()["_algo_"]; got != nil {
		t.Fatalf("skip sample reached the legacy backflow path: _algo_=%v", got)
	}
}

func TestSkipBackflowCarriesAlgoName(t *testing.T) {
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
		"fine_a": consistencyTestJob(1, "model_a"),
		"fine_b": consistencyTestJob(2, "model_b"),
		"sample": sample,
	})

	if len(records) != 2 {
		t.Fatalf("backflow records count = %d, want 2 (rank_sample must not backflow): %+v", len(records), records)
	}
	if got := user.MakeUserFeatures2()["_algo_"]; got != nil {
		t.Fatalf("shared user must not be mutated with _algo_: %v", got)
	}

	for jobID, wantAlgo := range map[string]string{"1": "fine_a", "2": "fine_b"} {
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
		if got := userFeatures["uid"]; got.Type != "string" || got.Value != "user-1" {
			t.Fatalf("job %s backflow uid = %+v, want {Type:string Value:user-1}", jobID, got)
		}
	}
}

func TestSkipBackflowClonesAlgoScoresConcurrently(t *testing.T) {
	previousBackflow := backflowFeatureConsistencyData
	t.Cleanup(func() { backflowFeatureConsistencyData = previousBackflow })
	backflowFeatureConsistencyData = func(data *model.FeatureConsistencyBackflowData) (any, error) {
		return nil, nil
	}

	ctx := &context.RecommendContext{
		RecommendId: "req-concurrent",
		Param:       consistencyTestParams{"scene": "feed"},
	}
	service := &FeatureConsistencyJobService{}
	user := module.NewUser("user")
	item := module.NewItem("item-1")
	item.AddAlgoScore("ctr", 0.5)
	items := []*module.Item{item}
	skipJobs := map[string]*model.FeatureConsistencyJob{"fine": consistencyTestJob(1, "model")}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			service.logSkipFeatureReplyJobs(user, items, ctx, skipJobs)
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			item.AddAlgoScore("dpp_relevance_score", float64(i))
			item.IncrAlgoScore("__delta_rank__", 0.1)
		}
	}()
	wg.Wait()
}

type consistencyTestParams map[string]any

func (p consistencyTestParams) GetParameter(name string) any { return p[name] }

func consistencyTestAlgo(name, service string) recconf.AlgoConfig {
	return recconf.AlgoConfig{Name: name, EasConf: recconf.EasConfig{Url: "https://example.test/api/predict/" + service}}
}

func consistencyTestJob(id int, service string) *model.FeatureConsistencyJob {
	now := time.Now().Unix()
	return &model.FeatureConsistencyJob{
		JobId: id, StartTime: now - 60, EndTime: now + 60, Status: common.Feature_Consistency_Job_State_RUNNING,
		SampleRate: 100, SkipFeatureReply: true, EasModelServiceName: service,
	}
}
