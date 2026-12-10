package module

import (
	"maps"
	"math"
	"math/rand"
	"reflect"
	"sync"
	"testing"

	"github.com/alibaba/pairec/v2/recconf"
)

func materializedFilterReference(p *FilterParam, user, props map[string]any, item *Item) (bool, error) {
	if item != nil {
		props = maps.Clone(props)
		if props == nil {
			props = map[string]any{}
		}
		if _, ok := props["score"]; !ok {
			props["score"] = item.Score
		}
		if _, ok := props["item_id"]; !ok {
			props["item_id"] = string(item.Id)
		}
		if _, ok := props["recall_name"]; !ok && item.RetrieveId != "" {
			props["recall_name"] = item.RetrieveId
		}
	}
	return p.EvaluateByDomain(user, props)
}

func TestItemPropertyReadThroughEquivalence(t *testing.T) {
	configs := []recconf.FilterParamConfig{}
	for _, operator := range []string{"equal", "not_equal", "in", "not_in", "greater", "greaterThan", "less", "lessThan", "contains", "not_contains", "is_null", "is_not_null"} {
		for _, key := range []string{"score", "item_id", "recall_name", "state"} {
			for _, typ := range []string{"float", "int", "int64", "string", "[]int", "[]string", "time"} {
				for _, domain := range []string{ITEM, USER} {
					for _, value := range []any{0.5, "r1", []string{"i1", "r1"}, "item.score", "item.recall_name", "user.state", "item.missing"} {
						configs = append(configs, recconf.FilterParamConfig{Operator: operator, Name: key, Type: typ, Domain: domain, Value: value})
					}
				}
			}
		}
	}
	rng := rand.New(rand.NewSource(284))
	values := []any{nil, 0, int64(1), 0.8, "i1", "r1", []string{"r1"}, []int{1}, "bad", math.NaN()}
	for i, config := range configs {
		p := NewFilterParamWithConfig([]recconf.FilterParamConfig{config})
		for trial := 0; trial < 3; trial++ {
			props, user := map[string]any{}, map[string]any{}
			for _, key := range []string{"score", "item_id", "recall_name", "state"} {
				if rng.Intn(2) == 0 {
					props[key] = values[rng.Intn(len(values))]
				}
				user[key] = values[rng.Intn(len(values))]
			}
			item := NewItem("i1")
			item.Score, item.RetrieveId = 0.8, "r1"
			if trial == 1 {
				item.RetrieveId = ""
			} else if trial == 2 {
				item = nil
			}
			got, err := p.EvaluateByDomainWithItem(user, props, item)
			want, wantErr := materializedFilterReference(p, user, props, item)
			if got != want || (err == nil) != (wantErr == nil) {
				t.Fatalf("case=%d trial=%d config=%+v got=%v/%v want=%v/%v props=%v", i, trial, config, got, err, want, wantErr, props)
			}
		}
	}
	t.Logf("compared %d ordinary-operator cases", len(configs)*3)
}

func TestItemExpressionCompatibility(t *testing.T) {
	for _, domain := range []string{ITEM, USER} {
		for _, expression := range []string{
			`item.score > 0.5 && user.score == 0.2`,
			`item["score"] > 0.5 && item.item_id == "i1"`,
			`item["sco" + "re"] == 0.8`,
			`("sco" + "re") in item`,
			`properties["sco" + "re"] > 0.5`,
			`"score" in item && "missing" not in item`,
			`properties.score > 0.5`,
			`let k = user.key; item[k] > 0.5`,
			`let row = item; row.score > 0.5`,
			`let item = {"score": 0.1}; item.score == 0.1`,
			`let properties = {"score": 0.1}; properties.score == 0.1`,
			`len(item) > 2 && "score" in keys(item)`,
			`get(item, user.key) > 0.5`,
			`$env.item.score > 0.5`,
			`item?.score > 0.5`,
			`item?.missing.value == nil`,
			`properties?.missing.value == nil`,
			`item?.score > 0.5 || item?.missing.value == nil`,
			`item.score == nil`,
			`item.score + 1 > 0`,
			`item.ctr_score > 0.5`,
			`false && item.score > 0.5`,
			`true || item.score > 0.5`,
			`item.score >`,
		} {
			for _, props := range []map[string]any{nil, {}, {"state": 1}, {"score": nil}, {"score": 0.1}, {"score": "bad"}, {"score": 0.8, "item_id": "other", "recall_name": ""}} {
				p := NewFilterParamWithConfig([]recconf.FilterParamConfig{{Operator: "expression", Domain: domain, Value: expression}})
				user := map[string]any{"score": 0.2, "key": "score"}
				item := NewItem("i1")
				item.Score, item.RetrieveId = 0.8, "r1"
				for _, current := range []*Item{item, nil} {
					before := maps.Clone(props)
					got, err := p.EvaluateByDomainWithItem(user, props, current)
					want, wantErr := materializedFilterReference(p, user, props, current)
					if got != want || (err == nil) != (wantErr == nil) || !reflect.DeepEqual(before, props) {
						t.Fatalf("domain=%s expression=%s props=%v item=%v: got=%v/%v want=%v/%v", domain, expression, props, current, got, err, want, wantErr)
					}
				}
			}
		}
	}
}

