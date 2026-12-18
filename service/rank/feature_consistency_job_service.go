package rank

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/alibaba/pairec/v2/datasource/beengine"
	be "github.com/aliyun/aliyun-be-go-sdk"

	"github.com/alibaba/pairec/v2/algorithm"
	"github.com/alibaba/pairec/v2/algorithm/eas"
	"github.com/alibaba/pairec/v2/algorithm/eas/easyrec"
	"github.com/alibaba/pairec/v2/algorithm/response"

	jsoniter "github.com/json-iterator/go"
	"google.golang.org/protobuf/proto"

	"github.com/alibaba/pairec/v2/abtest"
	"github.com/alibaba/pairec/v2/context"
	"github.com/alibaba/pairec/v2/datasource/datahub"
	"github.com/alibaba/pairec/v2/log"
	"github.com/alibaba/pairec/v2/module"
	"github.com/alibaba/pairec/v2/recconf"
	"github.com/alibaba/pairec/v2/utils"
	"github.com/aliyun/aliyun-pairec-config-go-sdk/v2/common"
	"github.com/aliyun/aliyun-pairec-config-go-sdk/v2/model"
)

const (
	DssmO2o = "dssm_o2o"
	MindO2o = "mind_o2o"
)

// FeatureConsistencySkipReplyDebugLevel is the special debug level carried by the
// online scoring request when a skip_feature_reply job is hit. The model service
// recognizes it and writes the generated features to OSS CSV directly, so the
// /api/feature_reply relay is skipped. The value is fixed on the engine side and
// must stay aligned with the model service and the overall consistency scheme.
const FeatureConsistencySkipReplyDebugLevel = 103

var serviceName string

// sampleConsistencyFinalRequest controls how a skip_feature_reply rank_sample job
// dumps its online features. When enabled (the default), the job is excluded from
// scoring-time decoration and a dedicated debug_level=103 request is sent for the
// final returned items after truncation, so the dump covers exactly the delivered
// batch (including items merged from pipelines). Set SAMPLE_CONSISTENCY_FINAL_REQUEST
// to false to fall back to decorating the scoring request, whose dump is the rank
// candidate superset.
var sampleConsistencyFinalRequest = true

var backflowFeatureConsistencyData = func(data *model.FeatureConsistencyBackflowData) (any, error) {
	return abtest.GetExperimentClient().BackflowFeatureConsistencyCheckJobData(data)
}

func init() {
	serviceName = os.Getenv("SERVICE_NAME")

	// serviceName: name@region => name
	ss := strings.Split(serviceName, "@")
	if len(ss) > 1 {
		serviceName = strings.Join(ss[:len(ss)-1], "")
	}

	if v := os.Getenv("SAMPLE_CONSISTENCY_FINAL_REQUEST"); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			sampleConsistencyFinalRequest = b
		} else {
			log.Warning(fmt.Sprintf("event=parseSampleConsistencyFinalRequest\tvalue=%s\terror=%v\tmsg=invalid SAMPLE_CONSISTENCY_FINAL_REQUEST, keeping default", v, err))
		}
	}
}

type FeatureConsistencyJobService struct {
	mutex  sync.Mutex
	client *beengine.BeClient
}

