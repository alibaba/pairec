package module

import (
	stdcontext "context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"
	"unsafe"

	"github.com/alibaba/pairec/v2/context"
	"github.com/alibaba/pairec/v2/datasource/hbase_thrift"
	"github.com/alibaba/pairec/v2/datasource/hbase_thrift/gen-go/hbase"
	"github.com/alibaba/pairec/v2/persist/fs"
	"github.com/alibaba/pairec/v2/persist/tablestoredb"
	"github.com/alibaba/pairec/v2/recconf"
	"github.com/aliyun/aliyun-pai-featurestore-go-sdk/v2/api"
	"github.com/aliyun/aliyun-pai-featurestore-go-sdk/v2/domain"
	"github.com/aliyun/aliyun-tablestore-go-sdk/tablestore"
	"github.com/aliyun/aliyun-tablestore-go-sdk/tablestore/otsprotocol"
	"github.com/apache/thrift/lib/go/thrift"
	"github.com/expr-lang/expr"
	"github.com/goburrow/cache"
	"github.com/golang/protobuf/proto"
)

type candidateFeatureView struct {
	domain.FeatureView
	read func([]interface{}) ([]map[string]any, error)
}

func (v *candidateFeatureView) GetOnlineFeatures(keys []interface{}, _ []string, _ map[string]string) ([]map[string]any, error) {
	return v.read(keys)
}
func (*candidateFeatureView) GetFeatureEntityName() string { return "entity" }

func candidateFSClient(view *candidateFeatureView) *fs.FSClient {
	project := &domain.Project{FeatureEntityMap: map[string]*domain.FeatureEntity{
		"entity": domain.NewFeatureEntity(&api.FeatureEntity{FeatureEntityJoinid: "item_id"}),
	}}
	project.FeatureViewMap.Store("view", view)
	client := &fs.FSClient{}
	// Seed SDK metadata only; the real DAO Filter and cache paths still execute.
	field := reflect.ValueOf(client).Elem().FieldByName("project")
	reflect.NewAt(field.Type(), unsafe.Pointer(field.UnsafeAddr())).Elem().Set(reflect.ValueOf(project))
	return client
}

func TestFeatureStoreJoinColumnPrecedence(t *testing.T) {
	for _, join := range []string{"item_id", "key"} {
		for _, negative := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/negative=%v", join, negative), func(t *testing.T) {
				row := map[string]any{join: "shared"}
				if join != "item_id" {
					row["item_id"] = "backend_id"
				}
				view := &candidateFeatureView{read: func([]interface{}) ([]map[string]any, error) {
					if negative {
						return nil, nil
					}
					return []map[string]any{row}, nil
				}}
				client := candidateFSClient(view)
				client.GetProject().FeatureEntityMap["entity"] = domain.NewFeatureEntity(&api.FeatureEntity{FeatureEntityJoinid: join})
				program, err := expr.Compile(`"shared"`)
				if err != nil {
					t.Fatal(err)
				}
				dao := &ItemStateFilterFeatureStoreDao{fsClient: client, table: "view", generateUserProgram: program,
					itmCache: cache.New(cache.WithMaximumSize(20)), defaultFieldValues: map[string]any{"item_id": "shared"}}
				for attempt := 0; attempt < 2; attempt++ {
					item := NewItem("candidate")
					if got := dao.Filter(NewUser("u1"), []*Item{item}, context.NewRecommendContext()); len(got) != 1 {
						t.Fatal("candidate missing")
					}
					want := "candidate"
					if negative {
						want = "shared"
					} else if join != "item_id" {
						want = "backend_id"
					}
					if got := item.StringProperty("item_id"); got != want {
						t.Fatalf("attempt=%d item_id=%s want=%s", attempt, got, want)
					}
				}
			})
		}
	}
}

