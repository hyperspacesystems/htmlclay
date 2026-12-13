package dataapi

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/html"
)

// This file ports hyper-html-api/src/engine/diff.js and the adapter primitives listDiff calls. The
// list forms are `"sel[]"` (a scalar list, items are strings) and `["sel", {shape}]` (an object
// list). Both reconcile the incoming array against the rows the page already has, cloning the
// template row only when the list grows.

// listDiff is the reconciliation itself. ctx is the node the rule was written against, so the rows
// are its descendants; shape is null for a scalar list, the undefined sentinel for the `["sel"]`
// form (which the reference walks as a rule-less list), and the rule shape otherwise.
func (w *writer) listDiff(ctx *html.Node, selector, shape Value, newItems []Value, depth int, path []any) error {
	oldNodes, err := findListRows(ctx, selector)
	if err != nil {
		return err
	}

	if len(newItems) == 0 {
		for _, n := range oldNodes {
			w.remove(n)
		}
		return nil
	}

	needsTemplate := len(newItems) > len(oldNodes)
	var templateSource *html.Node
	if len(oldNodes) > 0 {
		templateSource = oldNodes[0]
	}
	if needsTemplate && templateSource == nil {
		templateSource, err = w.findFallbackTemplate(ctx, selector)
		if err != nil {
			return err
		}
		if templateSource == nil {
			return &EmptyListInsert{Path: path}
		}
	}

	oldValues := make([]Value, len(oldNodes))
	for i, n := range oldNodes {
		v, err := w.extractItem(n, shape)
		if err != nil {
			return err
		}
		oldValues[i] = v
	}

	// Only a list that grew can need a clone, because matchRows pairs every row it can.
	var template *html.Node
	if needsTemplate && templateSource != nil {
		template = w.cloneNode(templateSource)
		seed := hasAttribute(templateSource, cmsTemplateAttr)
		removeAttr(template, cmsTemplateAttr)
		// A seed is often hidden with the hidden attribute; its clones are real items.
		if seed {
			removeAttr(template, "hidden")
		}
		w.dirty[template] = true
		w.stripIds(template)
	}

	matches := matchRows(newItems, oldValues, shape, nil)

	var parent *html.Node
	anchorIdx := 0
	if len(oldNodes) > 0 {
		parent = oldNodes[0].Parent
		anchorIdx = indexInParent(parent, oldNodes[0])
	} else {
		parent, err = w.destinationFor(ctx, selector, templateSource, path)
		if err != nil {
			return err
		}
	}
	contiguous := isContiguousRun(oldNodes)

	used := map[int]bool{}
	fresh := make([]bool, 0, len(newItems))
	finalNodes := make([]*html.Node, len(newItems))
	for i := range newItems {
		if oldIdx := matches[i]; oldIdx >= 0 {
			used[oldIdx] = true
			fresh = append(fresh, false)
			finalNodes[i] = oldNodes[oldIdx]
			continue
		}
		fresh = append(fresh, true)
		cloned := w.cloneNode(template)
		w.stripIds(cloned)
		finalNodes[i] = cloned
	}

	// Remove only unmatched old nodes. Matched nodes stay attached so DOM identity (focus,
	// observers, animations) survives a reorder.
	for i, n := range oldNodes {
		if !used[i] {
			w.remove(n)
		}
	}

	if contiguous {
		// Place each final node at its target index. A node already there is left alone, and
		// insertAt moves an attached node, which both engines treat as "move to here".
		for i, node := range finalNodes {
			targetIdx := anchorIdx + i
			if indexInParent(parent, node) == targetIdx {
				continue
			}
			w.insertAt(parent, node, targetIdx)
		}
	} else {
		// The matched nodes are not a contiguous run of siblings, so the list has no DOM
		// order to restore and only the grown rows are placed.
		w.placeGrownItems(finalNodes, fresh, parent, anchorIdx)
	}

	items := newItems
	if _, isObject := shape.(*Object); w.strictRows && isObject {
		items = make([]Value, len(newItems))
		for i, item := range newItems {
			if _, plain := item.(*Object); plain && (fresh[i] || (matches[i] >= 0 && renamedRow(item, oldValues[matches[i]]))) {
				items[i] = blankItem(shape, item)
			} else {
				items[i] = item
			}
		}
	}
	return w.writeItems(finalNodes, shape, items, depth, path)
}

