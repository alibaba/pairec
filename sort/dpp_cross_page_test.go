package sort

import (
	"fmt"
	"math"
	"math/rand"
	"strconv"
	"strings"
	"testing"

	"fortio.org/assert"
	"github.com/alibaba/pairec/v2/context"
	"github.com/alibaba/pairec/v2/module"
	"github.com/alibaba/pairec/v2/utils"
	"github.com/aliyun/aliyun-pairec-config-go-sdk/v2/model"
	"github.com/goburrow/cache"
	"gonum.org/v1/gonum/floats"
	"gonum.org/v1/gonum/mat"
)

// referenceDPP is a frozen copy of the greedy loop before cross-page support,
// used to pin the prefixCount=0 behavior of the refactored dppGreedy.
func referenceDPP(L *mat.Dense, topN int, existed []int) []int {
	epsilon := 1e-10
	N, _ := L.Dims()
	if topN > N {
		topN = N
	}
	Y := make([]int, 0, topN)
	_d2 := make([]float64, N)
	for i := 0; i < N; i++ {
		if indexOf(existed, i) < 0 {
			_d2[i] = L.At(i, i)
		} else {
			_d2[i] = math.NaN()
		}
	}
	j := floats.MaxIdx(_d2)
	Y = append(Y, j)

	d2 := mat.NewVecDense(N, _d2)
	c := mat.NewDense(topN, N, nil)
	ss := mat.NewDense(1, N, nil)
	e := mat.NewDense(1, N, nil)
	for len(Y) < topN {
		dj := d2.AtVec(j)
		if dj < epsilon {
			break
		}
		dj = math.Sqrt(dj)
		k := len(Y) - 1
		Lj := L.Slice(j, j+1, 0, N)
		if k == 0 {
			e.Scale(1/dj, Lj)
		} else {
			cj := c.Slice(0, k, j, j+1)
			ss.Mul(cj.T(), c.Slice(0, k, 0, N))
			e.Sub(Lj, ss)
			e.Scale(1/dj, e)
		}
		c.SetRow(k, e.RawRowView(0))
		e.MulElem(e, e)
		d2.SubVec(d2, e.RowView(0))

		d2.SetVec(j, math.NaN())
		j = floats.MaxIdx(d2.RawVector().Data)
		Y = append(Y, j)
	}
	if len(Y) < topN {
		for i := 0; i < N; i++ {
			if indexOf(existed, i) < 0 && indexOf(Y, i) < 0 {
				Y = append(Y, i)
				if len(Y) == topN {
					break
				}
			}
		}
	}
	return Y
}

func referenceDPPWithWindow(L *mat.Dense, topN int, windowSize int) []int {
	result := make([]int, 0, topN)
	if topN <= windowSize {
		return referenceDPP(L, topN, result)
	}
	for i := 0; i < topN/windowSize; i++ {
		result = append(result, referenceDPP(L, windowSize, result)...)
	}
	if topN%windowSize > 0 {
		result = append(result, referenceDPP(L, topN%windowSize, result)...)
	}
	return result
}

func randomKernel(n int, seed int64) *mat.Dense {
	rng := rand.New(rand.NewSource(seed))
	f := mat.NewDense(n, 5, nil)
	for i := 0; i < n; i++ {
		for j := 0; j < 5; j++ {
			f.Set(i, j, rng.NormFloat64())
		}
	}
	var sim mat.Dense
	sim.Mul(f, f.T())
	d := mat.NewDense(n, n, nil)
	for i := 0; i < n; i++ {
		d.Set(i, i, 0.5+rng.Float64())
	}
	var k mat.Dense
	k.Mul(d, &sim)
	k.Mul(&k, d)
	return &k
}

// TestDPPGreedyNoPrefixEquivalence pins the disabled-path behavior: with no
// prefix the refactored greedy/window functions must reproduce the original
// algorithm exactly, including the epsilon-break fallback fill.
func TestDPPGreedyNoPrefixEquivalence(t *testing.T) {
	for _, n := range []int{1, 2, 5, 12, 30} {
		for _, seed := range []int64{1, 7, 42} {
			L := randomKernel(n, seed)
			for _, topN := range []int{1, 3, n, n + 2} {
				for _, ws := range []int{1, 3, 10} {
					want := referenceDPPWithWindow(L, topN, ws)
					got := DPPWithWindow(L, topN, ws)
					assert.Equal(t, len(want), len(got))
					for i := range want {
						if want[i] != got[i] {
							t.Fatalf("n=%d seed=%d topN=%d ws=%d mismatch at %d: want %v got %v",
								n, seed, topN, ws, i, want, got)
						}
					}
				}
			}
		}
	}
	// degenerate kernel: epsilon break + input-order fallback fill
	f := mat.NewDense(8, 3, nil)
	for i := 0; i < 8; i++ {
		f.SetRow(i, []float64{1, 0.5, 0.25})
	}
	var sim mat.Dense
	sim.Mul(f, f.T())
	var L mat.Dense
	L.Scale(1, &sim)
	for _, topN := range []int{3, 8} {
		want := referenceDPPWithWindow(&L, topN, 4)
		got := DPPWithWindow(&L, topN, 4)
		assert.Equal(t, len(want), len(got))
		for i := range want {
			assert.Equal(t, want[i], got[i])
		}
	}
}