func (r *FeatureConsistencyJobService) LogRecallResult(user *module.User, items []*module.Item, context *context.RecommendContext, triggerType, userEmbedding, triggerItem, recallAlgo, recallAlgoType, beName, bizName, recallName string) {
	if abtest.GetExperimentClient() != nil {
		scene := context.Param.GetParameter("scene").(string)
		jobs := abtest.GetExperimentClient().GetSceneParams(scene).GetFeatureConsistencyJobs()

		for _, job := range jobs {
			if r.checkRecallFeatureConsistencyJobForRunning(job, user, items, context, triggerType, recallAlgo) {
				log.Info(fmt.Sprintf("requestId=%s\tevent=logRecallResult\tname=%s", context.RecommendId, job.JobName))
				if job.FeatureBackflowQueueType == "datahub" {
					r.logRecallResultToDatahub(user, items, context, triggerType, job, userEmbedding, triggerItem, recallAlgo, recallAlgoType, beName, bizName, recallName)
				}
			}
		}
	}
}
func (r *FeatureConsistencyJobService) checkRecallFeatureConsistencyJobForRunning(job *model.FeatureConsistencyJob, user *module.User, items []*module.Item, context *context.RecommendContext, triggerType, recallAlgo string) bool {

	if job.Status != common.Feature_Consistency_Job_State_RUNNING {
		return false
	}

	if triggerType == DssmO2o || triggerType == MindO2o {
		return true
	}

	currTime := time.Now().Unix()
	if currTime >= job.StartTime && currTime <= job.EndTime {
		var easModelAlgoNames []string
		for _, algoConfig := range context.Config.AlgoConfs {
			if algoConfig.EasConf.Url == job.EasModelUrl {
				easModelAlgoNames = append(easModelAlgoNames, algoConfig.Name)
				user.AddProperty("_algo_", algoConfig.Name)
				break
			}
		}

		found := false

		for _, name := range easModelAlgoNames {
			if name == recallAlgo {
				found = true
				break
			}
		}

		if !found {
			return false
		}

		// sample rate check
		if job.SampleRate >= 100 {
			return true
		}

		if rand.Intn(100) < job.SampleRate {
			return true
		}

	}

	return false
}

// MatchSkipFeatureReplyJob resolves the skip_feature_reply consistency jobs for this
// scoring call, keyed by the algo whose request should carry debug_level=103. The
// scoring fan-out already sends one request per algo, so decorating a matched algo's
// request adds no extra EAS call. Sampling is per job and independent: a job is served
// at exactly its own SampleRate, never conditioned on another job's sampling outcome.
// Jobs targeting different algos never compete; only jobs sharing the same algo contend
// for that algo's single request slot (and single task_id), resolved by one weighted
// draw. The caller passes these jobs directly to its async backflow handler.
func MatchSkipFeatureReplyJob(user *module.User, ctx *context.RecommendContext, rankAlgoNames []string) map[string]*model.FeatureConsistencyJob {
	client := abtest.GetExperimentClient()
	if client == nil || ctx == nil || user == nil {
		return nil
	}
	scene, _ := ctx.GetParameter("scene").(string)
	if scene == "" {
		return nil
	}
	return matchSkipFeatureReplyJobs(ctx, scene, rankAlgoNames, client.GetSceneParams(scene).GetFeatureConsistencyJobs())
}

func matchSkipFeatureReplyJobs(ctx *context.RecommendContext, scene string, rankAlgoNames []string, jobs []*model.FeatureConsistencyJob) map[string]*model.FeatureConsistencyJob {
	if ctx.Debug || len(rankAlgoNames) == 0 {
		return nil
	}

	currTime := time.Now().Unix()

	// Group the structurally-matched jobs by the algo they target, keeping first-seen
	// order so same-algo contention is resolved deterministically.
	jobsByAlgo := make(map[string][]*model.FeatureConsistencyJob)
	var algoOrder []string
	for _, job := range jobs {
		if job == nil || !job.SkipFeatureReply {
			continue
		}
		// In final-request mode rank_sample jobs dump via a dedicated request for
		// the delivered batch instead, so they must not also decorate the scoring
		// request (that would land duplicate CSV rows for the same request/item).
		if job.ModelType == "rank_sample" && sampleConsistencyFinalRequest {
			continue
		}
		if job.Status != common.Feature_Consistency_Job_State_RUNNING {
			continue
		}
		if currTime < job.StartTime || currTime > job.EndTime {
			continue
		}
		algoName := matchEasModelAlgoName(job, ctx, rankAlgoNames)
		if algoName == "" {
			continue
		}
		if _, ok := jobsByAlgo[algoName]; !ok {
			algoOrder = append(algoOrder, algoName)
		}
		jobsByAlgo[algoName] = append(jobsByAlgo[algoName], job)
	}

	var matched map[string]*model.FeatureConsistencyJob
	for _, algoName := range algoOrder {
		if job := sampleSkipJobGroup(ctx, scene, algoName, jobsByAlgo[algoName]); job != nil {
			if matched == nil {
				matched = make(map[string]*model.FeatureConsistencyJob)
			}
			matched[algoName] = job
		}
	}
	return matched
}

