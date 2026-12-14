package feature

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"sync"
	"testing"

	"fortio.org/assert"
	"github.com/alibaba/pairec/v2/algorithm/eas/easyrec"
	"github.com/alibaba/pairec/v2/context"
	"github.com/alibaba/pairec/v2/module"
	"github.com/alibaba/pairec/v2/recconf"
)

func itemSnapshotFeatureConfig(remove bool) recconf.FeatureConfig {
	return recconf.FeatureConfig{
		FeatureType: "restore_item_features", FeatureStore: "item",
		FeatureSource: "user:items", RemoveFeatureSource: remove,
	}
}

func restoreItemSnapshotTrans(remove bool) FeatureTrans {
	return NewFeatureTrans("restore_item_features", "", "item", "user:items", remove, "", "")
}

func makeItemSnapshotFixture(tb testing.TB) (string, []*module.Item) {
	tb.Helper()
	records := make([]map[string]interface{}, 1000)
	for i := range records {
		records[i] = map[string]interface{}{
			"item_id": fmt.Sprintf("item_%04d", i), "position": strconv.Itoa(i + 1),
			"snapshot_index": i, "big_id": int64(1234567890123456789) + int64(i),
			"tags": []string{"book", "new"}, "sequence": []int64{9007199254740993, int64(i)},
		}
	}
	data, err := json.Marshal(records)
	if err != nil {
		tb.Fatal(err)
	}
	items := make([]*module.Item, 200)
	for i := range items {
		index := (199 - i) * 5
		items[i] = module.NewItem(fmt.Sprintf("item_%04d", index))
		items[i].AddProperty("snapshot_index", -1)
		items[i].AddProperty("callback_only", "kept")
	}
	return string(data), items
}

func TestRestoreItemFeaturesSubset(t *testing.T) {
	snapshot, items := makeItemSnapshotFixture(t)
	original := append([]*module.Item(nil), items...)
	user := module.NewUser("user1")
	user.AddProperty("items", snapshot)
	feature := LoadWithConfig(recconf.FeatureLoadConfig{Features: []recconf.FeatureConfig{itemSnapshotFeatureConfig(true)}})
	feature.LoadFeatures(user, items, context.NewRecommendContext())
	assert.Equal(t, len(items), 200)
	for i, item := range items {
		index := (199 - i) * 5
		if item != original[i] {
			t.Fatalf("item pointer changed at %d", i)
		}
		assert.Equal(t, string(item.Id), fmt.Sprintf("item_%04d", index))
		assert.Equal(t, item.GetProperty("snapshot_index"), index)
		assert.Equal(t, item.GetProperty("big_id"), int(1234567890123456789)+index)
		assert.Equal(t, item.GetProperty("sequence"), []int{9007199254740993, index})
		assert.Equal(t, item.GetProperty("tags"), []string{"book", "new"})
		assert.Equal(t, item.StringProperty("callback_only"), "kept")
		assert.Equal(t, item.GetProperty("item_id"), nil)
		assert.Equal(t, item.GetProperty("position"), nil)
	}
	assert.Equal(t, user.GetProperty("items"), nil)
}

func TestRestoreItemFeaturesMatching(t *testing.T) {
	user := module.NewUser("user1")
	snapshot := `[{"item_id":"other","value":10},{"item_id":"a","value":1,"position":"99"},{"item_id":"a","value":2},{"value":3},{"item_id":123,"value":4},{"item_id":"","value":5}]`
	user.AddProperty("items", snapshot)
	a1, a2, missing := module.NewItem("a"), module.NewItem("a"), module.NewItem("missing")
	for _, item := range []*module.Item{a1, a2, missing} {
		item.AddProperty("value", -1)
	}
	a1.Score = 0.8
	a1.RetrieveId = "callback_recall"
	a1.AddAlgoScore("rank", 0.6)
	restoreItemSnapshotTrans(false).FeatureTran(user, []*module.Item{missing, a1, nil, a2}, nil)
	assert.Equal(t, a1.GetProperty("value"), 1)
	assert.Equal(t, a2.GetProperty("value"), 1)
	assert.Equal(t, missing.GetProperty("value"), -1)
	assert.Equal(t, a1.Score, 0.8)
	assert.Equal(t, a1.RetrieveId, "callback_recall")
	assert.Equal(t, a1.CloneAlgoScores(), map[string]float64{"rank": 0.6})
	assert.Equal(t, user.StringProperty("items"), snapshot)
}