func TestItemReadThroughNestedBoolAndCurrentScore(t *testing.T) {
	p := NewFilterParamWithConfig([]recconf.FilterParamConfig{{Operator: "bool", Type: "and", Configs: []recconf.FilterParamConfig{
		{Operator: "greater", Name: "score", Type: "float", Value: 0.5},
		{Operator: "bool", Type: "or", Configs: []recconf.FilterParamConfig{
			{Operator: "equal", Name: "recall_name", Type: "string", Value: "r1"},
			{Operator: "expression", Value: `item.item_id == "other"`},
		}},
	}}})
	item := NewItem("i1")
	item.RetrieveId = "r1"
	props := map[string]any{"state": 1}
	for _, score := range []float64{0.8, 0.2, 0.9} {
		item.Score = score
		got, err := p.EvaluateByDomainWithItem(nil, props, item)
		if err != nil || got != (score > 0.5) || len(props) != 1 {
			t.Fatalf("score=%v got=%v error=%v properties=%v", score, got, err, props)
		}
	}
}

func TestItemReadThroughSharedProperties(t *testing.T) {
	props := map[string]any{"state": 1}
	p := NewFilterParamWithConfig([]recconf.FilterParamConfig{{Operator: "expression", Value: `item.score > 0.5 && item.recall_name == "r1"`}})
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			item := NewItem("i1")
			item.Score, item.RetrieveId = 0.8, "r1"
			if i%2 == 0 {
				item.Score = 0.2
			}
			for j := 0; j < 100; j++ {
				got, err := p.EvaluateByDomainWithItem(nil, props, item)
				if err != nil || got != (i%2 != 0) {
					t.Errorf("candidate=%d result=%v error=%v", i, got, err)
					return
				}
			}
		}(i)
	}
	wg.Wait()
	if len(props) != 1 {
		t.Fatalf("shared properties changed: %v", props)
	}
}

func TestItemExpressionMissingRecall(t *testing.T) {
	item := NewItem("i1")
	for _, expression := range []string{`item.recall_name == nil`, `"recall_name" not in item`, `item.item_id == "i1"`, `item.score == 0`} {
		for _, props := range []map[string]any{nil, {}, {"recall_name": nil}, {"recall_name": ""}, {"recall_name": "r1"}} {
			p := NewFilterParamWithConfig([]recconf.FilterParamConfig{{Operator: "expression", Value: expression}})
			got, err := p.EvaluateByDomainWithItem(nil, props, item)
			want, wantErr := materializedFilterReference(p, nil, props, item)
			if got != want || (err == nil) != (wantErr == nil) {
				t.Fatalf("expression=%s properties=%v got=%v/%v want=%v/%v", expression, props, got, err, want, wantErr)
			}
		}
	}
}

func TestItemExpressionPlanSelection(t *testing.T) {
	for _, tc := range []struct {
		value              string
		patch, materialize bool
	}{
		{`item.score > 0.5`, true, false},
		{`"score" in item`, true, false},
		{`item.item_id == "i1"`, true, false},
		{`"item_id" in item`, true, false},
		{`item.recall_name == "r1"`, true, false},
		{`"recall_name" in item`, true, false},
		{`item.ctr_score > 0.5`, false, false},
		{`item?.missing.value == nil`, false, false},
		{`user.credit_score > 0.5`, false, false},
		{`item[user.key] > 0.5`, false, true},
		{`item["sco" + "re"] == 0.8`, false, true},
		{`("sco" + "re") in item`, false, true},
		{`len(item) > 0`, false, true},
		{`let row = item; row.score > 0.5`, false, true},
	} {
		op := NewExpressionFilterOp(recconf.FilterParamConfig{Value: tc.value})
		if (op.itemProg != nil) != tc.patch || op.needsMaterialize != tc.materialize {
			t.Fatalf("expression=%s patch=%v materialize=%v", tc.value, op.itemProg != nil, op.needsMaterialize)
		}
	}
}