// sampleSkipJobGroup picks at most one job from a group of skip jobs that all target
// the same algo, so they contend for that algo's single request slot and single
// task_id. A lone job is sampled plainly at its own rate. Several jobs are resolved by
// one weighted draw over [0,100): each job is selected with probability SampleRate/100
// and the leftover selects none, keeping every rate exact and the selections mutually
// exclusive. When the rates oversubscribe (>100) exact rates for all are impossible, so
// the first job is sampled at its own rate, the rest are not served, and a warning marks
// the conflict.
func sampleSkipJobGroup(ctx *context.RecommendContext, scene, algoName string, group []*model.FeatureConsistencyJob) *model.FeatureConsistencyJob {
	if len(group) == 1 {
		if sampleHit(group[0].SampleRate) {
			return group[0]
		}
		return nil
	}

	total := 0
	for _, job := range group {
		total += sampleWeight(job.SampleRate)
	}

	if total > 100 {
		names := make([]string, 0, len(group))
		for _, job := range group {
			names = append(names, job.JobName)
		}
		log.Warning(fmt.Sprintf("requestId=%s\tevent=matchSkipFeatureReplyJobOversubscribed\tscene=%s\talgo=%s\tjobs=%s\tmsg=same-algo skip job sample rates exceed 100, serving only the first at its own rate", ctx.RecommendId, scene, algoName, strings.Join(names, ",")))
		if sampleHit(group[0].SampleRate) {
			return group[0]
		}
		return nil
	}

	r := rand.Intn(100)
	acc := 0
	for _, job := range group {
		acc += sampleWeight(job.SampleRate)
		if r < acc {
			return job
		}
	}
	return nil
}

// sampleWeight clamps a job sample rate into [0,100] for weighted selection.
func sampleWeight(rate int) int {
	if rate >= 100 {
		return 100
	}
	if rate <= 0 {
		return 0
	}
	return rate
}

// sampleHit reports whether a single job passes its own sample rate check.
func sampleHit(rate int) bool {
	if rate >= 100 {
		return true
	}
	if rate <= 0 {
		return false
	}
	return rand.Intn(100) < rate
}

// matchEasModelAlgoName resolves the algo name whose EAS url targets the job's
// model service and that is also present in rankAlgoNames. It returns "" if none
// matches. The url split is guarded to avoid a panic on malformed EAS urls.
func matchEasModelAlgoName(job *model.FeatureConsistencyJob, ctx *context.RecommendContext, rankAlgoNames []string) string {
	if ctx.Config == nil {
		return ""
	}
	for _, algoConfig := range ctx.Config.AlgoConfs {
		urls := strings.Split(algoConfig.EasConf.Url, "/api/predict/")
		if len(urls) < 2 {
			continue
		}
		if urls[1] != job.EasModelServiceName {
			continue
		}
		for _, rankAlgoName := range rankAlgoNames {
			if rankAlgoName == algoConfig.Name {
				return algoConfig.Name
			}
		}
	}
	return ""
}