// TestDPPWithWindowPrefixEquivalence checks the mathematical contract: forcing
// the prefix rows through the greedy updates selects the same candidates as
// running the plain greedy on the Schur complement of the prefix block, which
// is the closed-form conditional kernel. The feature dimension (16) exceeds
// prefix+topN so gains stay well above float noise and the comparison is exact.
func TestDPPWithWindowPrefixEquivalence(t *testing.T) {
	for _, seed := range []int64{3, 11, 29} {
		rng := rand.New(rand.NewSource(seed))
		p, n, dim := 3, 9, 16
		f := mat.NewDense(p+n, dim, nil)
		for i := 0; i < p+n; i++ {
			for j := 0; j < dim; j++ {
				f.Set(i, j, rng.NormFloat64())
			}
		}
		var sim mat.Dense
		sim.Mul(f, f.T())
		d := mat.NewDense(p+n, p+n, nil)
		for i := 0; i < p+n; i++ {
			d.Set(i, i, 0.5+rng.Float64())
		}
		var L mat.Dense
		L.Mul(d, &sim)
		L.Mul(&L, d)

		// S = Lcc - Lcp * inv(Lpp) * Lpc
		var inv mat.Dense
		if err := inv.Inverse(L.Slice(0, p, 0, p)); err != nil {
			t.Fatalf("seed=%d inverse failed: %v", seed, err)
		}
		var tmp mat.Dense
		tmp.Mul(L.Slice(p, p+n, 0, p), &inv)
		var corr mat.Dense
		corr.Mul(&tmp, L.Slice(0, p, p, p+n))
		var S mat.Dense
		S.Sub(L.Slice(p, p+n, p, p+n), &corr)

		candidateKernel := mat.DenseCopyOf(L.Slice(p, p+n, p, p+n))
		for _, topN := range []int{2, 5, 9} {
			for _, ws := range []int{2, 3, 10} {
				for _, excluded := range [][]int{nil, {1}} {
					count := topN
					if count > n-len(excluded) {
						count = n - len(excluded)
					}
					// Only the first window uses the conditional kernel; later
					// windows reset diversity but retain every excluded row.
					want := referenceDPP(&S, utils.MinInt(count, ws), excluded)
					for len(want) < count {
						masked := append(append([]int(nil), excluded...), want...)
						next := referenceDPP(candidateKernel, utils.MinInt(count-len(want), ws), masked)
						want = append(want, next...)
					}
					combinedExcluded := make([]int, len(excluded))
					for i, row := range excluded {
						combinedExcluded[i] = p + row
					}
					got := DPPWithWindowPrefix(&L, topN, ws, p, combinedExcluded)
					assertDPPRowContract(t, got, p+n, p, count, combinedExcluded)
					for i := range want {
						if i >= len(got) || want[i] != got[i]-p {
							t.Fatalf("seed=%d topN=%d ws=%d excluded=%v: want %v got %v", seed, topN, ws, excluded, want, got)
						}
					}
				}
			}
		}
	}
}

// TestDPPWithWindowPrefixExhaustedCandidates pins the worst-case input: masked
// candidates leave fewer selectable rows than requested. The result shrinks
// instead of leaking prefix rows (which would shift the caller's index negative).
func TestDPPWithWindowPrefixExhaustedCandidates(t *testing.T) {
	L := randomKernel(6, 5) // 2 prefix rows + 4 candidates
	got := DPPWithWindowPrefix(L, 4, 10, 2, []int{2, 3, 4, 5})
	assert.Equal(t, 0, len(got))

	got = DPPWithWindowPrefix(L, 4, 10, 2, []int{3, 4, 5})
	assert.Equal(t, 1, len(got))
	assert.Equal(t, 2, got[0])

	// multi-window schedule with everything masked stays empty as well
	got = DPPWithWindowPrefix(L, 8, 3, 2, []int{2, 3, 4, 5})
	assert.Equal(t, 0, len(got))
}

// TestDPPWithWindowPrefixMultiWindowNoLeak ensures later windows never select
// the prefix rows: their diagonal carries the max candidate weight and would
// otherwise win the argmax once the first window's picks are masked out.
func TestDPPWithWindowPrefixMultiWindowNoLeak(t *testing.T) {
	L := randomKernel(12, 7) // 2 prefix rows + 10 candidates
	got := DPPWithWindowPrefix(L, 8, 3, 2, nil)
	assertDPPRowContract(t, got, 12, 2, 8, nil)
}

func newCrossPageDPP(crossPage bool) *DPPSort {
	return &DPPSort{
		embeddingDatasource: embeddingDatasource{logModule: "DPPSort", tableName: "item_embedding"},
		embCache:            cache.New(cache.WithMaximumSize(1000)),
		alpha:               1,
		windowSize:          10,
		normalizeEmb:        true,
		ensurePosSimilarity: true,
		embMissThreshold:    0.5,
		crossPageEnable:     crossPage,
		lastItemIdsParam:    defaultLastItemIdsParam,
	}
}

func putNormalizedEmb(s *DPPSort, id string, vec []float64) {
	v := cloneEmbedding(vec)
	norm := floats.Norm(v, 2)
	floats.Scale(1/norm, v)
	s.embCache.Put(id, s.storeEmbedding(v))
}

func newScoredItem(s *DPPSort, id string, score float64, vec []float64) *module.Item {
	item := module.NewItem(id)
	item.Score = score
	item.Embedding = cloneEmbedding(vec)
	// candidates must be cache-resident too: a miss would query the nil DB
	putNormalizedEmb(s, id, vec)
	return item
}

func newDPPItems(s *DPPSort, scores []float64, vectors ...[]float64) []*module.Item {
	items := make([]*module.Item, len(vectors))
	for i, vec := range vectors {
		items[i] = newScoredItem(s, "c"+strconv.Itoa(i), scores[i], vec)
	}
	return items
}

func runDPP(t *testing.T, s *DPPSort, items []*module.Item, ctx *context.RecommendContext) []*module.Item {
	t.Helper()
	data := SortData{Data: items, Context: ctx}
	if err := s.Sort(&data); err != nil {
		t.Fatal(err)
	}
	return data.Data.([]*module.Item)
}

func dppItemIDs(items []*module.Item) []string {
	ids := make([]string, len(items))
	for i, item := range items {
		ids[i] = string(item.Id)
	}
	return ids
}

