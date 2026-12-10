package module

import (
	"testing"

	recommendcontext "github.com/alibaba/pairec/v2/context"
	"github.com/alibaba/pairec/v2/recconf"
)

func TestItemStateFilterDaoEmptyAdapterSelectsLocalDao(t *testing.T) {
	dao := NewItemStateFilterDao(recconf.FilterConfig{Name: "local"}, nil)
	if _, ok := dao.(*ItemStateFilterLocalDao); !ok {
		t.Fatalf("expected ItemStateFilterLocalDao for empty adapter, got %T", dao)
	}
}

func TestItemStateFilterLocalDaoNoFilterParamsKeepsAll(t *testing.T) {
	dao := NewItemStateFilterLocalDao(recconf.FilterConfig{Name: "local"}, nil)
	items := []*Item{NewItem("a"), NewItem("b")}
	result := dao.Filter(NewUser("u"), items, recommendcontext.NewRecommendContext())
	if len(result) != 2 {
		t.Fatalf("expected all items kept without FilterParams, got %d", len(result))
	}
}

func TestItemStateFilterLocalDaoBuiltins(t *testing.T) {
	dao := NewItemStateFilterLocalDao(recconf.FilterConfig{
		Name: "local",
		FilterParams: []recconf.FilterParamConfig{
			{Operator: "expression", Value: "item.score >= 0.5"},
			{Operator: "expression", Value: `item.item_id != "bad"`},
			{Operator: "expression", Value: `item.recall_name == "r1"`},
		},
	}, nil)

	keep := NewItem("keep")
	keep.Score = 0.8
	keep.RetrieveId = "r1"
	lowScore := NewItem("low")
	lowScore.Score = 0.2
	lowScore.RetrieveId = "r1"
	badId := NewItem("bad")
	badId.Score = 0.9
	badId.RetrieveId = "r1"
	otherRecall := NewItem("other")
	otherRecall.Score = 0.9
	otherRecall.RetrieveId = "r2"

	items := []*Item{keep, lowScore, badId, otherRecall}
	result := dao.Filter(NewUser("u"), items, recommendcontext.NewRecommendContext())
	if len(result) != 1 || result[0].Id != keep.Id {
		t.Fatalf("expected only the keep item to survive, got %v", result)
	}
}

func TestItemStateFilterLocalDaoExistingColumnPrecedence(t *testing.T) {
	dao := NewItemStateFilterLocalDao(recconf.FilterConfig{
		Name: "local",
		FilterParams: []recconf.FilterParamConfig{
			{Operator: "expression", Value: "item.score < 0.5"},
		},
	}, nil)

	item := NewItem("a")
	item.Score = 0.9
	item.AddProperty("score", 0.1)
	result := dao.Filter(NewUser("u"), []*Item{item}, recommendcontext.NewRecommendContext())
	if len(result) != 1 {
		t.Fatal("existing score column should take precedence over the builtin")
	}
	if got := item.GetProperty("score"); got != 0.1 {
		t.Fatalf("item properties must stay untouched, score=%v", got)
	}
}

func TestItemStateFilterLocalDaoTransFuncRuns(t *testing.T) {
	dao := NewItemStateFilterLocalDao(recconf.FilterConfig{
		Name: "local",
		FilterParams: []recconf.FilterParamConfig{
			{
				Name:     "status",
				Domain:   "item",
				Operator: "equal",
				Type:     "int",
				Value:    1,
			},
		},
	}, func(_ *User, item *Item, _ *recommendcontext.RecommendContext) {
		item.AddProperty("status", 1)
	})

	result := dao.Filter(NewUser("u"), []*Item{NewItem("a")}, recommendcontext.NewRecommendContext())
	if len(result) != 1 {
		t.Fatal("transFunc should add the status property before evaluation")
	}
}
