package dataapi

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"testing"
)

const strictRowsSRC = `<!doctype html><html><head>
<script type="application/json" data-rules-name="api" data-rules-version="1">{"lists":["#board > section.list",{"id":"@data-id","title":"h2","cards":["ul > li.card",{"id":"@data-id","title":".t","desc":".d"}]}]}</script>
</head><body><main id="board">
<section class="list" data-id="l-ideas"><h2>Ideas</h2><ul><li class="card" data-id="c-1"><span class="t">First</span><span class="d">Sample description</span></li></ul></section>
<section class="list" data-id="l-done"><h2>Done</h2><ul><li class="card" data-id="c-2"><span class="t">Second</span><span class="d">Other</span></li></ul></section>
</main></body></html>`

func strictRowsRead(t *testing.T, html []byte) *Object {
	t.Helper()
	r, err := ReadDocument(html, ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return r.Data.(*Object)
}

func strictRowsLists(t *testing.T, data *Object) []Value {
	t.Helper()
	lists, _ := data.Get("lists")
	return lists.([]Value)
}

func strictRowsCards(t *testing.T, list Value) []Value {
	t.Helper()
	cards, _ := list.(*Object).Get("cards")
	return cards.([]Value)
}

func strictRowsWithCard(t *testing.T, card Value, list int) *Object {
	t.Helper()
	data := strictRowsRead(t, []byte(strictRowsSRC))
	lists := strictRowsLists(t, data)
	l := lists[list].(*Object)
	cards := append(append([]Value{}, strictRowsCards(t, l)...), card)
	l.Set("cards", cards)
	return data
}

func strictRowsCard(id, title string) *Object {
	card := NewObject()
	if id != "" {
		card.Set("id", id)
	}
	card.Set("title", title)
	return card
}

func TestStrictRowsCloningOff(t *testing.T) {
	result, err := WriteDocument([]byte(strictRowsSRC), strictRowsWithCard(t, strictRowsCard("", "Third"), 0), "api")
	if err != nil {
		t.Fatal(err)
	}
	out := strictRowsRead(t, result.HTML)
	cards := strictRowsCards(t, strictRowsLists(t, out)[0])
	desc, _ := cards[1].(*Object).Get("desc")
	if desc != "Sample description" {
		t.Fatalf("new card desc = %v, want the cloned sample description", desc)
	}
}

func TestStrictRowsNewRowNeedsId(t *testing.T) {
	_, err := WriteDocumentWith([]byte(strictRowsSRC), strictRowsWithCard(t, strictRowsCard("", "Third"), 0), "api", WriteOptions{StrictRows: true})
	var needsID *NewRowNeedsId
	if !errors.As(err, &needsID) {
		t.Fatalf("error = %v, want *NewRowNeedsId", err)
	}
	const want = `the row at "lists.0.cards.1" has no id. Give every new row its own id that no other row uses, and keep the id of every row you send back.`
	if got := needsID.Error(); got != want {
		t.Fatalf("message = %q, want %q", got, want)
	}
}

func TestStrictRowsNewCardStartsBlank(t *testing.T) {
	result, err := WriteDocumentWith([]byte(strictRowsSRC), strictRowsWithCard(t, strictRowsCard("c-3", "Third"), 0), "api", WriteOptions{StrictRows: true})
	if err != nil {
		t.Fatal(err)
	}
	out := strictRowsRead(t, result.HTML)
	cards := strictRowsCards(t, strictRowsLists(t, out)[0])
	if len(cards) != 2 {
		t.Fatalf("cards = %d, want 2", len(cards))
	}
	ids := []string{}
	descs := []string{}
	for _, card := range cards {
		id, _ := card.(*Object).Get("id")
		desc, _ := card.(*Object).Get("desc")
		ids = append(ids, id.(string))
		descs = append(descs, desc.(string))
	}
	if ids[0] != "c-1" || ids[1] != "c-3" {
		t.Fatalf("ids = %v, want [c-1 c-3]", ids)
	}
	if descs[1] != "" {
		t.Fatalf("new card desc = %q, want blank", descs[1])
	}
	if descs[0] != "Sample description" {
		t.Fatalf("old card desc = %q, want untouched", descs[0])
	}
}

func TestStrictRowsNewListNeedsId(t *testing.T) {
	data := strictRowsRead(t, []byte(strictRowsSRC))
	lists := strictRowsLists(t, data)
	later := NewObject()
	later.Set("title", "Later")
	later.Set("cards", []Value{})
	data.Set("lists", append(append([]Value{}, lists...), later))
	_, err := WriteDocumentWith([]byte(strictRowsSRC), data, "api", WriteOptions{StrictRows: true})
	var needsID *NewRowNeedsId
	if !errors.As(err, &needsID) {
		t.Fatalf("error = %v, want *NewRowNeedsId", err)
	}
	const want = `the row at "lists.2" has no id. Give every new row its own id that no other row uses, and keep the id of every row you send back.`
	if got := needsID.Error(); got != want {
		t.Fatalf("message = %q, want %q", got, want)
	}
}

func TestStrictRowsDuplicateId(t *testing.T) {
	data := strictRowsRead(t, []byte(strictRowsSRC))
	lists := strictRowsLists(t, data)
	for i, id := range []string{"c-9", "c-9"} {
		l := lists[i].(*Object)
		card := NewObject()
		card.Set("id", id)
		card.Set("title", []string{"A", "B"}[i])
		l.Set("cards", append(append([]Value{}, strictRowsCards(t, l)...), card))
	}
	_, err := WriteDocumentWith([]byte(strictRowsSRC), data, "api", WriteOptions{StrictRows: true})
	var dupID *DuplicateRowId
	if !errors.As(err, &dupID) {
		t.Fatalf("error = %v, want *DuplicateRowId", err)
	}
	const want = `the row at "lists.1.cards.1" uses the id "c-9", which the row at "lists.0.cards.1" already uses. Give every row its own id.`
	if got := dupID.Error(); got != want {
		t.Fatalf("message = %q, want %q", got, want)
	}
}

func TestStrictRowsOldRowsKeepIds(t *testing.T) {
	data := strictRowsRead(t, []byte(strictRowsSRC))
	for _, list := range strictRowsLists(t, data) {
		l := list.(*Object)
		cards := strictRowsCards(t, l)
		stripped := make([]Value, len(cards))
		for i, card := range cards {
			without := NewObject()
			for _, key := range card.(*Object).Keys() {
				if key == "id" {
					continue
				}
				v, _ := card.(*Object).Get(key)
				without.Set(key, v)
			}
			stripped[i] = without
		}
		l.Set("cards", stripped)
	}
	result, err := WriteDocumentWith([]byte(strictRowsSRC), data, "api", WriteOptions{StrictRows: true})
	if err != nil {
		t.Fatal(err)
	}
	out := strictRowsRead(t, result.HTML)
	ids := []string{}
	for _, list := range strictRowsLists(t, out) {
		for _, card := range strictRowsCards(t, list) {
			id, _ := card.(*Object).Get("id")
			ids = append(ids, id.(string))
		}
	}
	if strings.Join(ids, ",") != "c-1,c-2" {
		t.Fatalf("ids = %v, want [c-1 c-2]", ids)
	}
}

func withoutKey(o *Object, skip string) *Object {
	out := NewObject()
	for _, key := range o.Keys() {
		if key == skip {
			continue
		}
		v, _ := o.Get(key)
		out.Set(key, v)
	}
	return out
}

func newRowIDError(t *testing.T, err error, path string) {
	t.Helper()
	var needsID *NewRowNeedsId
	if !errors.As(err, &needsID) {
		t.Fatalf("error = %v, want *NewRowNeedsId", err)
	}
	want := `the row at "` + path + `" has no id. Give every new row its own id that no other row uses, and keep the id of every row you send back.`
	if got := needsID.Error(); got != want {
		t.Fatalf("message = %q, want %q", got, want)
	}
}

func TestStrictRowsNewListCardNeedsId(t *testing.T) {
	data := strictRowsRead(t, []byte(strictRowsSRC))
	lists := strictRowsLists(t, data)
	later := NewObject()
	later.Set("id", "l-new")
	later.Set("title", "Later")
	card := NewObject()
	card.Set("title", "No id card")
	later.Set("cards", []Value{card})
	data.Set("lists", append(append([]Value{}, lists...), later))
	_, err := WriteDocumentWith([]byte(strictRowsSRC), data, "api", WriteOptions{StrictRows: true})
	newRowIDError(t, err, "lists.2.cards.0")
}

func TestStrictRowsKeptIdStopsReuse(t *testing.T) {
	data := strictRowsRead(t, []byte(strictRowsSRC))
	lists := strictRowsLists(t, data)
	first := lists[0].(*Object)
	cards := strictRowsCards(t, first)
	stripped := NewObject()
	for _, key := range cards[0].(*Object).Keys() {
		if key == "id" {
			continue
		}
		v, _ := cards[0].(*Object).Get(key)
		stripped.Set(key, v)
	}
	first.Set("cards", append([]Value{stripped}, cards[1:]...))
	second := lists[1].(*Object)
	copyCard := NewObject()
	copyCard.Set("id", "c-1")
	copyCard.Set("title", "Copy")
	second.Set("cards", append(append([]Value{}, strictRowsCards(t, second)...), copyCard))
	_, err := WriteDocumentWith([]byte(strictRowsSRC), data, "api", WriteOptions{StrictRows: true})
	var dupID *DuplicateRowId
	if !errors.As(err, &dupID) {
		t.Fatalf("error = %v, want *DuplicateRowId", err)
	}
	const want = `the row at "lists.1.cards.1" uses the id "c-1", which the row at "lists.0.cards.0" already uses. Give every row its own id.`
	if got := dupID.Error(); got != want {
		t.Fatalf("message = %q, want %q", got, want)
	}
}

func TestStrictRowsUntouchedListKeepsId(t *testing.T) {
	data := strictRowsRead(t, []byte(strictRowsSRC))
	lists := strictRowsLists(t, data)
	first := lists[0].(*Object)
	clash := NewObject()
	clash.Set("id", "c-2")
	clash.Set("title", "Clash")
	first.Set("cards", append(append([]Value{}, strictRowsCards(t, first)...), clash))
	lists[1] = withoutKey(lists[1].(*Object), "cards")
	_, err := WriteDocumentWith([]byte(strictRowsSRC), data, "api", WriteOptions{StrictRows: true})
	var dupID *DuplicateRowId
	if !errors.As(err, &dupID) {
		t.Fatalf("error = %v, want *DuplicateRowId", err)
	}
	const want = `the row at "lists.1.cards.0" uses the id "c-2", which the row at "lists.0.cards.1" already uses. Give every row its own id.`
	if got := dupID.Error(); got != want {
		t.Fatalf("message = %q, want %q", got, want)
	}
}

func TestStrictRowsClearedIdNeedsId(t *testing.T) {
	for _, cleared := range []Value{"", nil} {
		data := strictRowsRead(t, []byte(strictRowsSRC))
		cards, _ := strictRowsLists(t, data)[0].(*Object).Get("cards")
		cards.([]Value)[0].(*Object).Set("id", cleared)
		_, err := WriteDocumentWith([]byte(strictRowsSRC), data, "api", WriteOptions{StrictRows: true})
		newRowIDError(t, err, "lists.0.cards.0")
	}
}

func TestStrictRowsRenamedRowStartsBlank(t *testing.T) {
	data := strictRowsRead(t, []byte(strictRowsSRC))
	renamed := NewObject()
	renamed.Set("id", "c-new")
	renamed.Set("title", "Brand new")
	strictRowsLists(t, data)[0].(*Object).Set("cards", []Value{renamed})
	result, err := WriteDocumentWith([]byte(strictRowsSRC), data, "api", WriteOptions{StrictRows: true})
	if err != nil {
		t.Fatal(err)
	}
	out := strictRowsRead(t, result.HTML)
	cards := strictRowsCards(t, strictRowsLists(t, out)[0])
	if len(cards) != 1 {
		t.Fatalf("cards = %d, want 1", len(cards))
	}
	desc, _ := cards[0].(*Object).Get("desc")
	if desc != "" {
		t.Fatalf("renamed card desc = %v, want blank", desc)
	}
}

func TestStrictRowsExistingDuplicateAccepted(t *testing.T) {
	firstCard := `<li class="card" data-id="c-1"><span class="t">First</span><span class="d">Sample description</span></li>`
	src := strings.Replace(strictRowsSRC, firstCard, firstCard+firstCard, 1)
	if src == strictRowsSRC {
		t.Fatal("fixture did not contain the first card")
	}
	data := strictRowsRead(t, []byte(src))
	strictRowsLists(t, data)[0].(*Object).Set("title", "Ideas 2")
	if _, err := WriteDocumentWith([]byte(src), data, "api", WriteOptions{StrictRows: true}); err != nil {
		t.Fatal(err)
	}
}

func TestStrictRowsOffAcceptsIDProblems(t *testing.T) {
	builders := []func(t *testing.T) (*Object, string){
		func(t *testing.T) (*Object, string) {
			data := strictRowsRead(t, []byte(strictRowsSRC))
			later := NewObject()
			later.Set("id", "l-new")
			later.Set("title", "Later")
			card := NewObject()
			card.Set("title", "No id card")
			later.Set("cards", []Value{card})
			data.Set("lists", append(append([]Value{}, strictRowsLists(t, data)...), later))
			return data, strictRowsSRC
		},
		func(t *testing.T) (*Object, string) {
			data := strictRowsRead(t, []byte(strictRowsSRC))
			lists := strictRowsLists(t, data)
			cards := strictRowsCards(t, lists[0])
			stripped := NewObject()
			for _, key := range cards[0].(*Object).Keys() {
				if key == "id" {
					continue
				}
				v, _ := cards[0].(*Object).Get(key)
				stripped.Set(key, v)
			}
			lists[0].(*Object).Set("cards", append([]Value{stripped}, cards[1:]...))
			copyCard := NewObject()
			copyCard.Set("id", "c-1")
			copyCard.Set("title", "Copy")
			lists[1].(*Object).Set("cards", append(append([]Value{}, strictRowsCards(t, lists[1])...), copyCard))
			return data, strictRowsSRC
		},
		func(t *testing.T) (*Object, string) {
			data := strictRowsRead(t, []byte(strictRowsSRC))
			lists := strictRowsLists(t, data)
			clash := NewObject()
			clash.Set("id", "c-2")
			clash.Set("title", "Clash")
			lists[0].(*Object).Set("cards", append(append([]Value{}, strictRowsCards(t, lists[0])...), clash))
			lists[1] = withoutKey(lists[1].(*Object), "cards")
			return data, strictRowsSRC
		},
		func(t *testing.T) (*Object, string) {
			data := strictRowsRead(t, []byte(strictRowsSRC))
			cards, _ := strictRowsLists(t, data)[0].(*Object).Get("cards")
			cards.([]Value)[0].(*Object).Set("id", "")
			return data, strictRowsSRC
		},
	}
	for i, build := range builders {
		data, src := build(t)
		if _, err := WriteDocument([]byte(src), data, "api"); err != nil {
			t.Fatalf("case %d: WriteDocument = %v, want accepted without strictRows", i+1, err)
		}
	}
}

func kanbanSource(t *testing.T) []byte {
	t.Helper()
	src, err := os.ReadFile("../../service/local/src/main/document-templates/kanban.html")
	if err != nil {
		t.Fatal(err)
	}
	return src
}

// kanbanSeeds returns the api-seeds block through the closing tag of its outer div, which a write
// must never touch.
func kanbanSeeds(t *testing.T, html []byte) string {
	t.Helper()
	const open = `<div id="api-seeds"`
	const close = "</ol>\n</div>"
	start := bytes.Index(html, []byte(open))
	if start < 0 {
		t.Fatal("no api-seeds block")
	}
	end := bytes.Index(html[start:], []byte(close))
	if end < 0 {
		t.Fatal("no api-seeds closing tag")
	}
	return string(html[start : start+end+len(close)])
}

func TestKanbanTwoWriteFill(t *testing.T) {
	src := kanbanSource(t)

	emptied := NewObject()
	emptied.Set("lists", []Value{})
	emptied.Set("labelDefs", []Value{})
	emptied.Set("people", []Value{})
	emptied.Set("thanks", []Value{})
	first, err := WriteDocumentWith(src, emptied, "api", WriteOptions{StrictRows: true})
	if err != nil {
		t.Fatal(err)
	}

	card := func(id, num, title string) *Object {
		c := NewObject()
		c.Set("id", id)
		c.Set("num", num)
		c.Set("title", title)
		return c
	}
	list := NewObject()
	list.Set("id", "l-p1")
	list.Set("title", "To book")
	list.Set("tone", "0")
	list.Set("cards", []Value{card("c-p1", "1", "Flights"), card("c-p2", "2", "Hotel")})
	fill := NewObject()
	fill.Set("boardName", "Trip")
	fill.Set("nextCard", "3")
	fill.Set("lists", []Value{list})
	second, err := WriteDocumentWith(first.HTML, fill, "api", WriteOptions{StrictRows: true})
	if err != nil {
		t.Fatal(err)
	}

	data := strictRowsRead(t, second.HTML)
	lists, _ := data.Get("lists")
	got := lists.([]Value)
	if len(got) != 1 {
		t.Fatalf("lists = %d, want 1", len(got))
	}
	if id, _ := got[0].(*Object).Get("id"); id != "l-p1" {
		t.Fatalf("list id = %v, want l-p1", id)
	}
	cards, _ := got[0].(*Object).Get("cards")
	rows := cards.([]Value)
	if len(rows) != 2 {
		t.Fatalf("cards = %d, want 2", len(rows))
	}
	wantIDs := []string{"c-p1", "c-p2"}
	wantTitles := []string{"Flights", "Hotel"}
	for i, row := range rows {
		if id, _ := row.(*Object).Get("id"); id != wantIDs[i] {
			t.Fatalf("card %d id = %v, want %s", i, id, wantIDs[i])
		}
		if title, _ := row.(*Object).Get("title"); title != wantTitles[i] {
			t.Fatalf("card %d title = %v, want %s", i, title, wantTitles[i])
		}
	}

	if got, want := kanbanSeeds(t, second.HTML), kanbanSeeds(t, src); got != want {
		t.Fatal("api-seeds block changed")
	}
}

func TestKanbanAddChecklistToCardWithNone(t *testing.T) {
	src := kanbanSource(t)
	data := strictRowsRead(t, src)
	lists, _ := data.Get("lists")
	var list *Object
	for _, v := range lists.([]Value) {
		l := v.(*Object)
		if id, _ := l.Get("id"); id == "l-ideas" {
			list = l
			break
		}
	}
	if list == nil {
		list = lists.([]Value)[0].(*Object)
	}
	listID, _ := list.Get("id")
	cards, _ := list.Get("cards")
	card := cards.([]Value)[0].(*Object)
	if existing, _ := card.Get("checklists"); existing != nil {
		if rows, ok := existing.([]Value); !ok || len(rows) > 0 {
			t.Fatalf("first card already has checklists: %v", existing)
		}
	}

	item := NewObject()
	item.Set("id", "ci-1")
	item.Set("text", "Passport")
	item.Set("done", "")
	item.Set("member", "")
	checklist := NewObject()
	checklist.Set("id", "cl-1")
	checklist.Set("name", "Packing")
	checklist.Set("items", []Value{item})
	card.Set("checklists", []Value{checklist})

	result, err := WriteDocumentWith(src, data, "api", WriteOptions{StrictRows: true})
	if err != nil {
		t.Fatal(err)
	}

	out := strictRowsRead(t, result.HTML)
	outLists, _ := out.Get("lists")
	var outCard *Object
	for _, v := range outLists.([]Value) {
		l := v.(*Object)
		if id, _ := l.Get("id"); id != listID {
			continue
		}
		outCards, _ := l.Get("cards")
		outCard = outCards.([]Value)[0].(*Object)
	}
	if outCard == nil {
		t.Fatal("list missing after write")
	}
	checklists, _ := outCard.Get("checklists")
	rows := checklists.([]Value)
	if len(rows) != 1 {
		t.Fatalf("checklists = %d, want 1", len(rows))
	}
	cl := rows[0].(*Object)
	if id, _ := cl.Get("id"); id != "cl-1" {
		t.Fatalf("checklist id = %v, want cl-1", id)
	}
	if name, _ := cl.Get("name"); name != "Packing" {
		t.Fatalf("checklist name = %v, want Packing", name)
	}
	gotItems, _ := cl.Get("items")
	items := gotItems.([]Value)
	if len(items) != 1 {
		t.Fatalf("items = %d, want 1", len(items))
	}
	if id, _ := items[0].(*Object).Get("id"); id != "ci-1" {
		t.Fatalf("item id = %v, want ci-1", id)
	}
	if text, _ := items[0].(*Object).Get("text"); text != "Passport" {
		t.Fatalf("item text = %v, want Passport", text)
	}
}
