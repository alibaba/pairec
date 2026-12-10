package recall

import (
	stdcontext "context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"io"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/alibaba/pairec/v2/algorithm"
	"github.com/alibaba/pairec/v2/algorithm/eas"
	"github.com/alibaba/pairec/v2/algorithm/eas/easyrec"
	"github.com/alibaba/pairec/v2/algorithm/response"
	"github.com/alibaba/pairec/v2/context"
	"github.com/alibaba/pairec/v2/module"
	pcache "github.com/alibaba/pairec/v2/persist/cache"
	"github.com/alibaba/pairec/v2/recconf"
	"github.com/goburrow/cache"
)

type vectorRecallTestAlgo struct {
	result interface{}
	calls  int
}

func (*vectorRecallTestAlgo) Init(*recconf.AlgoConfig) error { return nil }
func (a *vectorRecallTestAlgo) Run(interface{}) (interface{}, error) {
	a.calls++
	return a.result, nil
}

// Capture bound vectors and quotas without an external database.
type vectorRecallTestDB struct {
	mu     sync.Mutex
	params [][]driver.Value
}
type vectorRecallTestConnector struct{ db *vectorRecallTestDB }
type vectorRecallTestDriver struct{}
type vectorRecallTestConn struct{ db *vectorRecallTestDB }
type vectorRecallTestStmt struct{ db *vectorRecallTestDB }
type vectorRecallTestRows struct{ done bool }

func (c vectorRecallTestConnector) Connect(stdcontext.Context) (driver.Conn, error) {
	return &vectorRecallTestConn{db: c.db}, nil
}
func (vectorRecallTestConnector) Driver() driver.Driver { return vectorRecallTestDriver{} }
func (vectorRecallTestDriver) Open(string) (driver.Conn, error) {
	return nil, fmt.Errorf("use connector")
}
func (c *vectorRecallTestConn) Prepare(string) (driver.Stmt, error) {
	return &vectorRecallTestStmt{db: c.db}, nil
}
func (*vectorRecallTestConn) Close() error { return nil }
func (*vectorRecallTestConn) Begin() (driver.Tx, error) {
	return nil, fmt.Errorf("transactions not supported")
}
func (*vectorRecallTestStmt) Close() error  { return nil }
func (*vectorRecallTestStmt) NumInput() int { return 2 }
func (*vectorRecallTestStmt) Exec([]driver.Value) (driver.Result, error) {
	return nil, fmt.Errorf("exec not supported")
}
func (s *vectorRecallTestStmt) Query(args []driver.Value) (driver.Rows, error) {
	s.db.mu.Lock()
	defer s.db.mu.Unlock()
	s.db.params = append(s.db.params, append([]driver.Value(nil), args...))
	return &vectorRecallTestRows{}, nil
}
func (*vectorRecallTestRows) Columns() []string { return []string{"item_id", "distance"} }
func (*vectorRecallTestRows) Close() error      { return nil }
func (r *vectorRecallTestRows) Next(dest []driver.Value) error {
	if r.done {
		return io.EOF
	}
	r.done = true
	dest[0], dest[1] = "item", float64(1)
	return nil
}

func parseVectorRecallFixture(t *testing.T, name string, shape []int64, values []float32, extraOutput bool) []response.AlgoResponse {
	t.Helper()
	r := &eas.EasRequest{}
	r.SetResponseFunc(name)
	resp := &easyrec.TorchRecPBResponse{
		MapOutputs: map[string]*easyrec.ArrayProto{"user_emb": {
			Dtype: easyrec.ArrayDataType_DT_FLOAT, ArrayShape: &easyrec.ArrayShape{Dim: shape}, FloatVal: values,
		}},
	}
	if extraOutput {
		resp.MapOutputs["aux"] = resp.MapOutputs["user_emb"]
	}
	ret, err := r.GetResponseFunc()(resp)
	if err != nil {
		t.Fatal(err)
	}
	return ret
}

