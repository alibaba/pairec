package sort

import (
	"errors"
	"fmt"
	"math"
	"math/rand"
	gosort "sort"
	"strings"
	"sync"
	"time"

	"github.com/alibaba/pairec/v2/abtest"
	"github.com/alibaba/pairec/v2/context"
	"github.com/alibaba/pairec/v2/module"
	"github.com/alibaba/pairec/v2/persist/fs"
	"github.com/alibaba/pairec/v2/persist/holo"
	"github.com/alibaba/pairec/v2/recconf"
	"github.com/alibaba/pairec/v2/utils"
	"github.com/goburrow/cache"
	"gonum.org/v1/gonum/floats"
	"gonum.org/v1/gonum/mat"
	"gonum.org/v1/gonum/stat"
)

type DPPSort struct {
	embeddingDatasource
	suffixParam          string
	alpha                float64
	mu                   sync.RWMutex
	embCache             cache.Cache
	lastTableSuffixParam string
	embeddingHookNames   []string
	normalizeEmb         bool
	windowSize           int
	abortRunCnt          int
	candidateCnt         int
	minScorePercent      float64
	embMissThreshold     float64
	filterRetrieveIds    []string
	ensurePosSimilarity  bool
	crossPageEnable      bool
	lastItemIdsParam     string
}

type EmbeddingHookFunc func(context *context.RecommendContext, item *module.Item) []float64

var embeddingHooks = make(map[string]EmbeddingHookFunc)

func RegisterEmbeddingHook(name string, fn EmbeddingHookFunc) {
	embeddingHooks[name] = fn
}

// cloneEmbedding returns a copy of the vector stored in embCache. The DPP/SSD
// diversification performs in-place operations (floats.Scale/Sub/Add) on
// item.Embedding; referencing the cached slice directly would write the results
// back into the cache and pollute subsequent requests. The capacity reserves one
// extra slot so that append(embs, 1) in KernelMatrix does not reallocate.
func cloneEmbedding(emb []float64) []float64 {
	cloned := make([]float64, len(emb), len(emb)+1)
	copy(cloned, emb)
	return cloned
}

func isFinite(x float64) bool {
	return !math.IsNaN(x) && !math.IsInf(x, 0)
}

// hasNonFinite reports whether any element is NaN or +/-Inf.
func hasNonFinite(v []float64) bool {
	for _, x := range v {
		if !isFinite(x) {
			return true
		}
	}
	return false
}

func NewDPPSort(config recconf.DPPSortConfig) *DPPSort {
	cacheTime := time.Duration(360)
	if config.CacheTimeInMinutes > 0 {
		cacheTime = time.Duration(config.CacheTimeInMinutes)
	}
	cacheSize := 500000
	if config.CacheSize > 0 {
		cacheSize = config.CacheSize
	}
	embPrecision, err := normalizeEmbeddingPrecision(config.EmbeddingPrecision)
	if err != nil {
		panic(err)
	}
	dpp := DPPSort{
		embeddingDatasource: embeddingDatasource{
			logModule:      "DPPSort",
			keyField:       config.TablePKey,
			embeddingField: config.EmbeddingColumn,
			embSeparator:   config.EmbeddingSeparator,
			embPrecision:   embPrecision,
		},
		suffixParam:          config.TableSuffixParam,
		alpha:                config.Alpha,
		embCache:             cache.New(cache.WithMaximumSize(cacheSize), cache.WithExpireAfterAccess(cacheTime*time.Minute)),
		lastTableSuffixParam: "",
		embeddingHookNames:   config.EmbeddingHookNames,
		normalizeEmb:         true,
		windowSize:           config.WindowSize,
		abortRunCnt:          config.AbortRunCount,
		candidateCnt:         config.CandidateCount,
		minScorePercent:      config.MinScorePercent,
		embMissThreshold:     0.5,
		filterRetrieveIds:    config.FilterRetrieveIds,
		ensurePosSimilarity:  true,
	}
	if config.DaoConf.AdapterType == recconf.DataSource_Type_FeatureStore {
		fsClient, err := fs.GetFeatureStoreClient(config.DaoConf.FeatureStoreName)
		if err != nil {
			panic(err)
		}
		dpp.fsClient = fsClient
		dpp.fsViewName = config.DaoConf.FeatureStoreViewName
	} else {
		hologres, err := holo.GetPostgres(config.DaoConf.HologresName)
		if err != nil {
			panic(err)
		}
		dpp.db = hologres.DB
		dpp.tableName = config.TableName
	}
	if dpp.windowSize <= 0 {
		dpp.windowSize = 10
	}
	if dpp.embSeparator == "" {
		dpp.embSeparator = ","
	}
	if strings.ToLower(config.NormalizeEmb) == "false" {
		dpp.normalizeEmb = false
	}
	if strings.ToLower(config.EnsurePositiveSim) == "false" {
		dpp.ensurePosSimilarity = false
	}
	if config.EmbMissedThreshold > 0 {
		dpp.embMissThreshold = config.EmbMissedThreshold
	}
	dpp.crossPageEnable = config.CrossPageEnable
	dpp.lastItemIdsParam = config.LastItemIdsParam
	if dpp.lastItemIdsParam == "" {
		dpp.lastItemIdsParam = defaultLastItemIdsParam
	}

	return &dpp
}