// SkipFeatureReplyMeta builds the meta_data carried by the online scoring request
// when skip_feature_reply is hit. The model service uses these fields as OSS CSV
// columns, so they must stay aligned with the compare script's table schema.
// task_id is the current run's history id (not JobId): the model service lands CSV
// under {log_oss_path}/{task_id}/{uuid}.csv, and a per-run unique history id keeps
// each run's CSVs isolated instead of piling up under a stable JobId directory.
// For rank_sample jobs the server sets LatestHistoryJobId to the sample JobId, a
// separate auto-increment sequence from feature-job history ids that shares the
// same per-model-service dump root, so a "sample_" prefix isolates the namespace
// (the processor accepts directory names of [A-Za-z0-9._-] up to 128 chars). The
// compare script's task_id stays the plain numeric JobId; its adaptation mounts
// the prefixed directory.
func SkipFeatureReplyMeta(user *module.User, ctx *context.RecommendContext, job *model.FeatureConsistencyJob) map[string]string {
	scene, _ := ctx.GetParameter("scene").(string)
	taskId := strconv.Itoa(job.LatestHistoryJobId)
	if job.ModelType == "rank_sample" {
		taskId = "sample_" + taskId
	}
	return map[string]string{
		"request_id":   ctx.RecommendId,
		"user_id":      string(user.Id),
		"scene":        scene,
		"request_time": strconv.FormatInt(time.Now().UnixMilli(), 10),
		"task_id":      taskId,
	}
}

// CloneEasyrecRequestWithDebug returns a deep copy of req carrying the given debug
// level and merged meta_data, leaving the original request untouched so other
// algos sharing the same batch request are not affected.
func CloneEasyrecRequestWithDebug(req *easyrec.PBRequest, level int, meta map[string]string) *easyrec.PBRequest {
	if req == nil {
		return nil
	}
	clone, ok := proto.Clone(req).(*easyrec.PBRequest)
	if !ok || clone == nil {
		return req
	}
	clone.DebugLevel = int32(level)
	if clone.MetaData == nil {
		clone.MetaData = make(map[string]string, len(meta))
	}
	for k, v := range meta {
		clone.MetaData[k] = v
	}
	return clone
}

func (r *FeatureConsistencyJobService) LogRankResult(user *module.User, items []*module.Item, context *context.RecommendContext) {
	r.LogRankResultWithSkipJobs(user, items, context, nil)
}

// LogRankResultWithSkipJobs reuses only the skip jobs selected by this scoring call.
func (r *FeatureConsistencyJobService) LogRankResultWithSkipJobs(user *module.User, items []*module.Item, context *context.RecommendContext, skipJobs map[string]*model.FeatureConsistencyJob) {
	if abtest.GetExperimentClient() != nil {
		r.logSkipFeatureReplyJobs(user, items, context, skipJobs)

		scene := context.Param.GetParameter("scene").(string)
		jobs := abtest.GetExperimentClient().GetSceneParams(scene).GetFeatureConsistencyJobs()
		for _, job := range jobs {
			if job.ModelType == "rank_sample" || job.SkipFeatureReply {
				continue
			}

			if r.checkFeatureConsistencyJobForRunning(job, user, items, context) {
				log.Info(fmt.Sprintf("requestId=%s\tevent=logRankResult\tname=%s", context.RecommendId, job.JobName))
				r.logRankResultToPaiConfigServer(user, items, context, job, "")
			}
		}
	}
}

// logSkipFeatureReplyJobs backflows the online-side data of the selected skip jobs.
// The algo name must travel in user features: skip mode has no relay reply, and the
// server parses the algo name from the backflow record's _algo_ field.
func (r *FeatureConsistencyJobService) logSkipFeatureReplyJobs(user *module.User, items []*module.Item, context *context.RecommendContext, skipJobs map[string]*model.FeatureConsistencyJob) {
	for algoName, job := range skipJobs {
		if job.ModelType == "rank_sample" {
			continue
		}
		log.Info(fmt.Sprintf("requestId=%s\tevent=logRankResultSkipFeatureReply\tname=%s", context.RecommendId, job.JobName))
		r.logRankResultToPaiConfigServer(user, items, context, job, algoName)
	}
}