func newVectorRecallTest(t *testing.T, result interface{}) (*OnlineHologresVectorRecall, *vectorRecallTestAlgo, *vectorRecallTestDB) {
	t.Helper()
	algo := &vectorRecallTestAlgo{result: result}
	algorithm.RegisterAlgorithm(t.Name(), algo)
	db := &vectorRecallTestDB{}
	sqlDB := sql.OpenDB(vectorRecallTestConnector{db: db})
	t.Cleanup(func() { sqlDB.Close() })
	return &OnlineHologresVectorRecall{
		BaseRecall: &BaseRecall{modelName: "test_recall", recallAlgo: t.Name(), recallCount: 4},
		db:         sqlDB, sql: "SELECT item_id, distance WHERE vector=$1 LIMIT $2",
		recallAlgoType: eas.Eas_Processor_EASYREC, userVectorCache: cache.New(cache.WithMaximumSize(10)),
	}, algo, db
}

func TestOnlineHologresVectorRecallTorchrecVectors(t *testing.T) {
	for _, tc := range []struct {
		name, parser string
		shape        []int64
		values       []float32
		vectors      []string
	}{
		{"single", "torchrecEmbeddingResponseFunc", []int64{1, 2}, []float32{0.1, 0.2}, []string{"{0.1,0.2}"}},
		{"multi_2d", "torchrecMultiEmbeddingResponseFunc", []int64{1, 2}, []float32{0.1, 0.2}, []string{"{0.1,0.2}"}},
		{"multi_3d", "torchrecMultiEmbeddingResponseFunc", []int64{1, 2, 2}, []float32{0.1, 0.2, 0.3, 0.4}, []string{"{0.1,0.2}", "{0.3,0.4}"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, algo, db := newVectorRecallTest(t, parseVectorRecallFixture(t, tc.parser, tc.shape, tc.values, false))
			for i := 0; i < 2; i++ {
				ret := r.GetCandidateItems(module.NewUser("user"), context.NewRecommendContext())
				if len(ret) != len(tc.vectors) {
					t.Fatalf("want %d vector results, got %d", len(tc.vectors), len(ret))
				}
			}
			if algo.calls != 1 {
				t.Fatalf("valid vectors not cached: model calls=%d", algo.calls)
			}
			cached, ok := r.userVectorCache.GetIfPresent("user")
			var serialized []string
			for _, vector := range tc.vectors {
				serialized = append(serialized, strings.TrimSuffix(strings.TrimPrefix(vector, "{"), "}"))
			}
			wantCache := strings.Join(serialized, "|")
			if !ok || cached != wantCache {
				t.Fatalf("cache want %q got %v", wantCache, cached)
			}
			db.mu.Lock()
			defer db.mu.Unlock()
			var got []string
			for _, args := range db.params {
				got = append(got, args[0].(string))
				if args[1] != int64(4/len(tc.vectors)) {
					t.Errorf("incorrect per-vector quota: %v", args)
				}
			}
			want := append(append([]string(nil), tc.vectors...), tc.vectors...)
			sort.Strings(got)
			sort.Strings(want)
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("queried vectors want %v got %v", want, got)
			}
		})
	}
}

// Only the new recall consumer rejects ambiguity; the public parsers still succeed.
func TestOnlineHologresVectorRecallRejectsMultipleTorchrecOutputs(t *testing.T) {
	for _, parser := range []string{"torchrecEmbeddingResponseFunc", "torchrecMultiEmbeddingResponseFunc"} {
		t.Run(parser, func(t *testing.T) {
			result := parseVectorRecallFixture(t, parser, []int64{1, 2}, []float32{0.1, 0.2}, true)
			r, algo, db := newVectorRecallTest(t, result)
			for i := 0; i < 2; i++ {
				ctx := context.NewRecommendContext()
				ctx.RecommendId = "multi_output_retry"
				if got := r.GetCandidateItems(module.NewUser("user"), ctx); len(got) != 0 {
					t.Fatalf("ambiguous output reached recall: %v", got)
				}
				if _, ok := r.userVectorCache.GetIfPresent("user"); ok {
					t.Fatal("ambiguous embedding cached")
				}
				logs := strings.Join(ctx.Log, "\n")
				if strings.Count(logs, "error=multiple TorchRec outputs, count=2") != 1 || strings.Contains(logs, "error=empty user embedding") {
					t.Fatal("expected one ambiguity error without a redundant empty-embedding warning")
				}
			}
			if algo.calls != 2 || len(db.params) != 0 {
				t.Fatalf("model calls=%d queries=%d", algo.calls, len(db.params))
			}
			// Rejecting a fresh vector must not bypass existing result-cache fallback.
			resultCache := pcache.NewLocalCache()
			if err := resultCache.StartAndGC(`{"defaultExpiration":60,"cleanupInterval":0}`); err != nil {
				t.Fatal(err)
			}
			r.cache = resultCache
			if err := resultCache.Put("user", []byte("cached_item::0.7"), 0); err != nil {
				t.Fatal(err)
			}
			got := r.GetCandidateItems(module.NewUser("user"), context.NewRecommendContext())
			if len(got) != 1 || got[0].Id != "cached_item" || got[0].Score != 0.7 || len(db.params) != 0 {
				t.Fatalf("result-cache fallback changed: %v", got)
			}
			if _, ok := r.userVectorCache.GetIfPresent("user"); ok {
				t.Fatal("result-cache hit must not cache the rejected embedding")
			}
		})
	}
}