func TestFeatureStoreInheritedNegativeCachePreservesDefaultItemID(t *testing.T) {
	var calls atomic.Int32
	view := &candidateFeatureView{read: func([]interface{}) ([]map[string]any, error) {
		calls.Add(1)
		return nil, nil
	}}
	client := candidateFSClient(view)
	program, err := expr.Compile(`"shared"`)
	if err != nil {
		t.Fatal(err)
	}
	sharedCache := cache.New(cache.WithMaximumSize(20))
	filter := NewFilterParamWithConfig([]recconf.FilterParamConfig{
		{Operator: "expression", Value: `item.item_id == "shared"`},
	})
	oldDao := &ItemStateFilterFeatureStoreDao{
		fsClient:            client,
		table:               "view",
		filterParam:         filter,
		generateUserProgram: program,
		itmCache:            sharedCache,
		defaultFieldValues:  map[string]any{"item_id": "shared"},
	}
	newDao := &ItemStateFilterFeatureStoreDao{
		fsClient:            client,
		table:               "view",
		filterParam:         filter,
		generateUserProgram: program,
		itmCache:            sharedCache,
		defaultFieldValues:  map[string]any{"item_id": "shared"},
	}

	first := NewItem("candidate")
	if got := oldDao.Filter(NewUser("u1"), []*Item{first}, context.NewRecommendContext()); len(got) != 1 || first.StringProperty("item_id") != "shared" {
		t.Fatalf("oldDao got=%d item_id=%q", len(got), first.StringProperty("item_id"))
	}
	if calls.Load() != 1 {
		t.Fatalf("calls=%d want=1", calls.Load())
	}

	second := NewItem("candidate")
	if got := newDao.Filter(NewUser("u1"), []*Item{second}, context.NewRecommendContext()); len(got) != 1 || second.StringProperty("item_id") != "shared" {
		t.Fatalf("newDao inherited negative cache got=%d item_id=%q", len(got), second.StringProperty("item_id"))
	}
	if calls.Load() != 1 {
		t.Fatalf("expected inherited cache hit, calls=%d want=1", calls.Load())
	}

	sharedCache.InvalidateAll()
	third := NewItem("candidate")
	if got := newDao.Filter(NewUser("u1"), []*Item{third}, context.NewRecommendContext()); len(got) != 1 || third.StringProperty("item_id") != "shared" {
		t.Fatalf("newDao after cache expiry got=%d item_id=%q", len(got), third.StringProperty("item_id"))
	}
	if calls.Load() != 2 {
		t.Fatalf("calls=%d want=2", calls.Load())
	}
}

func candidatePair(id string, reverse bool) ([]*Item, *Item) {
	high, low := NewItem(id), NewItem(id)
	high.Score, high.RetrieveId = 0.8, "r1"
	low.Score, low.RetrieveId = 0.2, "r2"
	if reverse {
		return []*Item{low, high}, high
	}
	return []*Item{high, low}, high
}

func candidateFilter() *FilterParam {
	return NewFilterParamWithConfig([]recconf.FilterParamConfig{{Operator: "expression", Value: `item.score > 0.5 && item.recall_name == "r1"`}})
}