func (r *FeatureConsistencyJobService) checkFeatureConsistencyJobForRunning(job *model.FeatureConsistencyJob, user *module.User, items []*module.Item, context *context.RecommendContext) bool {

	scene := context.Param.GetParameter("scene").(string)
	if job.Status != common.Feature_Consistency_Job_State_RUNNING {
		return false
	}
	currTime := time.Now().Unix()
	if currTime >= job.StartTime && currTime <= job.EndTime {
		rankAlgoNames := r.findRankAlgoNames(scene, context)

		var easModelAlgoNames []string
		for _, algoConfig := range context.Config.AlgoConfs {
			urls := strings.Split(algoConfig.EasConf.Url, "/api/predict/")
			name := urls[1]
			if name == job.EasModelServiceName {
				easModelAlgoNames = append(easModelAlgoNames, algoConfig.Name)
				user.AddProperty("_algo_", algoConfig.Name)
				break
			}
		}

		found := false

		for _, name := range easModelAlgoNames {
			for _, rankAlgoName := range rankAlgoNames {
				if name == rankAlgoName {
					found = true
					break
				}
			}
		}

		if !found {
			return false
		}

		// sample rate check
		if job.SampleRate >= 100 {
			return true
		}

		if rand.Intn(100) < job.SampleRate {
			return true
		}

	}

	return false
}

func (r *FeatureConsistencyJobService) LogSampleResult(user *module.User, items []*module.Item, context *context.RecommendContext) {
	if client := abtest.GetExperimentClient(); client != nil {
		scene := context.Param.GetParameter("scene").(string)
		r.logSampleJobs(user, items, context, client.GetSceneParams(scene).GetFeatureConsistencyJobs())
	}
}

func (r *FeatureConsistencyJobService) logSampleJobs(user *module.User, items []*module.Item, context *context.RecommendContext, jobs []*model.FeatureConsistencyJob) {
	for _, job := range jobs {
		if job.ModelType != "rank_sample" {
			continue
		}

		if job.SkipFeatureReply {
			if sampleConsistencyFinalRequest && !context.Debug {
				r.logSampleResultFinalRequest(user, items, context, job)
			}
			// In scoring-decoration mode the CSV is already handled by scoring.
			continue
		}

		if r.checkFeatureConsistencyJobForRunning(job, user, items, context) {
			log.Info(fmt.Sprintf("requestId=%s\tevent=LogSampleResult\tname=%s", context.RecommendId, job.JobName))
			r.logRankResultToPaiConfigServer(user, items, context, job, "")
		}
	}
}

// logSampleResultFinalRequest serves a skip_feature_reply rank_sample job in
// final-request mode: it samples the job at its own rate and sends one dedicated
// debug_level=103 scoring request for the final returned items so the model service
// dumps exactly the delivered batch (pipeline-merged items included). Each job owns
// its request, so jobs sharing an algo do not contend for a single slot. No backflow
// is sent: in skip mode the server relay is a no-op and the sample compare script
// reads the dump, not the backflow table.
func (r *FeatureConsistencyJobService) logSampleResultFinalRequest(user *module.User, items []*module.Item, context *context.RecommendContext, job *model.FeatureConsistencyJob) {
	if job.Status != common.Feature_Consistency_Job_State_RUNNING {
		return
	}
	currTime := time.Now().Unix()
	if currTime < job.StartTime || currTime > job.EndTime {
		return
	}
	if context.Config == nil {
		return
	}
	scene, _ := context.GetParameter("scene").(string)
	algoName, rankConfig := r.findSampleRankAlgo(scene, context, job)
	if algoName == "" || !sampleHit(job.SampleRate) {
		return
	}

	algoGenerator := CreateAlgoDataGenerator(rankConfig.Processor, rankConfig.ContextFeatures)
	algoGenerator.SetItemFeatures(rankConfig.ItemFeatures)
	userFeatures := user.MakeUserFeatures2()
	for _, item := range items {
		algoGenerator.AddFeatures(item, item.GetFeatures(), userFeatures)
	}
	if !algoGenerator.HasFeatures() {
		return
	}
	pbReq, ok := algoGenerator.GeneratorAlgoData().GetFeatures().(*easyrec.PBRequest)
	if !ok {
		return
	}
	req := CloneEasyrecRequestWithDebug(pbReq, FeatureConsistencySkipReplyDebugLevel, SkipFeatureReplyMeta(user, context, job))
	if _, err := algorithm.Run(algoName, req); err != nil {
		log.Error(fmt.Sprintf("requestId=%s\tevent=logSampleResultFinalRequest\tname=%s\terror=%v", context.RecommendId, job.JobName, err))
	} else {
		log.Info(fmt.Sprintf("requestId=%s\tevent=logSampleResultFinalRequest\tname=%s", context.RecommendId, job.JobName))
	}
}