func assertDPPItems(t *testing.T, items []*module.Item, count int, excluded ...string) {
	t.Helper()
	if len(items) != count {
		t.Fatalf("want %d items, got %v", count, dppItemIDs(items))
	}
	seen := make(map[string]bool)
	for _, item := range items {
		id := string(item.Id)
		if !strings.HasPrefix(id, "c") || seen[id] || utils.IndexOf(excluded, id) >= 0 {
			t.Errorf("invalid, duplicate or excluded item %s in %v", id, dppItemIDs(items))
		}
		seen[id] = true
	}
}

func newDPPContext(size int, prevIds interface{}) *context.RecommendContext {
	ctx := context.NewRecommendContext()
	ctx.Size = size
	ctx.ExperimentResult = &model.ExperimentResult{SceneName: "test"}
	features := map[string]interface{}{}
	if prevIds != nil {
		features["last_page_item_ids"] = prevIds
	}
	ctx.Param = &mockSortParam{features: features}
	return ctx
}

var (
	dppVecA = []float64{1, 0, 0, 0}
	dppVecB = []float64{0, 1, 0, 0}
	dppVecC = []float64{0, 0, 1, 0}
	dppVecD = []float64{0, 0, 0, 1}
)

// Conditioning must demote an aligned candidate despite its higher score.
func TestDPPSortCrossPageConditioning(t *testing.T) {
	newItems := func(s *DPPSort) []*module.Item {
		return newDPPItems(s, []float64{3, 2, 1, 0.5}, dppVecA, dppVecB, dppVecC, dppVecD)
	}

	t.Run("prefix_pushes_similar_candidate_down", func(t *testing.T) {
		s := newCrossPageDPP(true)
		putNormalizedEmb(s, "p1", dppVecA)
		ctx := newDPPContext(4, []interface{}{"p1"})
		result := runDPP(t, s, newItems(s), ctx)
		assertDPPItems(t, result, 4)
		assert.Equal(t, "c1", string(result[0].Id))
		for _, item := range result[:3] {
			if string(item.Id) == "c0" {
				t.Fatalf("candidate aligned with prev page item should not stay in first window: %v", result)
			}
		}
	})

	t.Run("no_prev_param_keeps_score_order", func(t *testing.T) {
		s := newCrossPageDPP(true)
		ctx := newDPPContext(4, nil)
		result := runDPP(t, s, newItems(s), ctx)
		assert.Equal(t, "c0", string(result[0].Id))
	})

	t.Run("disabled_ignores_prev_param", func(t *testing.T) {
		s := newCrossPageDPP(false)
		putNormalizedEmb(s, "p1", dppVecA)
		ctx := newDPPContext(4, []interface{}{"p1"})
		result := runDPP(t, s, newItems(s), ctx)
		assert.Equal(t, "c0", string(result[0].Id))
	})

	t.Run("deterministic", func(t *testing.T) {
		var first []string
		for run := 0; run < 2; run++ {
			s := newCrossPageDPP(true)
			putNormalizedEmb(s, "p1", dppVecA)
			ctx := newDPPContext(4, []interface{}{"p1"})
			ids := dppItemIDs(runDPP(t, s, newItems(s), ctx))
			if run == 0 {
				first = ids
			} else {
				assert.Equal(t, first, ids)
			}
		}
	})
}

// Identical embeddings exercise deduplication through epsilon fallback fill.
func TestDPPSortCrossPageDuplicateMasked(t *testing.T) {
	s := newCrossPageDPP(true)
	putNormalizedEmb(s, "p1", dppVecA)
	// identical embeddings force the epsilon break and the input-order fill
	items := newDPPItems(s, []float64{3, 2, 1, 0.5}, dppVecA, dppVecA, dppVecA, dppVecA)
	ctx := newDPPContext(3, []interface{}{"p1", "c0"})
	result := runDPP(t, s, items, ctx)
	assertDPPItems(t, result, 3, "c0")
}

// Degenerate or dimension-mismatched history must not consume output quota.
func TestDPPSortCrossPageDegeneratePrefix(t *testing.T) {
	newItems := func(s *DPPSort) []*module.Item {
		return newDPPItems(s, []float64{3, 2, 1}, dppVecA, dppVecB, dppVecC)
	}

	t.Run("duplicate_history_entries", func(t *testing.T) {
		s := newCrossPageDPP(true)
		putNormalizedEmb(s, "p1", dppVecA)
		putNormalizedEmb(s, "p2", dppVecA)
		ctx := newDPPContext(3, []interface{}{"p1", "p2"})
		result := runDPP(t, s, newItems(s), ctx)
		assert.Equal(t, 3, len(result))
		assert.Equal(t, "c1", string(result[0].Id))
	})

	t.Run("zero_vector_history_skipped", func(t *testing.T) {
		s := newCrossPageDPP(true)
		// bypass putNormalizedEmb: cache a raw zero vector, which loads as NaN
		s.embCache.Put("p1", []float64{0, 0, 0, 0})
		ctx := newDPPContext(3, []interface{}{"p1"})
		result := runDPP(t, s, newItems(s), ctx)
		assert.Equal(t, 3, len(result))
		assert.Equal(t, "c0", string(result[0].Id))
	})

	t.Run("history_dimension_mismatch_skipped", func(t *testing.T) {
		s := newCrossPageDPP(true)
		putNormalizedEmb(s, "p1", []float64{1, 0})
		ctx := newDPPContext(3, []interface{}{"p1"})
		result := runDPP(t, s, newItems(s), ctx)
		assert.Equal(t, 3, len(result))
		assert.Equal(t, "c0", string(result[0].Id))
	})
}