// findListRows is adapter.find(parentCtx, selector, opts): a non-string selector matches nothing,
// which is what cheerio answers for one.
func findListRows(ctx *html.Node, selector Value) ([]*html.Node, error) {
	s, ok := selector.(string)
	if !ok {
		return nil, nil
	}
	return Find(ctx, s, FindOpts{})
}

// findFallbackTemplate looks for a template-marked node matching the selector, walking up from
// parentCtx so a template defined once in an ancestor is found even when the immediate container
// has none. IncludeCMSTemplates is the reference's templateAttr:null: the fallback lookup MUST see
// the seed element to clone it for grow-from-zero.
func (w *writer) findFallbackTemplate(parentCtx *html.Node, selector Value) (*html.Node, error) {
	s, ok := selector.(string)
	if !ok {
		return nil, nil
	}
	// A leading ":scope >" anchors a row to its own context, so dropping just that anchor searches
	// the ancestors for the rest of the selector. A row selector that excludes seeds by hand
	// (":not([cms-template])") would hide the very seed this lookup is for.
	anchored := scopeAnchorRe.MatchString(s)
	exclusion := regexp.MustCompile(`:not\(\[` + regexp.QuoteMeta(cmsTemplateAttr) + `\]\)`)
	search := exclusion.ReplaceAllString(scopeAnchorRe.ReplaceAllString(s, ""), "")
	// The stripped anchor makes the rest of the selector far too loose on its own: the seed's own
	// selector says how deep its row's context sits, and its container has to be the one it names.
	steps := 0
	if anchored {
		steps = childSteps(search)
	}
	container := finalChildCombinatorLeft(search)
	scope := parentCtx
	for scope != nil {
		// IncludeCMSTemplates is the reference's templateAttr:null: the fallback lookup MUST see the
		// seed element to clone it for grow-from-zero.
		candidates, err := Find(scope, search, FindOpts{IncludeCMSTemplates: true})
		if err != nil {
			return nil, err
		}
		for _, n := range candidates {
			if _, ok := attrValue(n, cmsTemplateAttr); !ok {
				continue
			}
			if anchored && !matchesContextShape(parentCtx, n, steps) {
				continue
			}
			if container != "" {
				ok, err := matchesSelector(n.Parent, container)
				if err != nil {
					return nil, err
				}
				if !ok {
					continue
				}
			}
			return n, nil
		}
		scope = scope.Parent
	}
	return nil, nil
}

// scopeAnchorRe is a leading ":scope >" with the whitespace around it.
var scopeAnchorRe = regexp.MustCompile(`^` + jsSpaceClass + `*:scope` + jsSpaceClass + `*>` + jsSpaceClass + `*`)

// matchesSelector is the adapter's matches(node, selector): whether one existing node answers a
// selector, as opposed to Find, which returns its descendants.
func matchesSelector(node *html.Node, selector string) (bool, error) {
	if node == nil {
		return false, nil
	}
	sel, err := compileSelector(selector)
	if err != nil {
		return false, err
	}
	ctx := node.Parent
	if ctx == nil {
		ctx = node
	}
	matched, err := sel.match(ctx)
	if err != nil {
		return false, err
	}
	for _, m := range matched {
		if m == node {
			return true, nil
		}
	}
	return false, nil
}

// childSteps is diff.js childSteps: how many top-level child steps a stripped selector walks
// through ("p" is one, "ul.checklist-items > li" is two), or -1 when a descendant, "+" or "~"
// combinator makes the row's own context uncountable. Whitespace around a combinator is part of it,
// not a descendant step of its own.
func childSteps(selector string) int {
	depth := 0
	var quote byte
	steps := 1
	for i := 0; i < len(selector); i++ {
		ch := selector[i]
		switch {
		case ch == '\\':
			i++
		case quote != 0:
			if ch == quote {
				quote = 0
			}
		case ch == '"' || ch == '\'':
			quote = ch
		case ch == '[' || ch == '(':
			depth++
		case ch == ']' || ch == ')':
			if depth > 0 {
				depth--
			}
		case depth == 0 && ch == '>':
			steps++
		case depth == 0 && (ch == '+' || ch == '~'):
			return -1
		case depth == 0:
			if r, _ := utf8.DecodeRuneInString(selector[i:]); isJSSpace(r) {
				if !combinatorSpace(selector, i) {
					return -1
				}
				for i+1 < len(selector) {
					r, size := utf8.DecodeRuneInString(selector[i+1:])
					if !isJSSpace(r) {
						break
					}
					i += size
				}
			}
		}
	}
	return steps
}