func (s *DPPSort) Sort(sortData *SortData) error {
	candidates, ok := sortData.Data.([]*module.Item)
	if !ok {
		return errors.New("sort data type error")
	}
	if len(candidates) == 0 {
		return nil
	}

	ctx := sortData.Context
	if s.abortRunCnt > 0 && len(candidates) <= s.abortRunCnt {
		gosort.Sort(gosort.Reverse(ItemScoreSlice(candidates)))
		sortData.Data = candidates
		ctx.LogInfo(fmt.Sprintf("module=DPPSort\tcandidate cnt=%d, abort run cnt=%d", len(candidates), s.abortRunCnt))
		return nil
	}

	params := ctx.ExperimentResult.GetExperimentParams()
	names := params.Get("dpp_filter_retrieve_ids", nil)
	filterRetrieveIds := make([]string, 0)
	if names != nil {
		if values, ok := names.([]interface{}); ok {
			for _, v := range values {
				if name, okay := v.(string); okay {
					filterRetrieveIds = append(filterRetrieveIds, name)
				}
			}
		}
	}
	if len(filterRetrieveIds) == 0 {
		filterRetrieveIds = s.filterRetrieveIds
	} else {
		ctx.LogInfo(fmt.Sprintf("[dpp] filter retrieve ids = %v", filterRetrieveIds))
	}

	start := time.Now()
	var result []*module.Item
	if filterRetrieveIds != nil && len(filterRetrieveIds) > 0 {
		backup := make([]*module.Item, 0)
		selected := make([]*module.Item, 0, len(candidates))
		for _, item := range candidates {
			if utils.IndexOf(filterRetrieveIds, item.RetrieveId) >= 0 {
				backup = append(backup, item)
			} else {
				selected = append(selected, item)
			}
		}
		result = s.doSort(selected, ctx)
		if len(backup) > 0 {
			result = append(result, backup...)
		}
	} else {
		result = s.doSort(candidates, ctx)
	}

	sortData.Data = result
	ctx.LogInfo(fmt.Sprintf("module=DPPSort\tcount=%d\tcost_time=%d",
		len(result), utils.CostTime(start)))
	return nil
}

// resolveTableSuffix resolves the runtime datasource suffix from the AB param
// named by suffixParam and invalidates embCache when it changes. Both the
// candidate loader and the previous-page loader call it so they always query
// the same table/view version within one request.
func (s *DPPSort) resolveTableSuffix(ctx *context.RecommendContext) string {
	client := abtest.GetExperimentClient()
	tableSuffix := ""
	if s.suffixParam != "" && client != nil {
		scene, _ := ctx.GetParameter("scene").(string)
		tableSuffix = client.GetSceneParams(scene).GetString(s.suffixParam, "")
	}
	if tableSuffix != s.lastTableSuffixParam {
		s.mu.Lock()
		if tableSuffix != s.lastTableSuffixParam {
			s.embCache.InvalidateAll()
			s.lastTableSuffixParam = tableSuffix
		}
		s.mu.Unlock()
	}
	return tableSuffix
}