// Later windows must retain both prefix-row and previous-candidate exclusions.
func TestDPPSortCrossPageMultiWindow(t *testing.T) {
	for _, tc := range []struct {
		name     string
		prev     []string
		excluded []string
	}{
		{"prefix_only", []string{"p1"}, nil},
		{"duplicate_masked", []string{"p1", "c0"}, []string{"c0"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newCrossPageDPP(true)
			s.windowSize = 2
			putNormalizedEmb(s, "p1", dppVecA)
			items := newDPPItems(s, []float64{6, 5, 4, 3, 2, 1}, dppVecB, dppVecC, dppVecD,
				[]float64{1, 1, 0, 0}, []float64{0, 1, 1, 0}, []float64{0, 0, 1, 1})
			result := runDPP(t, s, items, newDPPContext(5, tc.prev))
			assertDPPItems(t, result, 5, tc.excluded...)
		})
	}
}

// Insufficient selectable candidates retain the complete original order.
func TestDPPSortCrossPageAllCandidatesMasked(t *testing.T) {
	for _, tc := range []struct {
		name string
		prev []string
	}{
		{"all_masked_falls_back", []string{"p1", "c0", "c1", "c2"}},
		{"partially_masked_falls_back", []string{"p1", "c0", "c1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newCrossPageDPP(true)
			putNormalizedEmb(s, "p1", dppVecA)
			items := newDPPItems(s, []float64{3, 2, 1}, dppVecA, dppVecB, dppVecC)
			result := runDPP(t, s, items, newDPPContext(3, tc.prev))
			assertDPPItems(t, result, 3)
			assert.Equal(t, []string{"c0", "c1", "c2"}, dppItemIDs(result))
		})
	}
}

// TestDPPSortCrossPageOutputCount checks the prefix never consumes output
// quota, including when ids are deduped and capped to the window size.
func TestDPPSortCrossPageOutputCount(t *testing.T) {
	s := newCrossPageDPP(true)
	s.windowSize = 2
	var prevIds []interface{}
	for i := 0; i < 6; i++ {
		id := "p" + strconv.Itoa(i)
		putNormalizedEmb(s, id, dppVecA)
		prevIds = append(prevIds, id)
	}
	prevIds = append(prevIds, "p0") // duplicate id

	items := newDPPItems(s, []float64{6, 5, 4, 3, 2, 1}, dppVecB, dppVecC, dppVecD,
		[]float64{1, 1, 0, 0}, []float64{0, 1, 1, 0}, []float64{0, 0, 1, 1})
	ctx := newDPPContext(5, prevIds)
	result := runDPP(t, s, items, ctx)
	assertDPPItems(t, result, 5)
}

// kernelWithDiagonals builds a PSD kernel with prescribed diagonal weights;
// with identical=true every row after the first shares one feature vector so
// greedy gains collapse and the epsilon-break fallback fill takes over.
func kernelWithDiagonals(n int, seed int64, diag map[int]float64, identical bool) *mat.Dense {
	rng := rand.New(rand.NewSource(seed))
	dim := 8
	f := mat.NewDense(n, dim, nil)
	for i := 0; i < n; i++ {
		for j := 0; j < dim; j++ {
			if identical && i > 0 {
				f.Set(i, j, float64(j+1)/float64(dim))
			} else {
				f.Set(i, j, rng.NormFloat64())
			}
		}
	}
	var sim mat.Dense
	sim.Mul(f, f.T())
	d := mat.NewDense(n, n, nil)
	for i := 0; i < n; i++ {
		w := 0.5 + rng.Float64()
		if v, ok := diag[i]; ok {
			w = v
		}
		d.Set(i, i, w)
	}
	var k mat.Dense
	k.Mul(d, &sim)
	k.Mul(&k, d)
	return &k
}

// Masking must survive full/remainder windows, absent history and fallback fill.
func TestDPPWithWindowPrefixMultiWindowKeepsPrevExisted(t *testing.T) {
	for _, tc := range []struct {
		name                    string
		n, topN, prefix, masked int
		identical               bool
	}{
		{"second_full_window", 7, 4, 1, 1, false},
		{"remainder_window", 7, 5, 1, 1, false},
		{"no_prefix_with_prev_existed", 6, 5, 0, 0, false},
		{"epsilon_fallback_fill", 7, 4, 1, 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			diag := map[int]float64{tc.masked: 10}
			if tc.identical {
				diag[tc.masked] = 0.9
				for i := 2; i < tc.n; i++ {
					diag[i] = 1
				}
			}
			L := kernelWithDiagonals(tc.n, 5, diag, tc.identical)
			excluded := []int{tc.masked}
			got := DPPWithWindowPrefix(L, tc.topN, 2, tc.prefix, excluded)
			assertDPPRowContract(t, got, tc.n, tc.prefix, tc.topN, excluded)
		})
	}
}

// Non-finite kernels must never leak prefix rows into the result.
func TestDPPWithWindowPrefixNonFiniteKernel(t *testing.T) {
	cases := []struct {
		name string
		diag map[int]float64
	}{
		{"prefix_nan", map[int]float64{0: math.NaN()}},
		{"prefix_inf", map[int]float64{0: math.Inf(1)}},
		{"candidate_inf", map[int]float64{3: math.Inf(1)}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			L := kernelWithDiagonals(7, 5, tc.diag, false)
			got := DPPWithWindowPrefix(L, 4, 2, 1, nil)
			assertDPPRowContract(t, got, 7, 1, 4, nil)
		})
	}
}

// A non-finite history hook must degrade without poisoning the result.
func TestDPPSortCrossPageNonFiniteHistory(t *testing.T) {
	embeddingHooks["st_cross_page_nan_hook"] = func(ctx *context.RecommendContext, item *module.Item) []float64 {
		if strings.HasPrefix(string(item.Id), "p") {
			return []float64{math.NaN()}
		}
		return []float64{0.5}
	}
	defer delete(embeddingHooks, "st_cross_page_nan_hook")

	s := newCrossPageDPP(true)
	s.embeddingHookNames = []string{"st_cross_page_nan_hook"}
	putNormalizedEmb(s, "p1", dppVecA)
	items := newDPPItems(s, []float64{3, 2, 1, 0.5}, dppVecA, dppVecB, dppVecC, dppVecD)
	ctx := newDPPContext(4, []interface{}{"p1"})
	result := runDPP(t, s, items, ctx)
	assertDPPItems(t, result, 4)
}