func TestOnlineHologresVectorRecallLegacyTFOutputs(t *testing.T) {
	for _, vector := range []string{"0.1,0.2", "0.1,0.2|0.3,0.4"} {
		t.Run(vector, func(t *testing.T) {
			parse := &eas.EasRequest{}
			parse.SetResponseFunc("easyrecUserEmbResponseFunc")
			result, err := parse.GetResponseFunc()(&easyrec.PBResponse{TfOutputs: map[string]*easyrec.ArrayProto{
				"user_emb": {Dtype: easyrec.ArrayDataType_DT_STRING, StringVal: [][]byte{[]byte(vector)}},
				"aux":      {Dtype: easyrec.ArrayDataType_DT_FLOAT, FloatVal: []float32{9}},
			}})
			if err != nil {
				t.Fatal(err)
			}
			r, algo, db := newVectorRecallTest(t, result)
			vectors := strings.Split(vector, "|")
			for i := 0; i < 2; i++ {
				if got := r.GetCandidateItems(module.NewUser("user"), context.NewRecommendContext()); len(got) != len(vectors) {
					t.Fatalf("legacy TF recall count=%d", len(got))
				}
			}
			if cached, ok := r.userVectorCache.GetIfPresent("user"); !ok || cached != vector || algo.calls != 1 {
				t.Fatalf("legacy cache changed: cached=%v calls=%d", cached, algo.calls)
			}
			var got []string
			for _, args := range db.params {
				got = append(got, args[0].(string))
				if args[1] != int64(4/len(vectors)) {
					t.Errorf("legacy quota changed: %v", args)
				}
			}
			var want []string
			for _, v := range vectors {
				want = append(want, "{"+v+"}", "{"+v+"}")
			}
			sort.Strings(got)
			sort.Strings(want)
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("legacy queries want %v got %v", want, got)
			}
		})
	}
}

func TestOnlineHologresVectorRecallEmptyEmbeddingRetries(t *testing.T) {
	for _, tc := range []struct {
		name   string
		result interface{}
		marker string
	}{
		{"empty_torchrec", parseVectorRecallFixture(t, "torchrecEmbeddingResponseFunc", []int64{1, 0}, nil, false), "error=empty user embedding"},
		{"empty_easyrec", []response.AlgoResponse{&eas.EasyrecUserEmbResponse{}}, "error=empty user embedding"},
		{"no_responses", []response.AlgoResponse{}, "error=empty user embedding"},
		{"wrong_response", []response.AlgoResponse{&eas.EasyrecResponse{}}, "error=unexpected response type"},
		{"wrong_outer_type", "invalid", "error=empty user embedding"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, algo, db := newVectorRecallTest(t, tc.result)
			for i := 0; i < 2; i++ {
				ctx := context.NewRecommendContext()
				ctx.RecommendId = "empty_retry"
				if ret := r.GetCandidateItems(module.NewUser("user"), ctx); len(ret) != 0 {
					t.Fatalf("empty embedding queried candidates: %v", ret)
				}
				logs := strings.Join(ctx.Log, "\n")
				if strings.Count(logs, tc.marker) != 1 || strings.Count(logs, "error=") != 1 {
					t.Fatalf("expected a single %q diagnostic, got %s", tc.marker, logs)
				}
				if _, ok := r.userVectorCache.GetIfPresent("user"); ok {
					t.Fatal("empty embedding was cached")
				}
			}
			if algo.calls != 2 || len(db.params) != 0 {
				t.Fatalf("model calls=%d queries=%d", algo.calls, len(db.params))
			}
		})
	}
}