func TestRestoreItemFeaturesCleanup(t *testing.T) {
	for _, remove := range []bool{false, true} {
		for name, snapshot := range map[string]string{
			"matched": `[{"item_id":"a","value":1}]`, "unmatched": `[{"item_id":"other","value":1}]`,
			"empty": "[]", "null": "null", "empty source": "", "invalid": "invalid",
		} {
			t.Run(fmt.Sprintf("%s/remove=%t", name, remove), func(t *testing.T) {
				user := module.NewUser("user1")
				user.AddProperty("items", snapshot)
				restoreItemSnapshotTrans(remove).FeatureTran(user, []*module.Item{module.NewItem("a")}, nil)
				if remove {
					assert.Equal(t, user.GetProperty("items"), nil)
				} else {
					assert.Equal(t, user.GetProperty("items"), snapshot)
				}
			})
		}
	}
	t.Run("empty or nil item list still cleans source", func(t *testing.T) {
		for _, items := range [][]*module.Item{nil, {nil}} {
			user := module.NewUser("user1")
			user.AddProperty("items", `[{"item_id":"a","value":1}]`)
			restoreItemSnapshotTrans(true).FeatureTran(user, items, nil)
			assert.Equal(t, user.GetProperty("items"), nil)
		}
	})
	t.Run("missing source and nil user", func(t *testing.T) {
		item := module.NewItem("a")
		item.AddProperty("value", "kept")
		restoreItemSnapshotTrans(true).FeatureTran(module.NewUser("user1"), []*module.Item{item}, nil)
		restoreItemSnapshotTrans(true).FeatureTran(nil, []*module.Item{item}, nil)
		assert.Equal(t, item.GetProperty("value"), "kept")
	})
}

func TestRestoreItemFeaturesInvalidSnapshot(t *testing.T) {
	for _, snapshot := range []string{
		`not json`, `{}`, `"array"`, `123`,
		`[{"item_id":"a","value":1},`,
		`[{"item_id":"a","value":1},null]`,
		`[{"item_id":"a","value":1},5]`,
		`[{"item_id":"a","value":1},[]]`,
		`[{"item_id":"a","value":1}] []`,
		`[{"item_id":"a","value":1}] garbage`,
	} {
		t.Run(snapshot, func(t *testing.T) {
			user := module.NewUser("user1")
			user.AddProperty("items", snapshot)
			item := module.NewItem("a")
			item.AddProperty("value", "original")
			restoreItemSnapshotTrans(true).FeatureTran(user, []*module.Item{item}, nil)
			assert.Equal(t, item.GetProperty("value"), "original")
			assert.Equal(t, user.GetProperty("items"), nil)
		})
	}
}

func TestRestoreItemFeaturesInvalidConfig(t *testing.T) {
	for _, conf := range []struct{ store, source string }{
		{"user", "user:items"}, {"item", "items"}, {"item", "item:items"},
		{"item", "user:"}, {"item", "user:items:extra"},
	} {
		t.Run(conf.store+"/"+conf.source, func(t *testing.T) {
			user := module.NewUser("user1")
			snapshot := `[{"item_id":"a","value":1}]`
			user.AddProperty("items", snapshot)
			item := module.NewItem("a")
			NewFeatureTrans("restore_item_features", "", conf.store, conf.source, true, "", "").FeatureTran(user, []*module.Item{item}, nil)
			assert.Equal(t, item.GetProperty("value"), nil)
			assert.Equal(t, user.GetProperty("items"), snapshot)
		})
	}
	t.Run("custom view field name", func(t *testing.T) {
		user := module.NewUser("user1")
		user.AddProperty("snapshot_items", `[{"item_id":"a","value":1}]`)
		item := module.NewItem("a")
		NewFeatureTrans("restore_item_features", "", "item", "user:snapshot_items", true, "", "").FeatureTran(user, []*module.Item{item}, nil)
		assert.Equal(t, item.GetProperty("value"), 1)
		assert.Equal(t, user.GetProperty("snapshot_items"), nil)
	})
}

// The fake DAO exercises snapshot loading, user expansion, item restoration, and model input.
type itemSnapshotTestDao struct {
	calls int
}

func (d *itemSnapshotTestDao) FeatureFetch(user *module.User, items []*module.Item, ctx *context.RecommendContext) {
	d.calls++
	user.AddProperty("user_features", `{"big_id":1234567890123456789,"max_id":9223372036854775807,"min_id":-9223372036854775808,"tags":["u1","u2"]}`)
	user.AddProperty("items", `[{"item_id":"a","big_id":1234567890123456789,"max_id":9223372036854775807,"min_id":-9223372036854775808,"sequence":[9007199254740993,9223372036854775807],"weights":{"id":9007199254740993}}]`)
}