// Both exp overflow and finite weights whose square overflows retain input order.
func TestDPPSortCrossPageOverflowScores(t *testing.T) {
	if math.IsInf(math.Exp(500), 0) || !math.IsInf(math.Exp(500)*math.Exp(500), 0) {
		t.Fatal("invalid overflow fixture")
	}
	for _, tc := range []struct {
		name         string
		scores       []float64
		vectors      [][]float64
		size, window int
	}{
		{"exp_overflow", []float64{1000, 2, 1, 0.5}, [][]float64{dppVecA, dppVecB, dppVecC, dppVecD}, 4, 10},
		{"squared_weight_remainder", []float64{500, 500, 500, 500}, [][]float64{dppVecB, dppVecC, dppVecD, dppVecA}, 3, 2},
		{"squared_weight_full_window", []float64{500, 500, 500, 500}, [][]float64{dppVecB, dppVecC, dppVecD, dppVecA}, 4, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newCrossPageDPP(true)
			s.windowSize = tc.window
			putNormalizedEmb(s, "p1", dppVecA)
			items := newDPPItems(s, tc.scores, tc.vectors...)
			result := runDPP(t, s, items, newDPPContext(tc.size, []string{"p1"}))
			// The fallback keeps all input items; response truncation is downstream.
			assertDPPItems(t, result, 4)
			assert.Equal(t, []string{"c0", "c1", "c2", "c3"}, dppItemIDs(result))
		})
	}
}

// Masked candidates still reduce the quota when no history row survives.
func TestDPPWithWindowPrefixClampWithoutPrefix(t *testing.T) {
	L := kernelWithDiagonals(6, 5, nil, false)
	got := DPPWithWindowPrefix(L, 5, 2, 0, []int{0, 1, 2, 3, 4})
	assert.Equal(t, 1, len(got))
	assert.Equal(t, 5, got[0])
}

// newDPPContextWithWindowParam injects dpp_window_size through the real AB
// experiment-param path (ExpGroupConfig -> Init -> GetExperimentParams).
func newDPPContextWithWindowParam(size int, prevIds interface{}, windowSize int) *context.RecommendContext {
	ctx := newDPPContext(size, prevIds)
	er := model.NewExperimentResult("test", nil)
	// Init dereferences GlobalSceneExperimentResult for non-global scenes
	er.GlobalSceneExperimentResult = model.NewExperimentResult(model.GlobalSceneName, nil)
	er.Layers = []*model.Layer{{LayerId: 1, LayerName: "L1"}}
	er.AddMatchExperimentGroup("L1", &model.ExperimentGroup{
		ExpGroupId:     1,
		ExpGroupConfig: `{"dpp_window_size": ` + strconv.Itoa(windowSize) + `}`,
	})
	er.Init()
	ctx.ExperimentResult = er
	return ctx
}

// Invalid AB window sizes fall back to the configured window without panic.
func TestDPPSortInvalidWindowParam(t *testing.T) {
	for _, ws := range []int{-1, 0} {
		t.Run(strconv.Itoa(ws), func(t *testing.T) {
			s := newCrossPageDPP(true)
			s.windowSize = 2
			putNormalizedEmb(s, "p1", dppVecA)
			items := newDPPItems(s, []float64{3, 2, 1, 0.5}, dppVecB, dppVecC, dppVecD, []float64{1, 1, 0, 0})
			ctx := newDPPContextWithWindowParam(4, []interface{}{"p1"}, ws)
			assertDPPItems(t, runDPP(t, s, items, ctx), 4)
		})
	}
}

// Mixed NaN/finite scores must preserve output count and uniqueness.
func TestDPPSortCrossPageNaNCandidateScore(t *testing.T) {
	s := newCrossPageDPP(true)
	putNormalizedEmb(s, "p1", dppVecA)
	items := newDPPItems(s, []float64{math.NaN(), 2, 1}, dppVecB, dppVecC, dppVecD)
	ctx := newDPPContext(3, []interface{}{"p1"})
	assertDPPItems(t, runDPP(t, s, items, ctx), 3)
}

func assertDPPRowContract(t *testing.T, rows []int, n, prefixCount, count int, excluded []int) {
	t.Helper()
	if len(rows) != count {
		t.Errorf("want %d rows, got %v", count, rows)
	}
	seen := make(map[int]bool)
	for _, row := range rows {
		if row < prefixCount || row >= n || indexOf(excluded, row) >= 0 || seen[row] {
			t.Errorf("invalid, excluded or duplicate row %d in %v (prefix=%d, excluded=%v)", row, rows, prefixCount, excluded)
		}
		seen[row] = true
	}
}

// Later windows must not revive masked prefix rows when every gain is NaN.
func TestDPPWithWindowPrefixPoisonedLaterWindows(t *testing.T) {
	for _, topN := range []int{3, 4, 5} {
		t.Run(strconv.Itoa(topN), func(t *testing.T) {
			data := make([]float64, 36)
			for i := range data {
				data[i] = math.NaN()
			}
			L := mat.NewDense(6, 6, data)
			got := DPPWithWindowPrefix(L, topN, 2, 1, nil)
			assertDPPRowContract(t, got, 6, 1, topN, nil)
		})
	}
}

// Rejected history rows must not disable candidate masking on a poisoned kernel.
func TestDPPSortCrossPageNoPrefixPoisonedMask(t *testing.T) {
	s := newCrossPageDPP(true)
	s.windowSize = 2
	items := newDPPItems(s, []float64{math.NaN(), 3, 2, 1}, dppVecA, dppVecB, dppVecC, dppVecD)
	s.embCache.Put("c0", []float64{math.NaN(), 0, 0, 0})
	result := runDPP(t, s, items, newDPPContext(3, []interface{}{"c0"}))
	assertDPPItems(t, result, 3, "c0")
}