func (s *DPPSort) loadEmbeddingCache(ctx *context.RecommendContext, items []*module.Item) (int, error) {
	tableSuffix := s.resolveTableSuffix(ctx)

	absentItemIds := make([]interface{}, 0)
	embedSize := 0
	lenAbsentItems := 0
	itemMap := make(map[string]*module.Item)
	for _, item := range items {
		if embI, ok := s.embCache.GetIfPresent(string(item.Id)); !ok {
			absentItemIds = append(absentItemIds, string(item.Id))
			itemMap[string(item.Id)] = item
		} else {
			item.Embedding = s.loadEmbedding(embI)
			if embedSize == 0 {
				embedSize = len(item.Embedding)
			}
		}
	}
	if len(absentItemIds) > 0 {
		vectors, err := s.queryEmbeddings(ctx, absentItemIds, tableSuffix)
		if err != nil {
			return -1, err
		}
		rowNum := 0
		for id, vector := range vectors {
			if len(vector) == 0 {
				continue
			}
			if s.normalizeEmb {
				normV := floats.Norm(vector, 2)
				floats.Scale(1/normV, vector)
			}
			embedSize = len(vector)
			// Cache and item share one representation: read the item's embedding back
			// from the stored value so a float32 cache cannot make the ranking drift
			// between cache-filling and cache-hitting requests (float64 stays identical).
			stored := s.storeEmbedding(vector)
			s.embCache.Put(id, stored)
			if item, ok := itemMap[id]; ok {
				item.Embedding = s.loadEmbedding(stored)
			}
			rowNum = rowNum + 1
		}
		lenAbsentItems = len(absentItemIds) - rowNum
		if (float64(lenAbsentItems) / float64(len(items))) > s.embMissThreshold {
			return -1, errors.New("the number of items missing embedding is above threshold")
		}
		if lenAbsentItems > 0 {
			for id, item := range itemMap {
				if len(item.Embedding) == 0 {
					ctx.LogWarning(fmt.Sprintf("not find embedding of item id:%s", id))
					item.Embedding = make([]float64, 0, embedSize+1)
					for i := 0; i < embedSize; i++ {
						item.Embedding = append(item.Embedding, rand.NormFloat64())
					}
					normV := floats.Norm(item.Embedding, 2)
					floats.Scale(1/normV, item.Embedding)
				}
			}
		}
	}
	if ctx.Debug {
		ctx.LogDebug(fmt.Sprintf("ctx_size=%d \tlen_items=%d \tlen_absent_items=%d \tlen_emb=%d",
			ctx.Size, len(items), lenAbsentItems, embedSize))
	}
	return embedSize, nil
}

// loadPrevEmbeddings loads previous-page item vectors for cross-page
// conditioning. Cache hits are cloned and misses are queried and cached exactly
// like candidate vectors, but missing vectors are skipped instead of
// random-filled: a random vector would inject noise into the conditioning.
func (s *DPPSort) loadPrevEmbeddings(ctx *context.RecommendContext, ids []string) ([]*module.Item, int) {
	tableSuffix := s.resolveTableSuffix(ctx)
	items := make([]*module.Item, 0, len(ids))
	absentIds := make([]interface{}, 0)
	embedSize := 0
	for _, id := range ids {
		if embI, ok := s.embCache.GetIfPresent(id); ok {
			if emb := s.loadEmbedding(embI); len(emb) > 0 {
				item := module.NewItem(id)
				item.Embedding = emb
				items = append(items, item)
				if embedSize == 0 {
					embedSize = len(emb)
				}
				continue
			}
		}
		absentIds = append(absentIds, id)
	}
	if len(absentIds) > 0 {
		vectors, err := s.queryEmbeddings(ctx, absentIds, tableSuffix)
		if err != nil {
			ctx.LogWarning(fmt.Sprintf("module=DPPSort\tload prev page embeddings failed: %v", err))
			return items, embedSize
		}
		for _, id := range absentIds {
			vector := vectors[id.(string)]
			if len(vector) == 0 {
				continue
			}
			if s.normalizeEmb {
				normV := floats.Norm(vector, 2)
				floats.Scale(1/normV, vector)
			}
			embedSize = len(vector)
			stored := s.storeEmbedding(vector)
			s.embCache.Put(id.(string), stored)
			item := module.NewItem(id.(string))
			item.Embedding = s.loadEmbedding(stored)
			items = append(items, item)
		}
	}
	return items, embedSize
}