func TestRestoreItemFeaturesUserAndItemTypes(t *testing.T) {
	user := module.NewUser("user1")
	item := module.NewItem("a")
	feature := LoadWithConfig(recconf.FeatureLoadConfig{Features: []recconf.FeatureConfig{
		itemSnapshotFeatureConfig(true),
		{FeatureType: "expand_json_feature", FeatureStore: "user", FeatureSource: "user:user_features", RemoveFeatureSource: true},
	}})
	dao := &itemSnapshotTestDao{}
	feature.featureDao = dao
	feature.LoadFeatures(user, []*module.Item{item}, context.NewRecommendContext())
	assert.Equal(t, dao.calls, 1)
	assert.Equal(t, user.GetProperty("user_features"), nil)
	assert.Equal(t, user.GetProperty("items"), nil)
	assert.Equal(t, user.GetProperty("tags"), []string{"u1", "u2"})
	assert.Equal(t, item.GetProperty("sequence"), []int{9007199254740993, math.MaxInt64})
	assert.Equal(t, item.GetProperty("weights"), map[string]int64{"id": 9007199254740993})
	builder := easyrec.NewEasyrecRequestBuilder()
	for name, value := range user.MakeUserFeatures2() {
		builder.AddUserFeature(name, value)
	}
	for _, field := range []struct {
		name string
		want int64
	}{{"big_id", 1234567890123456789}, {"max_id", math.MaxInt64}, {"min_id", math.MinInt64}} {
		assert.Equal(t, user.GetProperty(field.name), int(field.want))
		assert.Equal(t, item.GetProperty(field.name), int(field.want))
		builder.AddItemFeature(field.name, []interface{}{item.GetProperty(field.name)})
		assert.Equal(t, builder.EasyrecRequest().UserFeatures[field.name].GetLongFeature(), field.want)
		assert.Equal(t, builder.EasyrecRequest().ItemFeatures[field.name].Features[0].GetLongFeature(), field.want)
	}
	if _, ok := builder.EasyrecRequest().UserFeatures["items"]; ok {
		t.Fatal("temporary items field reached model input")
	}
}

func TestRestoreItemFeaturesUserFieldCollision(t *testing.T) {
	user := module.NewUser("user1")
	user.AddProperty("items", `[{"item_id":"a","value":1234567890123456789}]`)
	user.AddProperty("user_features", `{"items":["business_history"],"age":30}`)
	item := module.NewItem("a")
	feature := LoadWithConfig(recconf.FeatureLoadConfig{Features: []recconf.FeatureConfig{
		itemSnapshotFeatureConfig(true),
		{FeatureType: "expand_json_feature", FeatureStore: "user", FeatureSource: "user:user_features", RemoveFeatureSource: true},
	}})
	feature.LoadFeatures(user, []*module.Item{item}, context.NewRecommendContext())
	assert.Equal(t, item.GetProperty("value"), int(1234567890123456789))
	assert.Equal(t, user.GetProperty("items"), []string{"business_history"})
	assert.Equal(t, user.GetProperty("age"), 30)
	assert.Equal(t, user.GetProperty("user_features"), nil)
}

func TestRestoreItemFeaturesRequestIsolation(t *testing.T) {
	trans := restoreItemSnapshotTrans(true)
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(value int) {
			defer wg.Done()
			user := module.NewUser("user1")
			user.AddProperty("items", fmt.Sprintf(`[{"item_id":"a","value":%d}]`, value))
			item := module.NewItem("a")
			trans.FeatureTran(user, []*module.Item{item}, context.NewRecommendContext())
			assert.Equal(t, item.GetProperty("value"), value)
			assert.Equal(t, user.GetProperty("items"), nil)
		}(i)
	}
	wg.Wait()
}

func BenchmarkRestoreItemFeatures1000To200(b *testing.B) {
	snapshot, items := makeItemSnapshotFixture(b)
	user := module.NewUser("user1")
	user.AddProperty("items", snapshot)
	trans := restoreItemSnapshotTrans(false)
	ctx := context.NewRecommendContext()
	b.ReportAllocs()
	b.SetBytes(int64(len(snapshot)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		trans.FeatureTran(user, items, ctx)
	}
}