// Duplicate or invalid exclusions must not subtract availability twice.
func TestDPPWithWindowPrefixExclusionSetAccounting(t *testing.T) {
	for _, excluded := range [][]int{{1, 1}, {1, 99}, {-1, 1, 99}, {1, 1, 1, 1, 1, 1, 1}} {
		t.Run(fmt.Sprint(excluded), func(t *testing.T) {
			defer func() {
				if r := recover(); r != nil {
					t.Errorf("invalid exclusion accounting caused panic: %v", r)
				}
			}()
			L := kernelWithDiagonals(6, 5, nil, false)
			got := DPPWithWindowPrefix(L, 5, 2, 0, excluded)
			assertDPPRowContract(t, got, 6, 0, 5, []int{1})
		})
	}
}

func TestDPPCrossPageMaskSliceIsolation(t *testing.T) {
	for _, prefixCount := range []int{0, 2} {
		backing := []int{3, 4, 88, 99}
		selected := backing[:2]
		masked := maskExcludedRows(selected, prefixCount, []int{5})
		masked[0] = 77
		assert.Equal(t, []int{3, 4, 88, 99}, backing)
	}
}

// Validate history hooks once, retaining finite rows without mutating cache.
func TestDPPCrossPageHistoryHookRowsAndCacheIsolation(t *testing.T) {
	calls := make(map[string]int)
	name := "st_history_rows_audit"
	embeddingHooks[name] = func(ctx *context.RecommendContext, item *module.Item) []float64 {
		id := string(item.Id)
		calls[id]++
		switch id {
		case "p_nan":
			return []float64{math.NaN()}
		case "p_inf":
			return []float64{math.Inf(1)}
		case "p_dim":
			return []float64{1, 2}
		default:
			if calls[id] > 1 && strings.HasPrefix(id, "p_") {
				t.Errorf("history hook called twice for %s", id)
			}
			return []float64{0.5}
		}
	}
	defer delete(embeddingHooks, name)
	s := newCrossPageDPP(true)
	s.embeddingHookNames = []string{name}
	ids := []string{"p_good", "p_nan", "p_inf", "p_dim"}
	for _, id := range ids {
		putNormalizedEmb(s, id, dppVecA)
	}
	items := newDPPItems(s, []float64{3, 2, 1}, dppVecB, dppVecC, dppVecD)
	ctx := newDPPContext(3, ids)
	if _, err := s.loadEmbeddingCache(ctx, items); err != nil {
		t.Fatal(err)
	}
	rows, excluded := s.loadCrossPageRows(ctx, items, 10, 5)
	if len(rows) != 1 || len(excluded) != 0 {
		t.Fatalf("unexpected retained history: excluded=%v rows=%v", excluded, rows)
	}
	if len(rows[0]) != 6 || hasNonFinite(rows[0]) {
		t.Fatalf("invalid prepared feature row: %v", rows)
	}
	if _, err := s.kernelMatrix(ctx, items, 5, true, rows); err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		if calls[id] != 1 {
			t.Errorf("history %s hook calls=%d", id, calls[id])
		}
		cached, ok := s.embCache.GetIfPresent(id)
		if !ok {
			t.Fatalf("missing cache entry %s", id)
		}
		assert.Equal(t, dppVecA, s.loadEmbedding(cached))
	}
}

// Exercise the cross-product of history size, candidate count, exclusions,
// kernel rank, window size and output quota using valid finite inputs.
func TestDPPWithWindowPrefixFiniteContractMatrix(t *testing.T) {
	for _, p := range []int{0, 1, 3} {
		for _, n := range []int{1, 3, 8} {
			for _, degenerate := range []bool{false, true} {
				for _, seed := range []int64{1, 7, 42} {
					L := kernelWithDiagonals(p+n, seed, nil, degenerate)
					for _, excludeFirst := range []bool{false, true} {
						var excluded []int
						if excludeFirst {
							excluded = []int{p}
						}
						for _, requested := range []int{1, n, n + 2} {
							if p == 0 && !excludeFirst && requested > n {
								// The no-history legacy path deliberately keeps its
								// over-request duplicate-index behavior.
								continue
							}
							count := utils.MinInt(requested, n-len(excluded))
							for _, ws := range []int{1, 2, 3, 10} {
								t.Run(fmt.Sprintf("p%d_n%d_rank1%t_s%d_mask%t_top%d_ws%d", p, n, degenerate, seed, excludeFirst, requested, ws), func(t *testing.T) {
									got := DPPWithWindowPrefix(L, requested, ws, p, excluded)
									assertDPPRowContract(t, got, p+n, p, count, excluded)
								})
							}
						}
					}
				}
			}
		}
	}
}

// Missing or unusable history is allowed to degrade, but the historic abort
// and retrieve-id bypass paths must retain their original behavior.
func TestDPPCrossPageBypassContracts(t *testing.T) {
	t.Run("abort_keeps_score_sort", func(t *testing.T) {
		s := newCrossPageDPP(true)
		s.abortRunCnt = 3
		items := []*module.Item{module.NewItem("c0"), module.NewItem("c1")}
		items[0].Score, items[1].Score = 1, 2
		result := runDPP(t, s, items, newDPPContext(2, []string{"c1"}))
		assert.Equal(t, []string{"c1", "c0"}, dppItemIDs(result))
	})
	t.Run("excluded_recall_is_appended_unchanged", func(t *testing.T) {
		s := newCrossPageDPP(true)
		s.filterRetrieveIds = []string{"bypass"}
		items := newDPPItems(s, []float64{3, 2, 1}, dppVecA, dppVecB, dppVecC)
		items[0].RetrieveId = "bypass"
		result := runDPP(t, s, items, newDPPContext(2, []string{"c0"}))
		assertDPPItems(t, result, 3)
		assert.Equal(t, module.ItemId("c0"), result[len(result)-1].Id)
	})
}