func TestFeatureStoreCandidateIsolation(t *testing.T) {
	for _, mode := range []string{"query", "cache", "negative", "error", "transform"} {
		for _, reverse := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/reverse=%v", mode, reverse), func(t *testing.T) {
				var calls atomic.Int32
				row := map[string]any{"item_id": "shared", "state": 1}
				view := &candidateFeatureView{read: func(keys []interface{}) ([]map[string]any, error) {
					calls.Add(1)
					if len(keys) != 1 || keys[0] != "shared" {
						return nil, fmt.Errorf("query keys must be deduplicated: %v", keys)
					}
					if mode == "error" {
						return nil, fmt.Errorf("backend error")
					}
					if mode == "negative" {
						return nil, nil
					}
					return []map[string]any{row}, nil
				}}
				program, err := expr.Compile(`"shared"`)
				if err != nil {
					t.Fatal(err)
				}
				dao := &ItemStateFilterFeatureStoreDao{fsClient: candidateFSClient(view), table: "view", filterParam: candidateFilter(), generateUserProgram: program,
					itmCache: cache.New(cache.WithMaximumSize(20)), defaultFieldValues: map[string]any{"state": 1}}
				if mode == "cache" {
					dao.itmCache.Put("shared", row)
				}
				var transformed atomic.Int32
				if mode == "transform" {
					dao.transFunc = func(_ *User, item *Item, _ *context.RecommendContext) {
						transformed.Add(1)
						item.AddProperty("transformed", 1)
					}
				}
				for attempt := 0; attempt < 2; attempt++ {
					items, high := candidatePair("same", reverse)
					// Different ids can still share the generated query key.
					if !reverse {
						items[1].Id = "other"
					} else {
						items[0].Id = "other"
					}
					got := dao.Filter(NewUser("u1"), items, context.NewRecommendContext())
					if mode == "error" {
						if len(got) != 2 {
							t.Fatalf("fail-open changed: %v", got)
						}
					} else if len(got) != 1 || got[0] != high {
						t.Fatalf("candidate results mixed: %v", got)
					}
					for _, item := range items {
						if _, exists := item.GetProperties()["score"]; exists {
							t.Fatal("score leaked into item properties")
						}
						if mode != "error" && mode != "negative" && item.StringProperty("item_id") != string(item.Id) {
							t.Fatal("query identity leaked into candidate")
						}
					}
				}
				wantCalls := int32(1)
				if mode == "cache" {
					wantCalls = 0
				} else if mode == "error" {
					wantCalls = 2
				}
				if calls.Load() != wantCalls || mode == "transform" && transformed.Load() != 4 {
					t.Fatalf("calls=%d transforms=%d", calls.Load(), transformed.Load())
				}
				if row["item_id"] != "shared" || len(row) != 2 {
					t.Fatalf("shared row polluted: %v", row)
				}
			})
		}
	}
}

func TestFeatureStoreCandidateBatches(t *testing.T) {
	var queried atomic.Int32
	view := &candidateFeatureView{read: func(keys []interface{}) ([]map[string]any, error) {
		if len(keys) > requestCount {
			return nil, fmt.Errorf("batch exceeded: %d", len(keys))
		}
		queried.Add(int32(len(keys)))
		rows := make([]map[string]any, 0, len(keys))
		for _, key := range keys {
			rows = append(rows, map[string]any{"item_id": key, "state": 1})
		}
		return rows, nil
	}}
	dao := &ItemStateFilterFeatureStoreDao{fsClient: candidateFSClient(view), table: "view", filterParam: candidateFilter()}
	var items, want []*Item
	for i := 0; i < requestCount+5; i++ {
		pair, high := candidatePair(fmt.Sprint(i), i%2 == 0)
		items, want = append(items, pair...), append(want, high)
	}
	got := dao.Filter(NewUser("u1"), items, context.NewRecommendContext())
	if !reflect.DeepEqual(got, want) || queried.Load() != int32(len(want)) {
		t.Fatalf("candidates=%d want=%d queried=%d", len(got), len(want), queried.Load())
	}
}