// combinatorSpace reports whether the whitespace at index belongs to a ">", "+" or "~"; with a
// compound on both sides it is a descendant step of its own.
func combinatorSpace(selector string, index int) bool {
	end := index
	for end < len(selector) {
		r, size := utf8.DecodeRuneInString(selector[end:])
		if !isJSSpace(r) {
			break
		}
		end += size
	}
	before := byte(0)
	if index > 0 {
		before = selector[index-1]
	}
	after := byte(0)
	if end < len(selector) {
		after = selector[end]
	}
	return isCombinator(before) || isCombinator(after)
}

func isCombinator(ch byte) bool {
	return ch == '>' || ch == '+' || ch == '~'
}

// matchesContextShape is diff.js matchesContextShape: the node a stripped ":scope > ..." seed's own
// selector climbs to has this context's shape — the same tag, and every class this context carries.
func matchesContextShape(parentCtx, candidate *html.Node, steps int) bool {
	if steps < 0 {
		return true
	}
	node := candidate
	for i := 0; i < steps; i++ {
		node = node.Parent
		if node == nil {
			return false
		}
	}
	contextTag := nodeTagName(parentCtx)
	// A document or fragment context has no tag or class of its own to compare.
	if contextTag == "" {
		return true
	}
	tag := nodeTagName(node)
	if tag == "" || strings.ToLower(tag) != strings.ToLower(contextTag) {
		return false
	}
	own := map[string]bool{}
	for _, name := range classNames(node) {
		own[name] = true
	}
	for _, name := range classNames(parentCtx) {
		if !own[name] {
			return false
		}
	}
	return true
}

func nodeTagName(n *html.Node) string {
	if n == nil || n.Type != html.ElementNode {
		return ""
	}
	return n.Data
}

func classNames(n *html.Node) []string {
	value, ok := attrValue(n, "class")
	if !ok || value == "" {
		return nil
	}
	return strings.FieldsFunc(value, isJSSpace)
}

// destinationFor is diff.js destinationFor: where the rows of an empty list go. The clone source
// says what a row looks like; the selector's container inside the context says where rows live.
func (w *writer) destinationFor(ctx *html.Node, selector Value, templateSource *html.Node, path []any) (*html.Node, error) {
	seedParent := templateSource.Parent
	if seedParent != nil && isWithin(ctx, seedParent) && !isSeedOrNoData(seedParent) {
		return seedParent, nil
	}
	s, _ := selector.(string)
	container := finalChildCombinatorLeft(s)
	if container == "" {
		return nil, &EmptyListInsert{Path: path, Message: `the list selector "` + s + `" names no container to hold the new rows — write it as "container > row" (for example "ol.comments > li") so the cloned row lands in the list`}
	}
	// ":scope" names the context itself. A document or a fragment is not a container that can hold
	// rows, and placing a row at index zero of one would put it outside <html>.
	var found []*html.Node
	var err error
	if container == ":scope" {
		if nodeTagName(ctx) != "" {
			found = []*html.Node{ctx}
		}
	} else {
		found, err = Find(ctx, container, FindOpts{})
		if err != nil {
			return nil, err
		}
	}
	destinations := make([]*html.Node, 0, len(found))
	for _, node := range found {
		if !isSeedOrNoData(node) {
			destinations = append(destinations, node)
		}
	}
	if len(destinations) == 0 {
		return nil, &EmptyListInsert{Path: path, Message: `no container matching "` + container + `" inside this context to hold the new rows`}
	}
	if len(destinations) > 1 {
		return nil, &EmptyListInsert{Path: path, Message: `"` + container + `" matches ` + strconv.Itoa(len(destinations)) + ` containers inside this context, so the new rows have no single destination`}
	}
	return destinations[0], nil
}

func isWithin(ancestor, node *html.Node) bool {
	for current := node; current != nil; current = current.Parent {
		if current == ancestor {
			return true
		}
	}
	// A document (or a root) is not an element, so a parent walk from inside it stops at <html> and
	// never reaches it. Ask Find whether it sees the node from there instead.
	if ancestor.Parent != nil {
		return false
	}
	found, err := Find(ancestor, "*", FindOpts{IncludeRulesTag: true, IncludeCMSTemplates: true})
	if err != nil {
		return false
	}
	for _, n := range found {
		if n == node {
			return true
		}
	}
	return false
}

