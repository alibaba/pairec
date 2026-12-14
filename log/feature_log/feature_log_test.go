package feature_log

import (
	stdjson "encoding/json"
	"fmt"
	"strings"
	"testing"

	"fortio.org/assert"
	"github.com/alibaba/pairec/v2/context"
	"github.com/alibaba/pairec/v2/module"
)

type featureLogTestParams struct{}

func (featureLogTestParams) GetParameter(name string) interface{} {
	if name == "scene" {
		return "home_feed"
	}
	return nil
}

func TestFeatureStoreItemFeatures(t *testing.T) {
	item := module.NewItem("item1")
	item.RetrieveId = "recall1"
	item.Score = 0.9
	item.AddAlgoScore("rank1", 0.7)
	item.AddProperties(map[string]interface{}{"category": "book", "big_id": int64(1234567890123456789)})
	before := item.GetCloneFeatures()

	assert.Equal(t, getFeatureStoreItemFeatures(item, ""), map[string]interface{}{})
	assert.Equal(t, getFeatureStoreItemFeatures(item, "category,missing"), map[string]interface{}{
		"category": "book", "missing": nil,
	})
	all := getFeatureStoreItemFeatures(item, "*")
	assert.Equal(t, all, before)
	all["category"] = "changed"
	assert.Equal(t, item.GetCloneFeatures(), before)

	// Preserve explicit business properties without injecting item metadata.
	item.AddProperty("score", "business_score")
	assert.Equal(t, getFeatureStoreItemFeatures(item, "*")["score"], "business_score")
}

func TestFeatureStoreNilItemProperties(t *testing.T) {
	for _, fromJSON := range []bool{false, true} {
		t.Run(fmt.Sprintf("fromJSON=%t", fromJSON), func(t *testing.T) {
			item := &module.Item{Id: "item1"}
			if fromJSON {
				if err := stdjson.Unmarshal([]byte(`{"id":"item1"}`), item); err != nil {
					t.Fatal(err)
				}
			}
			features := getFeatureStoreItemFeatures(item, "*")
			if features == nil {
				t.Fatal("FeatureStore item features must return a writable map")
			}
			assert.Equal(t, len(features), 0)
			features["item_id"] = "item1"
			assert.Equal(t, item.Properties == nil, true)

			ctx := context.NewRecommendContext()
			ctx.Param = featureLogTestParams{}
			messages := getFeatureStoreLogData(module.NewUser("user1"), "", []*module.Item{item}, "*", true, ctx)
			assert.Equal(t, len(messages), 1)
			var records []map[string]interface{}
			if err := stdjson.Unmarshal([]byte(messages[0]["items"].(string)), &records); err != nil {
				t.Fatal(err)
			}
			assert.Equal(t, records, []map[string]interface{}{{"item_id": "item1", "position": "1"}})
			assert.Equal(t, item.Properties == nil, true)
		})
	}
}

func TestFeatureStoreLogData(t *testing.T) {
	ctx := context.NewRecommendContext()
	ctx.Param = featureLogTestParams{}
	ctx.RecommendId = "request1"
	user := module.NewUser("user1")
	user.AddProperty("age", 30)
	items := []*module.Item{module.NewItem("item1"), module.NewItem("item2")}
	items[0].RetrieveId = "recall1"
	items[0].Score = 0.9
	items[0].AddAlgoScore("rank1", 0.7)
	items[0].AddProperties(map[string]interface{}{
		"category": "book", "big_id": int64(1234567890123456789), "item_id": "wrong", "position": "wrong",
	})

	t.Run("single record with exact item snapshot", func(t *testing.T) {
		before := items[0].GetCloneFeatures()
		messages := getFeatureStoreLogData(user, "*", items, "*", true, ctx)
		assert.Equal(t, len(messages), 1)
		assert.Equal(t, messages[0]["request_id"], "request1")
		assert.Equal(t, messages[0]["user_features"], `{"age":30}`)
		var records []map[string]interface{}
		decoder := stdjson.NewDecoder(strings.NewReader(messages[0]["items"].(string)))
		decoder.UseNumber()
		if err := decoder.Decode(&records); err != nil {
			t.Fatal(err)
		}
		assert.Equal(t, len(records), 2)
		assert.Equal(t, records[0]["item_id"], "item1")
		assert.Equal(t, records[0]["position"], "1")
		assert.Equal(t, records[0]["big_id"], stdjson.Number("1234567890123456789"))
		assert.Equal(t, records[1]["item_id"], "item2")
		assert.Equal(t, records[1]["position"], "2")
		for _, field := range []string{"retrieve_id", "score", "algo_score"} {
			if _, ok := records[0][field]; ok {
				t.Errorf("unexpected metadata field %s", field)
			}
		}
		assert.Equal(t, items[0].GetCloneFeatures(), before)
	})

	t.Run("log items disabled", func(t *testing.T) {
		messages := getFeatureStoreLogData(user, "", items, "*", false, ctx)
		assert.Equal(t, len(messages), 1)
		assert.Equal(t, messages[0]["items"], nil)
	})
	t.Run("empty items", func(t *testing.T) {
		messages := getFeatureStoreLogData(user, "", nil, "*", true, ctx)
		assert.Equal(t, len(messages), 1)
		assert.Equal(t, messages[0]["items"], "[]")
	})
	t.Run("empty field selection only logs identity", func(t *testing.T) {
		messages := getFeatureStoreLogData(user, "", items[:1], "", true, ctx)
		var records []map[string]interface{}
		if err := stdjson.Unmarshal([]byte(messages[0]["items"].(string)), &records); err != nil {
			t.Fatal(err)
		}
		assert.Equal(t, records, []map[string]interface{}{{"item_id": "item1", "position": "1"}})
	})
}

func TestLegacyFeatureData(t *testing.T) {
	ctx := context.NewRecommendContext()
	ctx.Param = featureLogTestParams{}
	user := module.NewUser("user1")
	user.AddProperty("age", 30)
	item := module.NewItem("item1")
	item.RetrieveId = "recall1"
	item.Score = 0.9
	item.AddAlgoScore("rank1", 0.7)
	item.AddProperty("category", "book")
	features := getItemFeatures(item, "category")
	assert.Equal(t, features, map[string]interface{}{
		"retrieve_id": "recall1", "score": 0.9,
		"algo_score": map[string]float64{"rank1": 0.7}, "category": "book",
	})
	for _, split := range []bool{false, true} {
		messages := getFeatureData(user, "age", []*module.Item{item}, "category", split, ctx)
		if split {
			assert.Equal(t, len(messages), 2)
			assert.Equal(t, messages[0]["user_features"], `{"age":30}`)
		} else {
			assert.Equal(t, len(messages), 1)
		}
		log := messages[len(messages)-1]
		assert.Equal(t, log["item_id"], "item1")
		assert.Equal(t, log["position"], "1")
		var logged map[string]interface{}
		if err := stdjson.Unmarshal([]byte(log["item_features"].(string)), &logged); err != nil {
			t.Fatal(err)
		}
		assert.Equal(t, logged["retrieve_id"], "recall1")
		assert.Equal(t, logged["score"], 0.9)
		assert.Equal(t, logged["algo_score"], map[string]interface{}{"rank1": 0.7})
	}
}