func TestDPPSortKernelMatrixCompatibility(t *testing.T) {
	s := newCrossPageDPP(false)
	// Bind the original public signature so incompatible changes fail at
	// compile time, even if all internal callers were updated together.
	var build func(*context.RecommendContext, []*module.Item, int, bool) (*mat.Dense, error) = s.KernelMatrix
	items := newDPPItems(s, []float64{2, 1}, dppVecA, dppVecB)
	L, err := build(newDPPContext(2, nil), items, 4, true)
	if err != nil {
		t.Fatal(err)
	}
	n, m := L.Dims()
	if n != 2 || m != 2 || hasNonFinite(L.RawMatrix().Data) {
		t.Fatalf("unexpected legacy kernel: %v", L)
	}
	for i, score := range []float64{2, 1} {
		if math.Abs(L.At(i, i)-math.Exp(2*score)) > 1e-12 {
			t.Errorf("legacy diagonal changed at %d: %g", i, L.At(i, i))
		}
	}
}

func TestDPPGreedyNoPrefixNonFiniteEquivalence(t *testing.T) {
	for _, value := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		data := make([]float64, 36)
		for i := range data {
			data[i] = value
		}
		L := mat.NewDense(6, 6, data)
		for _, topN := range []int{1, 3, 8} {
			for _, ws := range []int{1, 2, 4} {
				assert.Equal(t, referenceDPPWithWindow(L, topN, ws), DPPWithWindow(L, topN, ws))
			}
		}
	}
}

// Even when intermediate arithmetic overflows, every window must return
// distinct candidate rows outside the persistent exclusion set.
func TestDPPWithWindowPrefixAbnormalContractMatrix(t *testing.T) {
	for _, p := range []int{0, 1, 2} {
		for _, value := range []float64{math.NaN(), math.Inf(1), math.Inf(-1), math.MaxFloat64} {
			for _, all := range []bool{false, true} {
				for _, ws := range []int{2, 3, 10} {
					t.Run(fmt.Sprintf("p%d_v%g_all%t_ws%d", p, value, all, ws), func(t *testing.T) {
						L := kernelWithDiagonals(p+7, 5, nil, false)
						if all {
							for i := range L.RawMatrix().Data {
								L.RawMatrix().Data[i] = value
							}
						} else {
							L.Set(p+6, p+6, value)
						}
						got := DPPWithWindowPrefix(L, 6, ws, p, []int{p})
						assertDPPRowContract(t, got, p+7, p, 6, []int{p})
					})
				}
			}
		}
	}
}

func TestDPPSortKernelMatrixPrefixLayout(t *testing.T) {
	for _, n := range []int{1, 8, 31} {
		for _, dim := range []int{4, 64} {
			for _, p := range []int{0, 1, 3} {
				for _, rank1 := range []bool{false, true} {
					t.Run(fmt.Sprintf("n%d_d%d_p%d_rank1%t", n, dim, p, rank1), func(t *testing.T) {
						rng := rand.New(rand.NewSource(42))
						s := newCrossPageDPP(p > 0)
						features := mat.NewDense(p+n, dim+1, nil)
						items := make([]*module.Item, n)
						weights := make([]float64, n)
						makeRow := func() []float64 {
							v := make([]float64, dim)
							for j := range v {
								v[j] = rng.NormFloat64()
								if rank1 {
									v[j] = float64(j + 1)
								}
							}
							floats.Scale(1/floats.Norm(v, 2), v)
							return v
						}
						for i := range items {
							items[i] = module.NewItem(fmt.Sprintf("c%d", i))
							items[i].Score = 0.25 + float64(n-i)/float64(n)
							items[i].Embedding = makeRow()
							weights[i] = math.Exp(items[i].Score)
							row := append(cloneEmbedding(items[i].Embedding), 1)
							floats.Scale(1/math.Sqrt2, row)
							features.SetRow(p+i, row)
						}
						prev := make([][]float64, p)
						for i := range prev {
							prev[i] = append(makeRow(), 1)
							floats.Scale(1/math.Sqrt2, prev[i])
							features.SetRow(i, prev[i])
						}
						var sim mat.Dense
						sim.Mul(features, features.T())
						diag := mat.NewDense(p+n, p+n, nil)
						for i := 0; i < p; i++ {
							diag.Set(i, i, floats.Max(weights))
						}
						for i, w := range weights {
							diag.Set(p+i, p+i, w)
						}
						var want mat.Dense
						want.Mul(diag, &sim)
						want.Mul(&want, diag)
						got, err := s.kernelMatrix(newDPPContext(n, nil), items, dim, true, prev)
						if err != nil {
							t.Fatal(err)
						}
						rows, cols := got.Dims()
						if rows != p+n || cols != p+n {
							t.Fatalf("unexpected kernel dimensions: %dx%d", rows, cols)
						}
						for i := 0; i < p+n; i++ {
							for j := 0; j < p+n; j++ {
								if math.Float64bits(got.At(i, j)) != math.Float64bits(want.At(i, j)) {
									t.Fatalf("kernel[%d,%d]: want %g got %g", i, j, want.At(i, j), got.At(i, j))
								}
							}
						}
						for _, ws := range []int{1, 3, 10} {
							assert.Equal(t, DPPWithWindowPrefix(&want, n, ws, p, nil), DPPWithWindowPrefix(got, n, ws, p, nil))
						}
					})
				}
			}
		}
	}
}