// findSampleRankAlgo matches only the effective EasyRec rank and general rank configurations.
func (r *FeatureConsistencyJobService) findSampleRankAlgo(scene string, context *context.RecommendContext, job *model.FeatureConsistencyJob) (string, recconf.RankConfig) {
	rankConfig := r.findRankConfig(scene, context)
	if rankConfig.Processor == eas.Eas_Processor_EASYREC {
		if algoName := matchEasModelAlgoName(job, context, rankConfig.RankAlgoList); algoName != "" {
			return algoName, rankConfig
		}
	}

	var generalRankConfig recconf.GeneralRankConfig
	found := false
	if context.ExperimentResult != nil {
		conf := context.ExperimentResult.GetExperimentParams().Get("generalRankConf", "")
		if conf != "" {
			d, _ := json.Marshal(conf)
			if err := json.Unmarshal(d, &generalRankConfig); err == nil {
				found = true
			}
		}
	}
	if !found {
		if conf, ok := recconf.Config.GeneralRankConfs[scene]; ok {
			generalRankConfig = conf
		}
	}
	if generalRankConfig.RankConf.Processor == eas.Eas_Processor_EASYREC {
		if algoName := matchEasModelAlgoName(job, context, generalRankConfig.RankConf.RankAlgoList); algoName != "" {
			return algoName, generalRankConfig.RankConf
		}
	}
	return "", recconf.RankConfig{}
}

func (r *FeatureConsistencyJobService) findRankAlgoNames(scene string, context *context.RecommendContext) []string {
	return r.findRankConfig(scene, context).RankAlgoList
}

func (r *FeatureConsistencyJobService) findRankConfig(scene string, context *context.RecommendContext) recconf.RankConfig {
	// find rank config
	var rankConfig recconf.RankConfig
	found := false
	if context.ExperimentResult != nil {
		rankconf := context.ExperimentResult.GetExperimentParams().Get("rankconf", "")
		if rankconf != "" {
			d, _ := json.Marshal(rankconf)
			if err := json.Unmarshal(d, &rankConfig); err == nil {
				found = true
			}
		}
	}
	if !found {
		if rankConfigs, ok := recconf.Config.RankConf[scene]; ok {
			rankConfig = rankConfigs
		}
	}

	return rankConfig
}