// loadCrossPageRows prepares finite history feature rows for the first window
// and candidate-relative exclusions for all windows, including fallback fill.
func (s *DPPSort) loadCrossPageRows(ctx *context.RecommendContext, items []*module.Item, windowSize, lenEmb int) ([][]float64, []int) {
	ids := parseLastPageItemIds(getLastPageParam(ctx, s.lastItemIdsParam))
	if len(ids) == 0 {
		return nil, nil
	}
	seen := make(map[string]bool, len(ids))
	uniq := make([]string, 0, len(ids))
	for _, id := range ids {
		if !seen[id] {
			seen[id] = true
			uniq = append(uniq, id)
		}
	}
	if len(uniq) > windowSize {
		uniq = uniq[len(uniq)-windowSize:]
	}

	existed := make([]int, 0)
	for i, item := range items {
		if seen[string(item.Id)] {
			existed = append(existed, i)
		}
	}

	prevItems, _ := s.loadPrevEmbeddings(ctx, uniq)
	prevRows := make([][]float64, 0, len(prevItems))
	for _, item := range prevItems {
		// Reuse the validated row: history hooks need not be deterministic.
		embs := s.GenerateEmbedding(ctx, item)
		if len(item.Embedding)+len(embs) != lenEmb {
			continue
		}
		if len(embs) != 0 {
			embs = append(embs, item.Embedding...)
			norm := floats.Norm(embs, 2)
			floats.Scale(1/norm, embs)
		} else {
			embs = cloneEmbedding(item.Embedding)
		}
		embs = append(embs, 1)
		floats.Scale(1/math.Sqrt2, embs)
		if hasNonFinite(embs) {
			continue
		}
		prevRows = append(prevRows, embs)
	}
	// Always log when ids were passed: prefix count=0 exposes a silently
	// ineffective warmup (all vectors missing/invalid), masked exposes dedup.
	ctx.LogInfo(fmt.Sprintf("module=DPPSort\tcross page prev ids=%d\tprefix count=%d\tmasked candidates=%d",
		len(ids), len(prevRows), len(existed)))
	return prevRows, existed
}

