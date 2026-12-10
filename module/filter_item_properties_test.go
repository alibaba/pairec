package module

import (
	"maps"
	"reflect"
	"testing"

	"github.com/alibaba/pairec/v2/recconf"
)

func TestItemPropertyReadThrough(t *testing.T) {
	item := NewItem("i1")
	item.Score, item.RetrieveId = 0.8, "r1"
	for _, value := range []string{
		`item.score == 0.8 && item.item_id == "i1" && item.recall_name == "r1"`,
		`item["score"] == 0.8 && properties.score == item.score`,
		`"score" in item && "recall_name" in properties`,
		`let k = user.key; item[k] == 0.8`,
		`let row = item; row[user.key] == 0.8`,
		`len(item) == 4 && "score" in keys(item)`,
		`get(item, user.key) == 0.8`,
	} {
		t.Run(value, func(t *testing.T) {
			props := map[string]any{"state": 1}
			before := maps.Clone(props)
			p := NewFilterParamWithConfig([]recconf.FilterParamConfig{{Operator: "expression", Value: value}})
			got, err := p.EvaluateByDomainWithItem(map[string]any{"key": "score"}, props, item)
			if err != nil || !got {
				t.Fatalf("read-through failed: result=%v error=%v", got, err)
			}
			if !reflect.DeepEqual(props, before) || len(item.GetProperties()) != 0 {
				t.Fatalf("evaluation changed properties: %v / %v", props, item.GetProperties())
			}
		})
	}
}