func (r *FeatureConsistencyJobService) logRankResultToPaiConfigServer(user *module.User, items []*module.Item, context *context.RecommendContext, job *model.FeatureConsistencyJob, algoName string) {
	var json = jsoniter.ConfigCompatibleWithStandardLibrary

	userProperties := user.MakeUserFeatures2()
	if algoName != "" {
		if userProperties == nil {
			userProperties = make(map[string]interface{})
		}
		userProperties["_algo_"] = algoName
	}
	userFeatures := utils.ConvertFeatures(userProperties)
	userData, _ := json.Marshal(userFeatures)
	userDataStr := utils.Byte2string(userData)
	scene := context.Param.GetParameter("scene").(string)
	backflowData := model.FeatureConsistencyBackflowData{}
	backflowData.FeatureConsistencyCheckJobConfigId = strconv.Itoa(job.JobId)
	backflowData.LogRequestId = context.RecommendId
	backflowData.SceneName = scene
	backflowData.LogRequestTime = time.Now().UnixMilli()
	backflowData.LogUserId = string(user.Id)
	backflowData.UserFeatures = userDataStr

	if job.ModelType == "rank_sample" {
		backflowData.ServiceName = serviceName
	}

	i := 0
	var itemIds []string
	var itemFeatures []string
	var itemScores []string

	for _, item := range items {

		i++
		itemId := string(item.Id)
		itemIds = append(itemIds, itemId)
		j, _ := json.Marshal(utils.ConvertFeatures(item.GetCloneFeatures()))
		itemFeatures = append(itemFeatures, string(j))
		j, _ = json.Marshal(item.CloneAlgoScores())
		itemScores = append(itemScores, string(j))

		if i%50 == 0 {
			j, _ := json.Marshal(itemIds)
			backflowData.LogItemId = string(j)
			j, _ = json.Marshal(itemFeatures)
			backflowData.ItemFeatures = string(j)
			j, _ = json.Marshal(itemScores)
			backflowData.Scores = string(j)

			resp, err := backflowFeatureConsistencyData(&backflowData)
			if err != nil {
				log.Error(fmt.Sprintf("requestId=%s\tevent=logRankResultToPaiConfigServer\tresponse=%v\terror=%v", context.RecommendId, resp, err))
				continue
			}

			itemIds = itemIds[:0]
			itemFeatures = itemFeatures[:0]
			itemScores = itemScores[:0]
			i = 0
		}

	}
	if i > 0 {
		j, _ := json.Marshal(itemIds)
		backflowData.LogItemId = string(j)
		j, _ = json.Marshal(itemFeatures)
		backflowData.ItemFeatures = string(j)
		j, _ = json.Marshal(itemScores)
		backflowData.Scores = string(j)
		resp, err := backflowFeatureConsistencyData(&backflowData)
		if err != nil {
			log.Error(fmt.Sprintf("requestId=%s\tevent=logRankResultToPaiConfigServer\tresponse=%v\terror=%v", context.RecommendId, resp, err))
			return
		}

	}
}