func (s *DPPSort) doSort(items []*module.Item, ctx *context.RecommendContext) []*module.Item {
	if len(items) == 0 {
		return make([]*module.Item, 0)
	}
	params := ctx.ExperimentResult.GetExperimentParams()
	windowSize := params.GetInt("dpp_window_size", s.windowSize)
	if windowSize <= 0 {
		ctx.LogWarning(fmt.Sprintf("module=DPPSort\tinvalid dpp_window_size=%d, fallback to %d", windowSize, s.windowSize))
		windowSize = s.windowSize
	}
	candidateCnt := params.GetInt("dpp_candidate_count", s.candidateCnt)
	minScorePercent := params.GetFloat("dpp_min_score_percent", s.minScorePercent)

	if (candidateCnt > 0 || minScorePercent > 0) && len(items) > ctx.Size {
		gosort.Sort(gosort.Reverse(ItemScoreSlice(items)))
		if candidateCnt > 0 {
			cnt := utils.MaxInt(ctx.Size, candidateCnt)
			if cnt < len(items) {
				items = items[:cnt]
			}
		}
		if minScorePercent > 0 && len(items) > ctx.Size {
			idx := ctx.Size
			maxScore := items[0].Score
			for ; idx < len(items); idx++ {
				percent := items[idx].Score / maxScore
				if percent < minScorePercent {
					break
				}
			}
			items = items[:idx]
		}
		ctx.LogInfo(fmt.Sprintf("module=DPPSort\tcandidate count=%d", len(items)))
	}

	if s.hasEmbeddingTable() {
		lenEmb, err := s.loadEmbeddingCache(ctx, items)
		if err != nil {
			ctx.LogError(fmt.Sprintf("load embedding table cache failed %v", err))
			return items
		}
		hookEmb := s.GenerateEmbedding(ctx, items[0])
		if ctx.Debug {
			if len(hookEmb) != 0 {
				ctx.LogInfo(fmt.Sprintf("find embedding table: %s, find HooksEmb, len(hookEmb)=%d", s.embeddingSource(), len(hookEmb)))
			} else {
				ctx.LogInfo(fmt.Sprintf("find embedding table: %s, not find HooksEmb", s.embeddingSource()))
			}
		}
		var prevRows [][]float64
		var prevExisted []int
		if s.crossPageEnable {
			prevRows, prevExisted = s.loadCrossPageRows(ctx, items, windowSize, lenEmb+len(hookEmb))
			// A page that cannot be filled after masking previous-page
			// duplicates falls back to the original order instead of
			// returning fewer items than requested.
			if len(prevExisted) > 0 && len(items)-len(prevExisted) < ctx.Size {
				ctx.LogInfo(fmt.Sprintf("module=DPPSort\tcross page skip dpp: selectable=%d, size=%d",
					len(items)-len(prevExisted), ctx.Size))
				return items
			}
			// existed indices are candidate-relative; the combined matrix
			// places candidates after the prefix rows
			for i := range prevExisted {
				prevExisted[i] += len(prevRows)
			}
		}
		kernelMatrix, err := s.kernelMatrix(ctx, items, lenEmb+len(hookEmb), true, prevRows)
		if err != nil {
			ctx.LogError(fmt.Sprintf("build kernel matrix failed %v", err))
			return items
		}
		slice := DPPWithWindowPrefix(kernelMatrix, ctx.Size, windowSize, len(prevRows), prevExisted)
		if ctx.Debug {
			ctx.LogDebug(fmt.Sprintf("the length of dpp-return items is %d and the ctx.size is %d, window=%d",
				len(slice), ctx.Size, windowSize))
		}
		retItems := make([]*module.Item, 0, ctx.Size)
		for _, i := range slice {
			retItems = append(retItems, items[i-len(prevRows)])
		}
		return retItems
	} else if s.hasHookFunc() {
		ctx.LogDebug("not find embedding table, find HooksEmb")
		hookEmb := s.GenerateEmbedding(ctx, items[0])
		ctx.LogDebug(fmt.Sprintf("first dpp hook emb: %v", hookEmb))
		kernelMatrix, err := s.KernelMatrix(ctx, items, len(hookEmb), false)
		if err != nil {
			ctx.LogError(fmt.Sprintf("build kernel matrix failed %v", err))
			return items
		}
		slice := DPPWithWindow(kernelMatrix, ctx.Size, windowSize)

		retItems := make([]*module.Item, 0, ctx.Size)
		for _, i := range slice {
			retItems = append(retItems, items[i])
		}
		return retItems
	} else {
		ctx.LogWarning("no embedding table and hooks")
	}
	return items
}

func (s *DPPSort) hasHookFunc() bool {
	for _, name := range s.embeddingHookNames {
		if _, ok := embeddingHooks[name]; ok {
			return true
		}
	}
	return false
}

func (s *DPPSort) GenerateEmbedding(context *context.RecommendContext, item *module.Item) []float64 {
	ret := make([]float64, 0)
	for _, name := range s.embeddingHookNames {
		if fn, ok := embeddingHooks[name]; ok {
			ret = append(ret, fn(context, item)...)
		}
	}
	return ret
}

func (s *DPPSort) KernelMatrix(context *context.RecommendContext, items []*module.Item, lenEmb int, hasTable bool) (*mat.Dense, error) {
	return s.kernelMatrix(context, items, lenEmb, hasTable, nil)
}

