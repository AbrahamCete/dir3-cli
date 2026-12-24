package dir3

import (
	"context"
	"fmt"
	"slices"
)

// treeRow is the part of a unit row that a tree needs.
type treeRow struct {
	node   TreeNode
	parent string
}

// Tree returns a unit with its ancestors and one page of its direct children. The children
// are organic units; a warning says when other workbooks can also have dependents.
func (c *Client) Tree(ctx context.Context, q TreeQuery) (*TreeResult, error) {
	code, scopes, err := parseCode("code", q.Code)
	if err != nil {
		return nil, err
	}
	if kindOf(scopes[0]) == KindSIR {
		return nil, &ValidationError{Message: "offices have no unit tree; get the office to see its units"}
	}
	if err := validatePage(q.Limit, q.Offset); err != nil {
		return nil, err
	}
	links, err := c.links(ctx)
	if err != nil {
		return nil, err
	}
	b := c.newBatch()
	res := &TreeResult{}
	home, start := scopes[0], code
	if kindOf(home) != KindUnits {
		// Invoicing units, chambers, and groups hang from a unit of another workbook.
		u, err := b.findUnit(ctx, links, code, scopes)
		if err != nil {
			return nil, err
		}
		res.Unit, start = *u, ""
		if u.ResponsibleCode != nil {
			if parent, parentScopes, err := parseCode("parent", *u.ResponsibleCode); err == nil && kindOf(parentScopes[0]) == KindUnits {
				start, home = parent, parentScopes[0]
			}
		}
	}

	rows := map[string]treeRow{}
	children := []TreeNode{}
	var self *Unit
	if start != "" {
		err := b.scan(ctx, links, home, func(r record) {
			id := r.get(colUnit)
			node := TreeNode{Code: id, Name: r.get(colUnit + nameOf), HierarchyLevel: hierarchyLevel(r), EntityTypeCode: r.text(colEntityType), StatusCode: r.text(colStatus)}
			parent := r.get(colParent)
			rows[id] = treeRow{node, parent}
			if id == code && self == nil {
				u := unitFrom(r, home)
				self = &u
			}
			if start == code && parent == code && id != code {
				children = append(children, node)
			}
		}, nil)
		if err != nil {
			return nil, err
		}
	}
	if start == code {
		if self == nil {
			if len(children) > 0 {
				return nil, &NotFoundError{Message: fmt.Sprintf("no published DIR3 workbook contains code %s, although %d units name it as their parent", code, len(children))}
			}
			return nil, notFound(code)
		}
		res.Unit = *self
	}

	var warnings []Warning
	if start == "" {
		warnings = append(warnings, Warning{"parent_not_listed", "The row does not name a known responsible unit."})
	} else {
		first := start
		if start == code {
			first = rows[code].parent
		}
		res.Ancestors, res.AncestorsComplete, warnings = climb(rows, code, first)
	}
	if start == code && len(scopesUnder(home, []string{"camaras", "gal"})) > 0 {
		warnings = append(warnings, Warning{"organic_children_only", "Children are organic units only. Chambers of commerce or local action groups can also depend on this unit: use search --parent " + code + " (in MCP, dir3_search_units with parent)."})
	}
	slices.Reverse(res.Ancestors)
	if res.Ancestors == nil {
		res.Ancestors = []TreeNode{}
	}
	res.Children.Units, res.Children.Page = pageOf(children, len(children), q.Offset, q.Limit)
	res.Meta = b.meta(warnings...)
	return res, nil
}

// climb follows parents from next to the root. A root names itself as its parent; its
// hierarchy level is 0. Some units with a higher level also name themselves, so their
// real ancestors are unknown.
func climb(rows map[string]treeRow, code, next string) (chain []TreeNode, complete bool, warnings []Warning) {
	visited := map[string]bool{code: true}
	child := code
	for {
		switch {
		case next == "":
			return chain, false, []Warning{{"parent_not_listed", "Unit " + child + " does not name a parent."}}
		case next == child:
			if level := rows[child].node.HierarchyLevel; level == nil || *level != 0 {
				return chain, false, []Warning{{"self_parent", "Unit " + child + " names itself as its parent, but it is not a root unit. Its real ancestors are not published."}}
			}
			return chain, true, nil
		case visited[next]:
			return chain, false, []Warning{{"hierarchy_cycle", "The published hierarchy has a cycle at unit " + next + "."}}
		case len(chain) == maxAncestors:
			return chain, false, []Warning{{"hierarchy_too_deep", fmt.Sprintf("The chain was cut after %d ancestors.", maxAncestors)}}
		}
		row, ok := rows[next]
		if !ok {
			return chain, false, []Warning{{"parent_not_listed", "Unit " + child + " depends on " + next + ", which the workbook does not list."}}
		}
		visited[next] = true
		chain = append(chain, row.node)
		child, next = next, row.parent
	}
}
