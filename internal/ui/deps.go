package ui

import (
	"context"

	"github.com/unxed/vtui"

	"github.com/vpoluyaktov/systemd-explorer/internal/model"
	"github.com/vpoluyaktov/systemd-explorer/internal/systemd"
)

const (
	depsDepth = 3
	depsNodes = 300
)

// depNode is one unit in the dependency tree.
type depNode struct {
	name, kind string
	repeated   bool // expanded elsewhere in this tree
	err        error
	children   []*depNode
}

type depTree struct {
	needs, neededBy []*depNode
	err             error
	truncated       bool
}

// dependencyTree walks both directions breadth first, so that the node limit
// cuts the deepest levels, and expands every unit once per direction.
func dependencyTree(ctx context.Context, m systemd.Manager, name string) depTree {
	var t depTree
	cache := map[string]model.Dependencies{}
	read := func(unit string) (model.Dependencies, error) {
		if d, ok := cache[unit]; ok {
			return d, nil
		}
		d, err := m.Dependencies(ctx, unit)
		if err == nil {
			cache[unit] = d
		}
		return d, err
	}
	root, err := read(name)
	if err != nil {
		t.err = err
		return t
	}

	count := 0
	walk := func(first []model.Relation, next func(model.Dependencies) []model.Relation) []*depNode {
		expanded := map[string]bool{name: true}
		var level []*depNode
		add := func(into *[]*depNode, relations []model.Relation) {
			for _, r := range relations {
				if count >= depsNodes {
					t.truncated = true
					return
				}
				count++
				n := &depNode{name: r.Name, kind: r.Kind}
				*into = append(*into, n)
				level = append(level, n)
			}
		}
		var top []*depNode
		add(&top, first)
		for depth := 1; depth < depsDepth && len(level) > 0; depth++ {
			current := level
			level = nil
			for _, n := range current {
				if expanded[n.name] {
					n.repeated = true
					continue
				}
				expanded[n.name] = true
				d, err := read(n.name)
				if err != nil {
					n.err = err
					continue
				}
				add(&n.children, next(d))
			}
		}
		return top
	}
	t.needs = walk(root.Needs, func(d model.Dependencies) []model.Relation { return d.Needs })
	t.neededBy = walk(root.NeededBy, func(d model.Dependencies) []model.Relation { return d.NeededBy })
	return t
}

// treeNodes turns a dependency tree into vtui nodes. Data holds the unit name.
func (a *app) treeNodes(t depTree) *vtui.TreeNode {
	root := &vtui.TreeNode{Expanded: true}
	if t.err != nil {
		root.AddChild(&vtui.TreeNode{Text: sanitize("Cannot read: " + t.err.Error())})
		return root
	}
	var convert func(n *depNode) *vtui.TreeNode
	convert = func(n *depNode) *vtui.TreeNode {
		mark := ""
		switch u := a.states[n.name]; {
		case u.Failed():
			mark = "!! "
		case u.Active != "active":
			mark = "- " // including units that are not installed
		}
		label := mark + n.name + " (" + n.kind + ")"
		if n.repeated {
			label += " ^"
		}
		if n.err != nil {
			label += " [unreadable]"
		}
		out := &vtui.TreeNode{Text: sanitize(label), Data: n.name}
		for _, c := range n.children {
			out.AddChild(convert(c))
		}
		return out
	}
	for _, group := range []struct {
		title string
		nodes []*depNode
	}{{"Needs", t.needs}, {"Needed by", t.neededBy}} {
		title := group.title
		if len(group.nodes) == 0 {
			title += ": nothing"
		}
		top := &vtui.TreeNode{Text: title, Expanded: true}
		for _, n := range group.nodes {
			top.AddChild(convert(n))
		}
		root.AddChild(top)
	}
	if t.truncated {
		root.AddChild(&vtui.TreeNode{Text: "(too large, deeper levels cut)"})
	}
	return root
}

// visibleNodes mirrors vtui.TreeView's private flattened list, so that
// TreeView.SelectPos can be mapped back to a node.
func visibleNodes(root *vtui.TreeNode) []*vtui.TreeNode {
	var out []*vtui.TreeNode
	var walk func(n *vtui.TreeNode)
	walk = func(n *vtui.TreeNode) {
		out = append(out, n)
		if n.Expanded {
			for _, c := range n.Children {
				walk(c)
			}
		}
	}
	if root != nil {
		for _, c := range root.Children {
			walk(c)
		}
	}
	return out
}