func (s *DPPSort) kernelMatrix(context *context.RecommendContext, items []*module.Item, lenEmb int, hasTable bool, prevRows [][]float64) (*mat.Dense, error) {
	params := context.ExperimentResult.GetExperimentParams()
	alpha := params.GetFloat("dpp_alpha", s.alpha)
	context.LogDebug(fmt.Sprintf("dpp alpha: %f", alpha))

	// ensure all relevance score are positive and not in a large range
	relevanceScore := make([]float64, len(items))
	for i, item := range items {
		relevanceScore[i] = item.Score
	}
	doNorm := params.GetInt("dpp_norm_relevance_score", 0)
	if doNorm == 1 {
		mean, variance := stat.PopMeanVariance(relevanceScore, nil)
		if mean == 0 || variance == 0 { // all item scores are zero when the model errors
			context.LogError("module=DDPSort\tall item score is zero")
			return nil, errors.New("all item score is zero")
		}
		std := math.Sqrt(variance)
		for i, x := range relevanceScore {
			relevanceScore[i] = stat.StdScore(x, mean, std)
		}
	} else if doNorm == 2 {
		maxScore := relevanceScore[0]
		minScore := relevanceScore[len(items)-1]
		scoreSpan := maxScore - minScore
		if scoreSpan == 0 { // all item scores are zero when the model errors
			context.LogError("module=DDPSort\tall item score is zero")
			return nil, errors.New("all item score is zero")
		}
		epsilon := 1e-6
		for i, x := range relevanceScore {
			relevanceScore[i] = ((x-minScore)/scoreSpan)*(1-epsilon) + epsilon
		}
	}

	itemSize := len(items)
	prevSize := len(prevRows)
	totalSize := prevSize + itemSize
	rawScores := make([]float64, 0, itemSize)
	featureMat := mat.NewDense(totalSize, lenEmb+1, nil)
	for row, item := range items {
		item.AddAlgoScore("dpp_relevance_score", relevanceScore[row])
		embs := s.GenerateEmbedding(context, item)
		if hasTable {
			itemEmb := item.Embedding
			if len(itemEmb) == 0 {
				return nil, errors.New("embedding missed during constructing KernelMatrix")
			}
			if len(embs) != 0 {
				embs = append(embs, itemEmb...)
				norm := floats.Norm(embs, 2)
				floats.Scale(1/norm, embs)
			} else {
				embs = itemEmb
			}
			if len(embs) != lenEmb {
				return nil, errors.New("the length of user-defined function is not equal")
			}
			embs = append(embs, 1)
			floats.Scale(1/math.Sqrt2, embs)
			featureMat.SetRow(prevSize+row, embs)
			rawScores = append(rawScores, math.Exp(alpha*relevanceScore[row]))
		} else if len(embs) > 0 {
			if len(embs) != lenEmb {
				return nil, errors.New("the length of user-defined function is not equal")
			}
			if s.normalizeEmb {
				norm := floats.Norm(embs, 2)
				floats.Scale(1/norm, embs)
			}
			if s.ensurePosSimilarity {
				embs = append(embs, 1)
				floats.Scale(1/math.Sqrt2, embs)
			} else {
				embs = append(embs, 0)
			}
			featureMat.SetRow(prevSize+row, embs)
			rawScores = append(rawScores, math.Exp(alpha*relevanceScore[row]))
		} else {
			context.LogWarning(fmt.Sprintf("not find embedding of item id:%s, generate random embedding", item.Id))
			embedding := make([]float64, 0, lenEmb+1)
			for i := 0; i < lenEmb; i++ {
				embedding = append(embedding, rand.NormFloat64())
			}
			normV := floats.Norm(embedding, 2)
			floats.Scale(1/normV, embedding)
			embedding = append(embedding, 1)
			floats.Scale(1/math.Sqrt2, embedding)
			featureMat.SetRow(prevSize+row, embedding)
			rawScores = append(rawScores, math.Exp(alpha*relevanceScore[row]))
		}
	}

	prevWeight := 0.0
	if prevSize > 0 {
		// Prefix rows for the previous-page items: their own relevance weight
		// cancels out of the Schur complement, so it only needs to stay on the
		// candidates' scale to keep the greedy gain clear of the epsilon cutoff.
		prevWeight = floats.Max(rawScores)
		// A finite weight can still overflow when squared in the kernel.
		if !isFinite(prevWeight * prevWeight) {
			return nil, errors.New("non-finite relevance score for cross-page prefix")
		}
		for row, values := range prevRows {
			featureMat.SetRow(row, values)
		}
	}

	var similarities mat.Dense
	similarities.Mul(featureMat, featureMat.T())
	if prevSize > 0 {
		weights := make([]float64, totalSize)
		for i := 0; i < prevSize; i++ {
			weights[i] = prevWeight
		}
		copy(weights[prevSize:], rawScores)
		// Fall back to Dense.Mul to preserve non-finite propagation.
		if scaleFiniteKernel(&similarities, weights) {
			return &similarities, nil
		}
	}
	ruDiag := mat.NewDense(totalSize, totalSize, nil)
	for i := 0; i < prevSize; i++ {
		ruDiag.Set(i, i, prevWeight)
	}
	for i, v := range rawScores {
		ruDiag.Set(prevSize+i, prevSize+i, v)
	}
	var kernelMat mat.Dense
	kernelMat.Mul(ruDiag, &similarities)
	kernelMat.Mul(&kernelMat, ruDiag)
	return &kernelMat, nil
}