// isSeedOrNoData is diff.js isSeedOrNoData: a node inside a seed bank or a no-data region says
// nothing about where a list's rows live.
func isSeedOrNoData(node *html.Node) bool {
	for current := node; current != nil; current = current.Parent {
		if _, ok := attrValue(current, cmsTemplateAttr); ok {
			return true
		}
		if isNoData(current) {
			return true
		}
	}
	return false
}

// renamedRow is diff.js renamed: a row the write gives a different id is a new row, even when
// matching reused an old element for it.
func renamedRow(item, old Value) bool {
	o, ok := old.(*Object)
	if !ok {
		return false
	}
	oldID, _ := o.Get("id")
	n, ok := item.(*Object)
	if !ok || oldID == nil || jsTrim(jsString(oldID)) == "" {
		return false
	}
	newID, _ := n.Get("id")
	return newID != nil && jsTrim(jsString(newID)) != "" && jsString(newID) != jsString(oldID)
}

// extractItem reads one row back for matching. A scalar list reads the trimmed text; anything else
// goes through the read engine with the row as context.
func (w *writer) extractItem(node *html.Node, shape Value) (Value, error) {
	if shape == nil {
		return trimmedText(node), nil
	}
	return extractAt(w.d, node, shape, trace{})
}

// writeItems applies the per-item value. A scalar list writes text, so the policy applies; an
// object list recurses through the same rule walk.
func (w *writer) writeItems(finalNodes []*html.Node, shape Value, newItems []Value, depth int, path []any) error {
	for i, node := range finalNodes {
		if shape == nil {
			w.setText(node, newItems[i])
			continue
		}
		// applyAt may replace the node (@outerHTML on the item itself); capture the return so
		// finalNodes stays current for later passes.
		newNode, err := w.applyAt(node, shape, newItems[i], depth+1, appendPath(path, i))
		if err != nil {
			return err
		}
		if newNode != nil && newNode != node {
			finalNodes[i] = newNode
		}
	}
	return nil
}

// placeGrownItems puts each grown row after the surviving node before it. With none before it, the
// row falls back to where the list started.
func (w *writer) placeGrownItems(finalNodes []*html.Node, fresh []bool, fallbackParent *html.Node, fallbackIdx int) {
	var anchor *html.Node
	nextFallbackIdx := fallbackIdx
	for i := 0; i < len(finalNodes); i++ {
		if !fresh[i] {
			anchor = finalNodes[i]
			continue
		}
		parent := fallbackParent
		if anchor != nil {
			parent = anchor.Parent
		}
		if parent == nil {
			continue
		}
		at := nextFallbackIdx
		if anchor != nil {
			at = indexInParent(parent, anchor) + 1
		} else {
			nextFallbackIdx++
		}
		w.insertAt(parent, finalNodes[i], at)
		anchor = finalNodes[i]
	}
}

// isContiguousRun reports whether the rows occupy a contiguous run of element siblings under one
// parent. Two containers, or an unowned sibling between two rows, has no list order to restore.
func isContiguousRun(nodes []*html.Node) bool {
	if len(nodes) <= 1 {
		return true
	}
	parent := nodes[0].Parent
	if parent == nil {
		return false
	}
	siblings := adapterChildren(parent)
	indices := make([]int, 0, len(nodes))
	for _, n := range nodes {
		i := indexOfNode(siblings, n)
		if i == -1 {
			return false
		}
		indices = append(indices, i)
	}
	sort.Ints(indices)
	return indices[len(indices)-1]-indices[0] == len(indices)-1
}

// indexInParent is adapter.children(parent).findIndex(sameNode).
func indexInParent(parent, target *html.Node) int {
	return indexOfNode(adapterChildren(parent), target)
}

// adapterChildren is cheerioAdapter.children: element children only, and when any of them is
// no-data the no-data ones are left out. It is not recursive — a no-data descendant of a child
// does not change the answer.
func adapterChildren(n *html.Node) []*html.Node {
	if n == nil {
		return nil
	}
	all := elementChildren(n)
	for _, c := range all {
		if isNoData(c) {
			out := make([]*html.Node, 0, len(all))
			for _, k := range all {
				if !isNoData(k) {
					out = append(out, k)
				}
			}
			return out
		}
	}
	return all
}