func TestFeatureStoreSparseCacheMissBatches(t *testing.T) {
	var calls, queried atomic.Int32
	view := &candidateFeatureView{read: func(keys []interface{}) ([]map[string]any, error) {
		calls.Add(1)
		queried.Add(int32(len(keys)))
		rows := make([]map[string]any, 0, len(keys))
		for _, key := range keys {
			rows = append(rows, map[string]any{"item_id": key, "state": 1})
		}
		return rows, nil
	}}
	itmCache := cache.New(cache.WithMaximumSize(requestCount * 5))
	dao := &ItemStateFilterFeatureStoreDao{
		fsClient:    candidateFSClient(view),
		table:       "view",
		filterParam: candidateFilter(),
		itmCache:    itmCache,
	}
	missIndices := map[int]bool{
		0:                true,
		requestCount:     true,
		requestCount * 2: true,
		requestCount * 3: true,
	}
	var items, want []*Item
	for i := 0; i < requestCount*3+5; i++ {
		id := fmt.Sprintf("item_%d", i)
		if !missIndices[i] {
			itmCache.Put(id, map[string]any{"item_id": id, "state": 1})
			item := NewItem(id)
			item.Score, item.RetrieveId = 0.8, "r1"
			items, want = append(items, item), append(want, item)
			continue
		}
		// Include duplicate candidates for each sparse miss key to verify dedup batching.
		pair, high := candidatePair(id, i%2 == 0)
		items, want = append(items, pair...), append(want, high)
	}
	got := dao.Filter(NewUser("u1"), items, context.NewRecommendContext())
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("candidates=%d want=%d", len(got), len(want))
	}
	if calls.Load() != 1 || queried.Load() != int32(len(missIndices)) {
		t.Fatalf("calls=%d queried=%d want calls=1 queried=%d", calls.Load(), queried.Load(), len(missIndices))
	}
	// Second pass should hit cache for all candidates and issue zero RPCs.
	got = dao.Filter(NewUser("u1"), items, context.NewRecommendContext())
	if !reflect.DeepEqual(got, want) || calls.Load() != 1 {
		t.Fatalf("second pass candidates=%d calls=%d", len(got), calls.Load())
	}
}

func TestFeatureStoreSameIDDifferentGeneratedKeys(t *testing.T) {
	items, high := candidatePair("same", false)
	program, err := expr.Compile(`item.recall_name`)
	if err != nil {
		t.Fatal(err)
	}
	view := &candidateFeatureView{read: func(keys []interface{}) ([]map[string]any, error) {
		if len(keys) != 2 {
			return nil, fmt.Errorf("expected both candidate query keys: %v", keys)
		}
		return []map[string]any{{"item_id": "r1"}, {"item_id": "r2"}}, nil
	}}
	dao := &ItemStateFilterFeatureStoreDao{fsClient: candidateFSClient(view), table: "view", filterParam: candidateFilter(), generateUserProgram: program}
	if got := dao.Filter(NewUser("u1"), items, context.NewRecommendContext()); len(got) != 1 || got[0] != high {
		t.Fatalf("same-ID generated key collision: %v", got)
	}
}

type candidateHBaseService struct {
	hbase.THBaseService
	calls atomic.Int32
	onGet func([]*hbase.TGet) error
}

