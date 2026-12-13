package dataapi

import "strings"

// blankFor is hyper-html-api's blankFor: the value that empties what a rule reads. ok is false for
// a codec rule, which a blank leaves out. nil (null) empties text and removes an attribute.
func blankFor(rule Value) (Value, bool) {
	switch r := rule.(type) {
	case string:
		if _, _, isCodec, _ := codecOf(r); isCodec {
			return nil, false
		}
		if strings.HasSuffix(r, "[]") {
			return []Value{}, true
		}
		return nil, true
	case []Value:
		return []Value{}, true
	case *Object:
		out := NewObject()
		for _, key := range r.Keys() {
			sub, _ := r.Get(key)
			if v, ok := blankFor(sub); ok {
				out.Set(key, v)
			}
		}
		return out, true
	}
	return nil, true
}

// fillBlank is hyper-html-api's fill: start's own fields over the blank, recursively.
func fillBlank(rule, blank, start Value) Value {
	switch r := rule.(type) {
	case []Value:
		items, isList := start.([]Value)
		if len(r) < 2 || !isList {
			return start
		}
		shape, isObject := r[1].(*Object)
		if !isObject {
			return start
		}
		itemBlank, _ := blankFor(shape)
		out := make([]Value, len(items))
		for i, item := range items {
			if _, plain := item.(*Object); plain {
				out[i] = fillBlank(shape, itemBlank, item)
			} else {
				out[i] = item
			}
		}
		return out
	case *Object:
		s, isObject := start.(*Object)
		if !isObject {
			return start
		}
		b, _ := blank.(*Object)
		out := NewObject()
		if b != nil {
			for _, key := range b.Keys() {
				v, _ := b.Get(key)
				out.Set(key, v)
			}
		}
		for _, key := range r.Keys() {
			v, has := s.Get(key)
			if !has {
				continue
			}
			sub, _ := r.Get(key)
			var bk Value
			if b != nil {
				bk, _ = b.Get(key)
			}
			out.Set(key, fillBlank(sub, bk, v))
		}
		return out
	}
	return start
}

// blankItem is hyper-html-api's blankItem: a new row with every field the row omits emptied.
func blankItem(shape, item Value) Value {
	blank, _ := blankFor(shape)
	return fillBlank(shape, blank, item)
}