func (r *FeatureConsistencyJobService) logRecallResultToDatahub(user *module.User, items []*module.Item, context *context.RecommendContext, triggerType string, job *model.FeatureConsistencyJob, userEmbedding, triggerItem, recallAlgo, recallAlgoType, beName, bizName, recallName string) {
	name := fmt.Sprintf("%s-%s-%s-%s-%s", job.FeatureBackflowQueueDatahubAccessId, job.FeatureBackflowQueueDatahubAccessKey, job.FeatureBackflowQueueDatahubEndpoint,
		job.FeatureBackflowQueueDatahubProject, job.FeatureBackflowQueueDatahubTopic)
	var dh *datahub.Datahub
	dh, err := datahub.GetDatahub(name)
	if err != nil {
		r.mutex.Lock()
		dh, err = datahub.GetDatahub(name)
		if err != nil {
			dh = datahub.NewDatahub(job.FeatureBackflowQueueDatahubAccessId, job.FeatureBackflowQueueDatahubAccessKey, job.FeatureBackflowQueueDatahubEndpoint,
				job.FeatureBackflowQueueDatahubProject, job.FeatureBackflowQueueDatahubTopic, "lz4", nil)
			err = dh.Init()
			datahub.RegisterDatahub(name, dh)
		}
		r.mutex.Unlock()
	}

	if dh == nil {
		log.Error(fmt.Sprintf("requestId=%s\tevent=logRecallResultToDatahub\tmsg=create datahub error\terror=%v", context.RecommendId, err))
		return
	}

	message := make(map[string]interface{})

	message["request_id"] = context.RecommendId
	message["uid"] = string(user.Id)

	features := user.MakeUserFeatures2()
	j, _ := json.Marshal(utils.ConvertFeatures(features))
	message["user_features"] = string(j)
	message["trigger"] = triggerItem
	message["module"] = triggerType

	if triggerType == DssmO2o || triggerType == MindO2o {
		readRequest := be.NewReadRequest(bizName, 10)
		readRequest.IsRawRequest = true
		readRequest.IsPost = true

		params := make(map[string]string)
		params[fmt.Sprintf("%s_qinfo", recallName)] = triggerItem
		params[fmt.Sprintf("%s_return_count", recallName)] = "10"
		params["trace"] = "ALL"
		readRequest.SetQueryParams(params)

		if context.Debug {
			uri := readRequest.BuildUri()
			log.Info(fmt.Sprintf("requestId=%s\tevent=FeatureConsistencyJobService\tbizName=%s\turl=%s", context.RecommendId, bizName, uri.RequestURI()))
		}
		if r.client == nil {
			client, err := beengine.GetBeClient(beName)
			if err != nil {
				log.Error(fmt.Sprintf("error=%v", err))
				return
			}
			r.client = client
		}
		readResponse, err := r.client.BeClient.Read(*readRequest)
		if err != nil {
			log.Error(fmt.Sprintf("requestId=%s\tevent=FeatureConsistencyJobService\terror=be error(%v)", context.RecommendId, err))
		} else {
			traceInfo := *readResponse.Result.TraceInfo
			if traceInfo != nil {
				traceInfoMap := traceInfo.(map[string]interface{})
				valueMap := traceInfoMap["0[]"].(map[string]interface{})
				key := fmt.Sprintf("ExtractTensorFromRawTensorOpV2[recall/%s/extract_%s_user_embedding]", recallName, recallName)
				userEmbeddingArr := valueMap[key].(map[string]interface{})
				arr := userEmbeddingArr["__arr"].([]interface{})
				v := arr[0].(string)
				splitArr := strings.Split(v, "[[")
				result := strings.TrimRight(splitArr[len(splitArr)-1], "]]")
				embeddingArr := strings.Split(result, " ")
				userEmbedding = strings.Join(embeddingArr, ",")
			}
			message["user_embedding"] = userEmbedding
			message["generate_features"] = ""
			dh.SendMessage([]map[string]interface{}{message})
		}
	} else {
		message["user_embedding"] = userEmbedding
		algoGenerator := CreateAlgoDataGenerator(recallAlgoType, nil)
		algoGenerator.SetItemFeatures(nil)
		item := module.NewItem("1")
		algoGenerator.AddFeatures(item, nil, features)
		algoData := algoGenerator.GeneratorAlgoDataDebugWithLevel(1, map[string]string{"request_id": context.RecommendId})
		easyrecRequest := algoData.GetFeatures().(*easyrec.PBRequest)
		algoRet, err := algorithm.Run(recallAlgo, easyrecRequest)

		if err != nil {
			log.Error(fmt.Sprintf("requestId=%s\tevent=logRecallResultToDatahub\terr=%v", context.RecommendId, err))
		} else {
			// eas model invoke success
			if triggerType == "dssm" {
				// eas model invoke success
				if result, ok := algoRet.([]response.AlgoResponse); ok && len(result) > 0 {
					if embeddingResponse, ok := result[0].(*eas.EasyrecUserRealtimeEmbeddingResponse); ok {
						if embeddingResponse.GenerateFeatures != nil {
							message["generate_features"] = embeddingResponse.GenerateFeatures.String()
						}
					}
				}
			} else if triggerType == "mind" {
				if result, ok := algoRet.([]response.AlgoResponse); ok && len(result) > 0 {
					if embeddingMindResponse, ok := result[0].(*eas.EasyrecUserRealtimeEmbeddingMindResponse); ok {
						if embeddingMindResponse.GenerateFeatures != nil {
							message["generate_features"] = embeddingMindResponse.GenerateFeatures.String()
						}
					}
				}

			}
		}
		dh.SendMessage([]map[string]interface{}{message})
	}
}