// Validate before writing so rejected inputs can use the original matrix.
func scaleFiniteKernel(similarities *mat.Dense, weights []float64) bool {
	raw := similarities.RawMatrix()
	for _, w := range weights {
		if !isFinite(w) {
			return false
		}
	}
	for i, wi := range weights {
		row := raw.Data[i*raw.Stride : i*raw.Stride+len(weights)]
		for j, v := range row {
			if !isFinite(v) || !isFinite(wi*v) || !isFinite((wi*v)*weights[j]) {
				return false
			}
		}
	}
	for i, wi := range weights {
		row := raw.Data[i*raw.Stride : i*raw.Stride+len(weights)]
		for j, v := range row {
			value := (wi * v) * weights[j]
			if value == 0 {
				// Match Dense.Mul's positive-zero accumulation.
				value = 0
			}
			row[j] = value
		}
	}
	return true
}

func DPPWithWindow(L *mat.Dense, topN int, windowSize int) []int {
	return DPPWithWindowPrefix(L, topN, windowSize, 0, nil)
}

// DPPWithWindowPrefix behaves like DPPWithWindow, but the first window is
// conditioned on the prefixCount leading rows of L (the previous-page items):
// they take part in the greedy updates yet are never returned. prevExisted
// holds candidate row indices (already offset by prefixCount) that must not be
// selected, e.g. candidates already shown on the previous page.
func DPPWithWindowPrefix(L *mat.Dense, topN int, windowSize int, prefixCount int, prevExisted []int) []int {
	// Conditioning resets after the first window; cross-page safety does not.
	safe := prefixCount > 0 || len(prevExisted) > 0
	if safe {
		N, _ := L.Dims()
		seen := make(map[int]bool, len(prevExisted))
		excluded := make([]int, 0, len(prevExisted))
		for _, idx := range prevExisted {
			if idx >= prefixCount && idx < N && !seen[idx] {
				seen[idx] = true
				excluded = append(excluded, idx)
			}
		}
		prevExisted = excluded
		if available := N - prefixCount - len(excluded); topN > available {
			topN = available
		}
		if topN <= 0 {
			return make([]int, 0)
		}
	}
	result := make([]int, 0, topN)
	if topN <= windowSize {
		return dppGreedy(L, topN, prevExisted, prefixCount, safe)
	}
	// Preserve the legacy fixed-window schedule, including over-requesting.
	subResult := dppGreedy(L, windowSize, prevExisted, prefixCount, safe)
	result = append(result, subResult...)
	for i := 1; i < topN/windowSize; i++ {
		subResult := dppGreedy(L, windowSize, maskExcludedRows(result, prefixCount, prevExisted), 0, safe)
		result = append(result, subResult...)
	}
	if topN%windowSize > 0 {
		subResult := dppGreedy(L, topN%windowSize, maskExcludedRows(result, prefixCount, prevExisted), 0, safe)
		result = append(result, subResult...)
	}
	return result
}