func (s *candidateHBaseService) GetMultiple(_ stdcontext.Context, _ []byte, gets []*hbase.TGet) ([]*hbase.TResult_, error) {
	s.calls.Add(1)
	if s.onGet != nil {
		if err := s.onGet(gets); err != nil {
			return nil, err
		}
	}
	rows := make([]*hbase.TResult_, 0, len(gets))
	for _, get := range gets {
		row := &hbase.TResult_{Row: get.Row}
		if string(get.Row) == "with_columns" {
			row.ColumnValues = []*hbase.TColumnValue{{Qualifier: []byte("state"), Value: []byte("1")}}
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func TestHBaseReadThroughDoesNotWriteBuiltins(t *testing.T) {
	factory := thrift.NewTBinaryProtocolFactoryDefault()
	server := httptest.NewServer(http.HandlerFunc(thrift.NewThriftHandlerFunc(hbase.NewTHBaseServiceProcessor(&candidateHBaseService{}), factory, factory)))
	defer server.Close()
	name := "readthrough_" + server.URL
	hbase_thrift.Load(&recconf.RecommendConfig{HBaseThriftConfs: map[string]recconf.HBaseThriftConfig{name: {Host: server.URL}}})
	dao := &ItemStateFilterHBaseThriftDao{hBaseName: name, table: "state", filterParam: candidateFilter()}
	for _, id := range []string{"empty_columns", "with_columns"} {
		item := NewItem(id)
		item.Score, item.RetrieveId = 0.8, "r1"
		item.AddProperties(map[string]any{"score": 0.1, "item_id": "original", "recall_name": "original"})
		before := item.GetProperties()
		if got := dao.Filter(NewUser("u1"), []*Item{item}, context.NewRecommendContext()); len(got) != 1 {
			t.Fatalf("HBase filter returned %v", got)
		}
		props := item.GetProperties()
		for key, value := range before {
			if props[key] != value {
				t.Fatalf("builtin overwrote existing property %s", key)
			}
		}
		if id == "with_columns" && props["state"] != "1" {
			t.Fatal("HBase columns not written back")
		}
		item.Score = 0.2
		if got := dao.Filter(NewUser("u1"), []*Item{item}, context.NewRecommendContext()); len(got) != 0 {
			t.Fatal("HBase filter read stale score")
		}
	}
}

func TestHBaseCandidateIsolation(t *testing.T) {
	for _, reverse := range []bool{false, true} {
		t.Run(fmt.Sprintf("reverse=%v", reverse), func(t *testing.T) {
			svc := &candidateHBaseService{
				onGet: func(gets []*hbase.TGet) error {
					if len(gets) != 1 || string(gets[0].Row) != "with_columns" {
						return fmt.Errorf("expected single deduplicated row key, got %d", len(gets))
					}
					return nil
				},
			}
			factory := thrift.NewTBinaryProtocolFactoryDefault()
			server := httptest.NewServer(http.HandlerFunc(thrift.NewThriftHandlerFunc(hbase.NewTHBaseServiceProcessor(svc), factory, factory)))
			defer server.Close()
			name := fmt.Sprintf("isolation_%v_%s", reverse, server.URL)
			hbase_thrift.Load(&recconf.RecommendConfig{HBaseThriftConfs: map[string]recconf.HBaseThriftConfig{name: {Host: server.URL}}})
			dao := &ItemStateFilterHBaseThriftDao{hBaseName: name, table: "state", filterParam: candidateFilter()}

			items, high := candidatePair("with_columns", reverse)
			low := items[1]
			if reverse {
				low = items[0]
			}
			got := dao.Filter(NewUser("u1"), items, context.NewRecommendContext())
			if len(got) != 1 || got[0] != high || svc.calls.Load() != 1 {
				t.Fatalf("HBase mixed candidates: got=%v calls=%d", got, svc.calls.Load())
			}
			if high.StringProperty("state") != "1" {
				t.Fatalf("high candidate missing HBase property: %v", high.GetProperties())
			}
			if _, exists := low.GetProperties()["state"]; exists {
				t.Fatalf("filtered candidate should not receive HBase properties: %v", low.GetProperties())
			}
		})
	}
}

func TestHBaseCandidateFailOpen(t *testing.T) {
	svc := &candidateHBaseService{
		onGet: func([]*hbase.TGet) error {
			return fmt.Errorf("hbase backend error")
		},
	}
	factory := thrift.NewTBinaryProtocolFactoryDefault()
	server := httptest.NewServer(http.HandlerFunc(thrift.NewThriftHandlerFunc(hbase.NewTHBaseServiceProcessor(svc), factory, factory)))
	defer server.Close()
	name := "failopen_" + server.URL
	hbase_thrift.Load(&recconf.RecommendConfig{HBaseThriftConfs: map[string]recconf.HBaseThriftConfig{name: {Host: server.URL}}})
	dao := &ItemStateFilterHBaseThriftDao{hBaseName: name, table: "state", filterParam: candidateFilter()}

	items, _ := candidatePair("with_columns", false)
	got := dao.Filter(NewUser("u1"), items, context.NewRecommendContext())
	if len(got) != 2 {
		t.Fatalf("expected fail-open to keep all candidates, got %d", len(got))
	}
}

func TestTablestoreCandidateIsolation(t *testing.T) {
	for _, reverse := range []bool{false, true} {
		var calls atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			body, _ := io.ReadAll(r.Body)
			req := &otsprotocol.BatchGetRowRequest{}
			if err := proto.Unmarshal(body, req); err != nil || len(req.Tables) != 1 || len(req.Tables[0].PrimaryKey) != 1 {
				http.Error(w, "invalid or duplicate query", 400)
				return
			}
			pk := &tablestore.PrimaryKey{}
			pk.AddPrimaryKeyColumn("item_id", "same")
			resp := &otsprotocol.BatchGetRowResponse{Tables: []*otsprotocol.TableInBatchGetRowResponse{{TableName: proto.String("state"), Rows: []*otsprotocol.RowInBatchGetRowResponse{{IsOk: proto.Bool(true), Row: pk.Build(false), Consumed: &otsprotocol.ConsumedCapacity{CapacityUnit: &otsprotocol.CapacityUnit{Read: proto.Int32(1), Write: proto.Int32(0)}}}}}}}
			data, err := proto.Marshal(resp)
			if err != nil {
				http.Error(w, err.Error(), 500)
				return
			}
			w.Write(data)
		}))
		client := tablestore.NewClient(server.URL, "test", "test", "test")
		dao := &ItemStateFilterTablestoreDao{tablestore: &tablestoredb.TableStore{Client: client}, table: "state", itemFieldName: "item_id", filterParam: candidateFilter()}
		items, high := candidatePair("same", reverse)
		got := dao.Filter(NewUser("u1"), items, context.NewRecommendContext())
		server.Close()
		if len(got) != 1 || got[0] != high || calls.Load() != 1 {
			t.Fatalf("Tablestore mixed candidates: got=%v calls=%d", got, calls.Load())
		}
	}
}

