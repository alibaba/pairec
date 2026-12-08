package sort

import (
	"math"
	"math/rand"
	"strconv"
	"testing"

	"fortio.org/assert"
	"github.com/alibaba/pairec/v2/context"
	"github.com/alibaba/pairec/v2/module"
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

		for _, topN := range []int{2, 5, 9} {
			got := DPPWithWindowPrefix(&L, topN, 10, p, nil)
			want := referenceDPP(&S, topN, nil)
			assert.Equal(t, len(want), len(got))
			for i := range want {
				// got holds combined-matrix indices; shift back to candidates
				if want[i] != got[i]-p {
					t.Fatalf("seed=%d topN=%d mismatch at %d: want %v got %v", seed, topN, i, want, got)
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
	assert.Equal(t, 8, len(got))
	seen := make(map[int]bool)
	for _, idx := range got {
		if idx < 2 {
			t.Fatalf("prefix row leaked into result: %v", got)
		}
		assert.Equal(t, false, seen[idx])
		seen[idx] = true
	}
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

// TestDPPSortCrossPageConditioning verifies the prefix actually diversifies:
// the candidate aligned with the previous-page item loses its top spot even
// though it has the highest relevance score.
func TestDPPSortCrossPageConditioning(t *testing.T) {
	newItems := func(s *DPPSort) []*module.Item {
		return []*module.Item{
			newScoredItem(s, "c0", 3, dppVecA),
			newScoredItem(s, "c1", 2, dppVecB),
			newScoredItem(s, "c2", 1, dppVecC),
			newScoredItem(s, "c3", 0.5, dppVecD),
		}
	}

	t.Run("prefix_pushes_similar_candidate_down", func(t *testing.T) {
		s := newCrossPageDPP(true)
		putNormalizedEmb(s, "p1", dppVecA)
		ctx := newDPPContext(4, []interface{}{"p1"})
		sortData := SortData{Data: newItems(s), Context: ctx}
		assert.Equal(t, nil, s.Sort(&sortData))
		result := sortData.Data.([]*module.Item)
		assert.Equal(t, 4, len(result))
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
		sortData := SortData{Data: newItems(s), Context: ctx}
		assert.Equal(t, nil, s.Sort(&sortData))
		result := sortData.Data.([]*module.Item)
		assert.Equal(t, "c0", string(result[0].Id))
	})

	t.Run("disabled_ignores_prev_param", func(t *testing.T) {
		s := newCrossPageDPP(false)
		putNormalizedEmb(s, "p1", dppVecA)
		ctx := newDPPContext(4, []interface{}{"p1"})
		sortData := SortData{Data: newItems(s), Context: ctx}
		assert.Equal(t, nil, s.Sort(&sortData))
		result := sortData.Data.([]*module.Item)
		assert.Equal(t, "c0", string(result[0].Id))
	})

	t.Run("deterministic", func(t *testing.T) {
		var first []string
		for run := 0; run < 2; run++ {
			s := newCrossPageDPP(true)
			putNormalizedEmb(s, "p1", dppVecA)
			ctx := newDPPContext(4, []interface{}{"p1"})
			sortData := SortData{Data: newItems(s), Context: ctx}
			assert.Equal(t, nil, s.Sort(&sortData))
			var ids []string
			for _, item := range sortData.Data.([]*module.Item) {
				ids = append(ids, string(item.Id))
			}
			if run == 0 {
				first = ids
			} else {
				assert.Equal(t, first, ids)
			}
		}
	})
}

// TestDPPSortCrossPageDuplicateMasked ensures a candidate already shown on the
// previous page never reappears, even through the epsilon-break fallback fill.
func TestDPPSortCrossPageDuplicateMasked(t *testing.T) {
	s := newCrossPageDPP(true)
	putNormalizedEmb(s, "p1", dppVecA)
	// identical embeddings force the epsilon break and the input-order fill
	items := []*module.Item{
		newScoredItem(s, "c0", 3, dppVecA),
		newScoredItem(s, "c1", 2, dppVecA),
		newScoredItem(s, "c2", 1, dppVecA),
		newScoredItem(s, "c3", 0.5, dppVecA),
	}
	ctx := newDPPContext(3, []interface{}{"p1", "c0"})
	sortData := SortData{Data: items, Context: ctx}
	assert.Equal(t, nil, s.Sort(&sortData))
	result := sortData.Data.([]*module.Item)
	assert.Equal(t, 3, len(result))
	for _, item := range result {
		if string(item.Id) == "c0" {
			t.Fatalf("previous page candidate leaked into result: %v", result)
		}
	}
}

// TestDPPSortCrossPageDegeneratePrefix covers near-duplicate and zero-vector
// history entries: they are skipped without aborting the run or leaking NaN.
func TestDPPSortCrossPageDegeneratePrefix(t *testing.T) {
	newItems := func(s *DPPSort) []*module.Item {
		return []*module.Item{
			newScoredItem(s, "c0", 3, dppVecA),
			newScoredItem(s, "c1", 2, dppVecB),
			newScoredItem(s, "c2", 1, dppVecC),
		}
	}

	t.Run("duplicate_history_entries", func(t *testing.T) {
		s := newCrossPageDPP(true)
		putNormalizedEmb(s, "p1", dppVecA)
		putNormalizedEmb(s, "p2", dppVecA)
		ctx := newDPPContext(3, []interface{}{"p1", "p2"})
		sortData := SortData{Data: newItems(s), Context: ctx}
		assert.Equal(t, nil, s.Sort(&sortData))
		result := sortData.Data.([]*module.Item)
		assert.Equal(t, 3, len(result))
		assert.Equal(t, "c1", string(result[0].Id))
	})

	t.Run("zero_vector_history_skipped", func(t *testing.T) {
		s := newCrossPageDPP(true)
		// bypass putNormalizedEmb: cache a raw zero vector, which loads as NaN
		s.embCache.Put("p1", []float64{0, 0, 0, 0})
		ctx := newDPPContext(3, []interface{}{"p1"})
		sortData := SortData{Data: newItems(s), Context: ctx}
		assert.Equal(t, nil, s.Sort(&sortData))
		result := sortData.Data.([]*module.Item)
		assert.Equal(t, 3, len(result))
		assert.Equal(t, "c0", string(result[0].Id))
	})

	t.Run("history_dimension_mismatch_skipped", func(t *testing.T) {
		s := newCrossPageDPP(true)
		putNormalizedEmb(s, "p1", []float64{1, 0})
		ctx := newDPPContext(3, []interface{}{"p1"})
		sortData := SortData{Data: newItems(s), Context: ctx}
		assert.Equal(t, nil, s.Sort(&sortData))
		result := sortData.Data.([]*module.Item)
		assert.Equal(t, 3, len(result))
		assert.Equal(t, "c0", string(result[0].Id))
	})
}

// TestDPPSortCrossPageMultiWindow exercises ctx.Size > windowSize with a
// prefix: later windows must not select the prefix rows (negative index panic).
func TestDPPSortCrossPageMultiWindow(t *testing.T) {
	s := newCrossPageDPP(true)
	s.windowSize = 2
	putNormalizedEmb(s, "p1", dppVecA)
	vecs := [][]float64{dppVecB, dppVecC, dppVecD, {1, 1, 0, 0}, {0, 1, 1, 0}, {0, 0, 1, 1}}
	var items []*module.Item
	for i, vec := range vecs {
		items = append(items, newScoredItem(s, "c"+strconv.Itoa(i), float64(6-i), vec))
	}
	ctx := newDPPContext(5, []interface{}{"p1"})
	sortData := SortData{Data: items, Context: ctx}
	assert.Equal(t, nil, s.Sort(&sortData))
	result := sortData.Data.([]*module.Item)
	assert.Equal(t, 5, len(result))
	seen := make(map[string]bool)
	for _, item := range result {
		id := string(item.Id)
		assert.Equal(t, false, seen[id])
		seen[id] = true
		assert.Equal(t, true, len(id) > 0 && id[0] == 'c')
	}
}

// TestDPPSortCrossPageAllCandidatesMasked pins the worst-case input: previous
// page ids leave fewer selectable candidates than ctx.Size. The whole DPP run
// is skipped and the original order is returned instead of a shorter page.
func TestDPPSortCrossPageAllCandidatesMasked(t *testing.T) {
	newItems := func(s *DPPSort) []*module.Item {
		return []*module.Item{
			newScoredItem(s, "c0", 3, dppVecA),
			newScoredItem(s, "c1", 2, dppVecB),
			newScoredItem(s, "c2", 1, dppVecC),
		}
	}
	assertOriginalOrder := func(t *testing.T, result []*module.Item) {
		assert.Equal(t, 3, len(result))
		for i, id := range []string{"c0", "c1", "c2"} {
			assert.Equal(t, id, string(result[i].Id))
		}
	}

	t.Run("all_masked_falls_back", func(t *testing.T) {
		s := newCrossPageDPP(true)
		putNormalizedEmb(s, "p1", dppVecA)
		ctx := newDPPContext(3, []interface{}{"p1", "c0", "c1", "c2"})
		sortData := SortData{Data: newItems(s), Context: ctx}
		assert.Equal(t, nil, s.Sort(&sortData))
		assertOriginalOrder(t, sortData.Data.([]*module.Item))
	})

	t.Run("partially_masked_falls_back", func(t *testing.T) {
		s := newCrossPageDPP(true)
		putNormalizedEmb(s, "p1", dppVecA)
		ctx := newDPPContext(3, []interface{}{"p1", "c0", "c1"})
		sortData := SortData{Data: newItems(s), Context: ctx}
		assert.Equal(t, nil, s.Sort(&sortData))
		assertOriginalOrder(t, sortData.Data.([]*module.Item))
	})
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

	var items []*module.Item
	vecs := [][]float64{dppVecB, dppVecC, dppVecD, {1, 1, 0, 0}, {0, 1, 1, 0}, {0, 0, 1, 1}}
	for i, vec := range vecs {
		items = append(items, newScoredItem(s, "c"+strconv.Itoa(i), float64(6-i), vec))
	}
	ctx := newDPPContext(5, prevIds)
	sortData := SortData{Data: items, Context: ctx}
	assert.Equal(t, nil, s.Sort(&sortData))
	result := sortData.Data.([]*module.Item)
	assert.Equal(t, 5, len(result))
	seen := make(map[string]bool)
	for _, item := range result {
		id := string(item.Id)
		assert.Equal(t, false, seen[id])
		seen[id] = true
		assert.Equal(t, false, len(id) > 0 && id[0] == 'p')
	}
}