// elementChildren is cheerio's children(): element nodes only, text and comments left out, no
// no-data filtering.
func elementChildren(n *html.Node) []*html.Node {
	var out []*html.Node
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.ElementNode {
			out = append(out, c)
		}
	}
	return out
}

// insertAt is cheerioAdapter.insertAt: the index counts element children, and with a no-data child
// anywhere in the list the no-data ones are stepped over instead of counted. A node that is
// already attached is moved.
func (w *writer) insertAt(parent, node *html.Node, index int) {
	w.dirty[parent] = true
	if node.Parent != nil {
		w.dirty[node.Parent] = true
	}

	all := elementChildren(parent)
	noData := false
	for _, c := range all {
		if isNoData(c) {
			noData = true
			break
		}
	}

	var anchor *html.Node
	if !noData {
		if index < len(all) {
			anchor = all[index]
		}
	} else {
		content := make([]*html.Node, 0, len(all))
		for _, c := range all {
			if !isNoData(c) {
				content = append(content, c)
			}
		}
		switch {
		case index < len(content):
			anchor = content[index]
		case len(content) > 0:
			anchor = content[len(content)-1].NextSibling
		case len(all) > 0:
			anchor = all[0]
		}
	}

	if anchor == node {
		return
	}
	detach(node)
	if anchor != nil && anchor.Parent == parent {
		parent.InsertBefore(node, anchor)
		return
	}
	parent.AppendChild(node)
}

// remove is cheerioAdapter.remove under the guard: detach the node and mark the parent, whose
// children changed. Removing a node that is, or contains, the page's rules tag would delete the
// tag, so the removal is refused and recorded rather than performed.
func (w *writer) remove(node *html.Node) {
	if node == nil {
		return
	}
	if w.isOrHoldsRulesTag(node) {
		w.refuse(node, "removing this would delete the data rules tag")
		return
	}
	if node.Parent != nil {
		w.dirty[node.Parent] = true
	}
	detach(node)
}

func (w *writer) isOrHoldsRulesTag(n *html.Node) bool {
	return isRulesTag(n) || w.holdsRulesTag(n)
}

func detach(n *html.Node) {
	if n != nil && n.Parent != nil {
		n.Parent.RemoveChild(n)
	}
}

// cloneNode is cheerioAdapter.clone: a deep copy whose no-data descendants are left out. A copied
// <template> gets its own deep-copied content entry, because the document's renderer reads template
// markup from that map rather than from the children.
func (w *writer) cloneNode(n *html.Node) *html.Node {
	if n == nil || isNoData(n) {
		return nil
	}

	c := &html.Node{
		Type:      n.Type,
		DataAtom:  n.DataAtom,
		Data:      n.Data,
		Namespace: n.Namespace,
	}
	if len(n.Attr) > 0 {
		c.Attr = append([]html.Attribute(nil), n.Attr...)
	}
	for child := n.FirstChild; child != nil; child = child.NextSibling {
		if cc := w.cloneNode(child); cc != nil {
			c.AppendChild(cc)
		}
	}
	if kids := w.d.templateChildren(n); kids != nil {
		var copied []*html.Node
		for _, k := range kids {
			if ck := w.cloneNode(k); ck != nil {
				copied = append(copied, ck)
			}
		}
		if len(copied) > 0 {
			w.d.templateContent[c] = copied
		}
	}

	w.cloned[c] = true
	return c
}

// stripIds is cheerioAdapter.stripIds. The node itself is only stripped when its id has a value —
// cheerio reads it through attr(), where id="" is falsy — while descendants are matched by the
// [id] selector, so an empty id there is removed too.
func (w *writer) stripIds(node *html.Node) int {
	if node == nil {
		return 0
	}
	count := 0
	if v, ok := attrValue(node, "id"); ok && v != "" {
		removeAttr(node, "id")
		count++
	}

	var walk func(*html.Node)
	walk = func(n *html.Node) {
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if _, ok := attrValue(c, "id"); ok {
				removeAttr(c, "id")
				count++
			}
			walk(c)
		}
		for _, k := range w.d.templateChildren(n) {
			if _, ok := attrValue(k, "id"); ok {
				removeAttr(k, "id")
				count++
			}
			walk(k)
		}
	}
	walk(node)
	return count
}