func TestCandidateDefaultPropertiesStayReadOnly(t *testing.T) {
	props := map[string]any{"state": 1}
	before := maps.Clone(props)
	dao := &ItemStateFilterFeatureStoreDao{filterParam: candidateFilter()}
	for _, reverse := range []bool{false, true} {
		items, high := candidatePair("same", reverse)
		for _, item := range items {
			if got := dao.evaluateCandidate(NewUser("u1"), item, props, nil, context.NewRecommendContext(), false); got != (item == high) {
				t.Fatal("candidate default evaluation mixed")
			}
		}
	}
	if !reflect.DeepEqual(props, before) {
		t.Fatal("default properties polluted")
	}
}

type hologresFakeConnector struct {
	query func(args []driver.Value) ([][]driver.Value, error)
}

func (c *hologresFakeConnector) Connect(stdcontext.Context) (driver.Conn, error) {
	return &hologresFakeConn{query: c.query}, nil
}
func (*hologresFakeConnector) Driver() driver.Driver { return nil }

type hologresFakeConn struct {
	query func(args []driver.Value) ([][]driver.Value, error)
}

func (c *hologresFakeConn) Prepare(string) (driver.Stmt, error) {
	return &hologresFakeStmt{query: c.query}, nil
}
func (*hologresFakeConn) Close() error              { return nil }
func (*hologresFakeConn) Begin() (driver.Tx, error) { return nil, nil }

type hologresFakeStmt struct {
	query func(args []driver.Value) ([][]driver.Value, error)
}

func (*hologresFakeStmt) Close() error                               { return nil }
func (*hologresFakeStmt) NumInput() int                              { return -1 }
func (*hologresFakeStmt) Exec([]driver.Value) (driver.Result, error) { return nil, nil }
func (s *hologresFakeStmt) Query(args []driver.Value) (driver.Rows, error) {
	rows, err := s.query(args)
	if err != nil {
		return nil, err
	}
	return &hologresFakeRows{rows: rows}, nil
}

type hologresFakeRows struct {
	rows [][]driver.Value
	idx  int
}