func TestDPPSortKernelMatrixNonFiniteCompatibility(t *testing.T) {
	for _, p := range []int{0, 1, 3} {
		for _, kind := range []string{"nan_score", "nan_embedding", "inf_embedding", "overflow_similarity", "overflow_scaling"} {
			t.Run(fmt.Sprintf("p%d_%s", p, kind), func(t *testing.T) {
				s := newCrossPageDPP(p > 0)
				items := newDPPItems(s, []float64{3, 2, 1}, dppVecA, dppVecB, dppVecC)
				switch kind {
				case "nan_score":
					items[1].Score = math.NaN()
				case "nan_embedding":
					items[1].Embedding[0] = math.NaN()
				case "inf_embedding":
					items[1].Embedding[0] = math.Inf(1)
				case "overflow_similarity":
					items[1].Embedding[0] = 1e200
				case "overflow_scaling":
					items[1].Embedding[0] = 1e150
					items[1].Score = 300
				}
				prev := make([][]float64, p)
				for i := range prev {
					prev[i] = []float64{0, 0, 0, 1 / math.Sqrt2, 1 / math.Sqrt2}
				}
				features := mat.NewDense(p+3, 5, nil)
				weights := make([]float64, 3)
				for i, row := range prev {
					features.SetRow(i, row)
				}
				for i, item := range items {
					row := append(cloneEmbedding(item.Embedding), 1)
					floats.Scale(1/math.Sqrt2, row)
					features.SetRow(p+i, row)
					weights[i] = math.Exp(item.Score)
				}
				var sim mat.Dense
				sim.Mul(features, features.T())
				diag := mat.NewDense(p+3, p+3, nil)
				for i := 0; i < p; i++ {
					diag.Set(i, i, floats.Max(weights))
				}
				for i, w := range weights {
					diag.Set(p+i, p+i, w)
				}
				var want mat.Dense
				want.Mul(diag, &sim)
				want.Mul(&want, diag)
				L, err := s.kernelMatrix(newDPPContext(3, nil), items, 4, true, prev)
				if err != nil {
					t.Fatal(err)
				}
				for i := 0; i < p+3; i++ {
					for j := 0; j < p+3; j++ {
						g, w := L.At(i, j), want.At(i, j)
						if !(math.IsNaN(g) && math.IsNaN(w)) && math.Float64bits(g) != math.Float64bits(w) {
							t.Fatalf("kernel[%d,%d]: want %g got %g", i, j, w, g)
						}
					}
				}
			})
		}
	}
}

func TestScaleFiniteKernelSuccess(t *testing.T) {
	for _, strided := range []bool{false, true} {
		for _, underflow := range []bool{false, true} {
			t.Run(fmt.Sprintf("strided%t_underflow%t", strided, underflow), func(t *testing.T) {
				parent := mat.NewDense(5, 6, nil)
				for i := range parent.RawMatrix().Data {
					parent.RawMatrix().Data[i] = 77
				}
				S := mat.NewDense(3, 3, nil)
				if strided {
					S = parent.Slice(1, 4, 2, 5).(*mat.Dense)
				}
				S.SetRow(0, []float64{4, -2, 0})
				S.SetRow(1, []float64{-2, 3, math.Copysign(0, -1)})
				S.SetRow(2, []float64{0, math.Copysign(0, -1), 2})
				weights := []float64{0.5, 2, 3}
				if underflow {
					weights[2] = math.Exp(-740)
				}
				diag := mat.NewDense(3, 3, nil)
				for i, w := range weights {
					diag.Set(i, i, w)
				}
				var want mat.Dense
				want.Mul(diag, S)
				want.Mul(&want, diag)
				storage := S.RawMatrix().Data
				if !scaleFiniteKernel(S, weights) {
					t.Fatal("finite kernel was rejected")
				}
				if &storage[0] != &S.RawMatrix().Data[0] {
					t.Fatal("scaling replaced the matrix storage")
				}
				for i := 0; i < 3; i++ {
					for j := 0; j < 3; j++ {
						if math.Float64bits(S.At(i, j)) != math.Float64bits(want.At(i, j)) {
							t.Fatalf("kernel[%d,%d]: want %g got %g", i, j, want.At(i, j), S.At(i, j))
						}
					}
				}
				for i := 0; i < 5; i++ {
					for j := 0; j < 6; j++ {
						if (!strided || i < 1 || i >= 4 || j < 2 || j >= 5) && parent.At(i, j) != 77 {
							t.Fatal("scaling wrote outside the matrix view")
						}
					}
				}
			})
		}
	}
}

func TestScaleFiniteKernelRejectKeepsMatrix(t *testing.T) {
	for _, kind := range []string{"nan_weight", "inf_weight", "nan_similarity", "inf_similarity", "left_overflow", "right_overflow"} {
		t.Run(kind, func(t *testing.T) {
			parent := mat.NewDense(5, 6, nil)
			S := parent.Slice(1, 4, 2, 5).(*mat.Dense)
			S.SetRow(0, []float64{4, -2, 0})
			S.SetRow(1, []float64{-2, 3, 0.25})
			S.SetRow(2, []float64{0, 0.25, 2})
			weights := []float64{0.5, 2, 3}
			switch kind {
			case "nan_weight":
				weights[2] = math.NaN()
			case "inf_weight":
				weights[2] = math.Inf(1)
			case "nan_similarity":
				S.Set(2, 2, math.NaN())
			case "inf_similarity":
				S.Set(2, 2, math.Inf(1))
			case "left_overflow":
				S.Set(2, 2, math.MaxFloat64)
			case "right_overflow":
				S.Set(2, 2, math.MaxFloat64/4)
			}
			before := append([]float64(nil), parent.RawMatrix().Data...)
			if scaleFiniteKernel(S, weights) {
				t.Fatal("non-finite kernel was accepted")
			}
			for i, v := range parent.RawMatrix().Data {
				if math.Float64bits(v) != math.Float64bits(before[i]) {
					t.Fatalf("rejected scaling changed storage at %d", i)
				}
			}
		})
	}
}