// maskExcludedRows keeps history excluded in later windows. Allocate a new
// slice so merging never overwrites the selected results' backing array.
func maskExcludedRows(existed []int, prefixCount int, prevExisted []int) []int {
	if prefixCount == 0 && len(prevExisted) == 0 {
		return existed
	}
	masked := make([]int, 0, prefixCount+len(existed)+len(prevExisted))
	for i := 0; i < prefixCount; i++ {
		masked = append(masked, i)
	}
	masked = append(masked, existed...)
	return append(masked, prevExisted...)
}

func DPP(L *mat.Dense, topN int, existed []int) []int {
	return dppGreedy(L, topN, existed, 0, false)
}

// dppGreedy is the shared greedy DPP loop. prefixCount leading rows are forced
// selections used only for conditioning: their update steps run first and they
// are stripped from the result. A prefix row whose gain falls below epsilon is
// skipped, not aborted: unlike the argmax-selected candidates, a small gain on
// a forced row only means that history item is (near-)dependent on the earlier
// ones and carries no new diversity information.
func dppGreedy(L *mat.Dense, topN int, existed []int, prefixCount int, safe bool) []int {
	epsilon := 1e-10
	N, _ := L.Dims()
	if topN+prefixCount > N {
		topN = N - prefixCount
	}
	if topN <= 0 {
		return make([]int, 0)
	}
	Y := make([]int, 0, topN+prefixCount)
	_d2 := make([]float64, N)
	for i := 0; i < N; i++ {
		if indexOf(existed, i) < 0 {
			_d2[i] = L.At(i, i)
		} else {
			_d2[i] = math.NaN()
		}
	}

	d2 := mat.NewVecDense(N, _d2)
	c := mat.NewDense(topN+prefixCount, N, nil)
	ss := mat.NewDense(1, N, nil)
	e := mat.NewDense(1, N, nil)

	// Prefix and candidate selections share the same numerical update.
	update := func(j, k int) {
		dj := math.Sqrt(d2.AtVec(j))
		Lj := L.Slice(j, j+1, 0, N)
		if k == 0 {
			e.Scale(1/dj, Lj)
		} else {
			cj := c.Slice(0, k, j, j+1)
			ss.Mul(cj.T(), c.Slice(0, k, 0, N)) // s = <cj, ci>
			e.Sub(Lj, ss)                       // e = Lj - s
			e.Scale(1/dj, e)                    // e = e / dj
		}
		c.SetRow(k, e.RawRowView(0)) // c = [c, e]
		e.MulElem(e, e)              // e = e^2
		d2.SubVec(d2, e.RowView(0))  // d2 = d2 - e2
		d2.SetVec(j, math.NaN())
	}
	prefixSelected := 0
	for p := 0; p < prefixCount; p++ {
		dj := d2.AtVec(p)
		if !isFinite(dj) || dj < epsilon {
			d2.SetVec(p, math.NaN())
			continue
		}
		Y = append(Y, p)
		prefixSelected++
		update(p, len(Y)-1)
	}
	// MaxIdx returns row 0 for all-NaN gains. Reject it in every cross-page
	// window, while retaining the legacy behavior when safe is false.
	next := func() int {
		j := floats.MaxIdx(d2.RawVector().Data)
		if safe && !isFinite(d2.AtVec(j)) {
			return -1
		}
		return j
	}
	if j := next(); j >= 0 {
		Y = append(Y, j)
		for len(Y) < topN+prefixSelected {
			if d2.AtVec(j) < epsilon {
				break
			}
			update(j, len(Y)-1)
			j = next()
			if j < 0 {
				break
			}
			Y = append(Y, j)
		}
	}
	if len(Y) < topN+prefixSelected {
		for i := prefixCount; i < N; i++ {
			if indexOf(existed, i) < 0 && indexOf(Y, i) < 0 {
				Y = append(Y, i)
				if len(Y) == topN+prefixSelected {
					break
				}
			}
		}
	}

	return Y[prefixSelected:]
}

func indexOf(a []int, e int) int {
	n := len(a)
	var i = 0
	for ; i < n; i++ {
		if e == a[i] {
			return i
		}
	}
	return -1
}