func (*hologresFakeRows) Columns() []string { return []string{"item_id", "state"} }
func (*hologresFakeRows) Close() error      { return nil }
func (r *hologresFakeRows) ColumnTypeScanType(index int) reflect.Type {
	if index == 0 {
		return reflect.TypeOf("")
	}
	return reflect.TypeOf(int64(0))
}
func (r *hologresFakeRows) Next(dest []driver.Value) error {
	if r.idx >= len(r.rows) {
		return io.EOF
	}
	copy(dest, r.rows[r.idx])
	r.idx++
	return nil
}

func TestHologresCandidateIsolation(t *testing.T) {
	for _, mode := range []string{"query", "cache", "negative", "error", "transform"} {
		for _, reverse := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/reverse=%v", mode, reverse), func(t *testing.T) {
				var calls atomic.Int32
				db := sql.OpenDB(&hologresFakeConnector{
					query: func(args []driver.Value) ([][]driver.Value, error) {
						calls.Add(1)
						// Only one non-padding query key should be sent for shared candidates.
						sharedCount := 0
						for _, arg := range args {
							if arg == "shared" {
								sharedCount++
							}
						}
						if sharedCount != 1 {
							return nil, fmt.Errorf("expected single deduplicated query key, got %d", sharedCount)
						}
						if mode == "error" {
							return nil, fmt.Errorf("hologres query error")
						}
						if mode == "negative" {
							return nil, nil
						}
						return [][]driver.Value{{"shared", int64(1)}}, nil
					},
				})
				defer db.Close()

				program, err := expr.Compile(`"shared"`)
				if err != nil {
					t.Fatal(err)
				}
				dao := &ItemStateFilterHologresDao{
					db:                  db,
					table:               "state",
					itemFieldName:       "item_id",
					selectFields:        "state",
					filterParam:         candidateFilter(),
					stmtMap:             make(map[int]*sql.Stmt),
					itmCache:            cache.New(cache.WithMaximumSize(20)),
					generateUserProgram: program,
					defaultFieldValues:  map[string]any{"state": int64(2)},
				}
				if mode == "cache" {
					dao.itmCache.Put("shared", map[string]any{"state": int64(1)})
				}
				var transformed atomic.Int32
				if mode == "transform" {
					dao.transFunc = func(_ *User, item *Item, _ *context.RecommendContext) {
						transformed.Add(1)
						item.AddProperty("transformed", 1)
					}
				}

				for attempt := 0; attempt < 2; attempt++ {
					items, high := candidatePair("same", reverse)
					if !reverse {
						items[1].Id = "other"
					} else {
						items[0].Id = "other"
					}
					got := dao.Filter(NewUser("u1"), items, context.NewRecommendContext())
					if mode == "error" {
						if len(got) != 2 {
							t.Fatalf("attempt=%d fail-open changed: %v", attempt, got)
						}
					} else if len(got) != 1 || got[0] != high {
						t.Fatalf("attempt=%d Hologres mixed candidates: got=%v want=%v", attempt, got, high)
					}
					for _, item := range items {
						if _, exists := item.GetProperties()["score"]; exists {
							t.Fatal("score leaked into item properties")
						}
						if mode == "negative" && item.GetProperties()["state"] != int64(2) {
							t.Fatalf("attempt=%d missing default property: %v", attempt, item.GetProperties())
						}
						if (mode == "query" || mode == "cache" || mode == "transform") && item.GetProperties()["state"] != int64(1) {
							t.Fatalf("attempt=%d missing row property: %v", attempt, item.GetProperties())
						}
					}
				}

				wantCalls := int32(1)
				if mode == "cache" {
					wantCalls = 0
				} else if mode == "error" {
					wantCalls = 2
				}
				if calls.Load() != wantCalls || (mode == "transform" && transformed.Load() != 4) {
					t.Fatalf("calls=%d want=%d transforms=%d", calls.Load(), wantCalls, transformed.Load())
				}
			})
		}
	}
}
