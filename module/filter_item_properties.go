package module

import (
	"fmt"
	"maps"

	"github.com/expr-lang/expr/ast"
)

// Read-only empty map used on expression fast paths when item is non-nil and
// itemProperties is nil, matching materialized non-nil map semantics without allocating.
var emptyItemProps = map[string]any{}

type filterByDomainWithItemOp interface {
	DomainEvaluateWithItem(map[string]any, map[string]any, map[string]any, *Item) (bool, error)
}

func lookupItemProp(properties map[string]any, item *Item, key string) (any, bool) {
	if value, ok := properties[key]; ok {
		return value, true
	}
	if item != nil {
		switch key {
		case "score":
			return item.Score, true
		case "item_id":
			return string(item.Id), true
		case "recall_name":
			if item.RetrieveId != "" {
				return item.RetrieveId, true
			}
		}
	}
	return nil, false
}

func lookupFilterProp(properties map[string]any, item *Item, domain, key string) (any, bool) {
	if domain == ITEM {
		return lookupItemProp(properties, item, key)
	}
	value, ok := properties[key]
	return value, ok
}

func evaluateFilterOp(op FilterOp, userProperties, itemProperties map[string]any, item *Item) (bool, error) {
	properties := itemProperties
	domain := op.OpDomain()
	if domain == USER {
		properties = userProperties
	} else if domain != ITEM {
		if _, ok := op.(FilterByDomainOp); ok {
			return true, nil // Preserve legacy skipping of unsupported domain-aware ops.
		}
		return false, fmt.Errorf("not support this domain:%s", domain)
	}
	if withItem, ok := op.(filterByDomainWithItemOp); ok {
		return withItem.DomainEvaluateWithItem(properties, userProperties, itemProperties, item)
	}
	if byDomain, ok := op.(FilterByDomainOp); ok {
		return byDomain.DomainEvaluate(properties, userProperties, itemProperties)
	}
	return op.Evaluate(properties)
}

// Materialize only expressions that inspect the whole map or use dynamic keys.
func materializeItemProps(properties map[string]any, item *Item) map[string]any {
	if item == nil {
		return properties
	}
	_, scoreExists := properties["score"]
	_, idExists := properties["item_id"]
	_, recallExists := properties["recall_name"]
	if scoreExists && idExists && (recallExists || item.RetrieveId == "") {
		return properties
	}
	result := maps.Clone(properties)
	if result == nil {
		result = make(map[string]any, 3)
	}
	if !scoreExists {
		result["score"] = item.Score
	}
	if !idExists {
		result["item_id"] = string(item.Id)
	}
	if !recallExists && item.RetrieveId != "" {
		result["recall_name"] = item.RetrieveId
	}
	return result
}

type itemPropVisitor struct {
	itemDomain  bool
	identifiers int
	members     int
	builtins    bool
	shadowed    bool
	patch       bool
}

func (v *itemPropVisitor) isItem(node ast.Node) bool {
	n, ok := node.(*ast.IdentifierNode)
	return ok && (n.Value == ITEM || v.itemDomain && n.Value == "properties")
}

func (v *itemPropVisitor) Visit(node *ast.Node) {
	var target, key ast.Node
	switch n := (*node).(type) {
	case *ast.IdentifierNode:
		if n.Value == "$env" || n.Value == "__pairec_item" {
			v.shadowed = true
		}
		if v.isItem(n) {
			v.identifiers++
		}
	case *ast.VariableDeclaratorNode:
		if n.Name == ITEM || n.Name == "properties" || n.Name == "__pairec_item" {
			v.shadowed = true
		}
	case *ast.MemberNode:
		if !n.Method && v.isItem(n.Node) {
			if _, ok := n.Property.(*ast.StringNode); ok {
				v.members++
				target, key = n.Node, n.Property
			}
		}
	case *ast.BinaryNode:
		if n.Operator == "in" && v.isItem(n.Right) {
			if _, ok := n.Left.(*ast.StringNode); ok {
				v.members++
				target, key = n.Right, n.Left
			}
		}
	}
	if target == nil {
		return
	}
	name := key.(*ast.StringNode).Value
	if name != "score" && name != "item_id" && name != "recall_name" {
		return
	}
	v.builtins = true
	if !v.patch {
		return
	}
	exists := &ast.BinaryNode{Operator: "in", Left: key, Right: target}
	field := map[string]string{"score": "Score", "item_id": "Id", "recall_name": "RetrieveId"}[name]
	var builtin ast.Node = &ast.MemberNode{Node: &ast.IdentifierNode{Value: "__pairec_item"}, Property: &ast.StringNode{Value: field}}
	available := ast.Node(&ast.BoolNode{Value: true})
	if name == "item_id" {
		builtin = &ast.BuiltinNode{Name: "string", Arguments: []ast.Node{builtin}}
	} else if name == "recall_name" {
		available = &ast.BinaryNode{Operator: "!=", Left: builtin, Right: &ast.StringNode{Value: ""}}
		builtin = &ast.ConditionalNode{Cond: available, Exp1: builtin, Exp2: &ast.NilNode{}}
	}
	if _, ok := (*node).(*ast.BinaryNode); ok {
		ast.Patch(node, &ast.BinaryNode{Operator: "or", Left: exists, Right: available})
	} else {
		ast.Patch(node, &ast.ConditionalNode{Cond: exists, Exp1: &ast.MemberNode{Node: target, Property: key}, Exp2: builtin})
	}
}
