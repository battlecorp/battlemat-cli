// Package jsonpatch is JSON Pointer (RFC 6901) and JSON Patch (RFC 6902)
// over decoded JSON: reading and writing a value at a pointer, applying a
// patch, and working out the patch that turns one document into another.
//
// The server applies the patches the CLI sends and is the authority on
// them. The CLI applies patches itself only to show what one would do.
package jsonpatch

import (
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strconv"
	"strings"
)

// Op is one operation of a patch.
type Op struct {
	Op    string `json:"op"`
	Path  string `json:"path"`
	From  string `json:"from,omitempty"`
	Value any    `json:"value,omitempty"`

	// hasValue tells a value of null from no value at all.
	hasValue bool
}

// Add, Replace, Remove and Test make operations.

func Add(path string, value any) Op { return Op{Op: "add", Path: path, Value: value, hasValue: true} }
func Replace(path string, value any) Op {
	return Op{Op: "replace", Path: path, Value: value, hasValue: true}
}
func Remove(path string) Op          { return Op{Op: "remove", Path: path} }
func Test(path string, value any) Op { return Op{Op: "test", Path: path, Value: value, hasValue: true} }

// MarshalJSON writes "value" for the operations that have one, null
// included, and leaves it out of the others.
func (o Op) MarshalJSON() ([]byte, error) {
	out := map[string]any{"op": o.Op, "path": o.Path}
	if o.From != "" || o.Op == "move" || o.Op == "copy" {
		out["from"] = o.From
	}
	if o.hasValue || o.Value != nil || o.Op == "add" || o.Op == "replace" || o.Op == "test" {
		out["value"] = o.Value
	}
	return json.Marshal(out)
}

// UnmarshalJSON reads an operation, noting whether it has a value.
func (o *Op) UnmarshalJSON(data []byte) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*o = Op{}
	for key, target := range map[string]*string{"op": &o.Op, "path": &o.Path, "from": &o.From} {
		if value, ok := raw[key]; ok {
			if err := json.Unmarshal(value, target); err != nil {
				return fmt.Errorf("%q must be a string", key)
			}
		}
	}
	if value, ok := raw["value"]; ok {
		o.hasValue = true
		if err := json.Unmarshal(value, &o.Value); err != nil {
			return err
		}
	}
	return nil
}

// Escape writes a key as one segment of a pointer.
func Escape(key string) string {
	return strings.NewReplacer("~", "~0", "/", "~1").Replace(key)
}

// Pointer joins keys into a pointer: Pointer("tokensById", "a/b") is
// "/tokensById/a~1b".
func Pointer(keys ...string) string {
	var b strings.Builder
	for _, key := range keys {
		b.WriteString("/" + Escape(key))
	}
	return b.String()
}

// Split is a pointer's segments, unescaped. The empty pointer is the whole
// document and has none.
func Split(pointer string) ([]string, error) {
	if pointer == "" {
		return nil, nil
	}
	if !strings.HasPrefix(pointer, "/") {
		return nil, fmt.Errorf("pointer %q must start with /", pointer)
	}
	parts := strings.Split(pointer[1:], "/")
	for i, part := range parts {
		parts[i] = strings.NewReplacer("~1", "/", "~0", "~").Replace(part)
	}
	return parts, nil
}

// Get is the value at a pointer.
func Get(doc any, pointer string) (any, error) {
	parts, err := Split(pointer)
	if err != nil {
		return nil, err
	}
	current := doc
	for i, part := range parts {
		switch node := current.(type) {
		case map[string]any:
			value, ok := node[part]
			if !ok {
				return nil, fmt.Errorf("nothing at %s", Pointer(parts[:i+1]...))
			}
			current = value
		case []any:
			index, err := arrayIndex(part, len(node), false)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", Pointer(parts[:i+1]...), err)
			}
			current = node[index]
		default:
			return nil, fmt.Errorf("nothing at %s: %s is not an object or a list", Pointer(parts[:i+1]...), Pointer(parts[:i]...))
		}
	}
	return current, nil
}

// Has says whether there is a value at a pointer.
func Has(doc any, pointer string) bool {
	_, err := Get(doc, pointer)
	return err == nil
}

func arrayIndex(part string, length int, forAdd bool) (int, error) {
	if part == "-" {
		if forAdd {
			return length, nil
		}
		return 0, fmt.Errorf("- is past the end of the list")
	}
	if part == "" || (len(part) > 1 && part[0] == '0') || strings.TrimLeft(part, "0123456789") != "" {
		return 0, fmt.Errorf("%q is not a list index", part)
	}
	index, err := strconv.Atoi(part)
	if err != nil {
		return 0, fmt.Errorf("%q is not a list index", part)
	}
	limit := length
	if forAdd {
		limit = length + 1
	}
	if index >= limit {
		return 0, fmt.Errorf("index %d is past the end of the list", index)
	}
	return index, nil
}

// Apply applies a patch to a copy of a document and answers the result.
func Apply(doc any, patch []Op) (any, error) {
	doc = Clone(doc)
	for i, op := range patch {
		var err error
		doc, err = applyOne(doc, op)
		if err != nil {
			return nil, fmt.Errorf("operation %d (%s %s): %w", i, op.Op, op.Path, err)
		}
	}
	return doc, nil
}

func applyOne(doc any, op Op) (any, error) {
	switch op.Op {
	case "add":
		return set(doc, op.Path, op.Value, true)
	case "replace":
		if !Has(doc, op.Path) {
			return nil, fmt.Errorf("nothing to replace")
		}
		return set(doc, op.Path, op.Value, false)
	case "remove":
		return remove(doc, op.Path)
	case "move":
		value, err := Get(doc, op.From)
		if err != nil {
			return nil, err
		}
		if doc, err = remove(doc, op.From); err != nil {
			return nil, err
		}
		return set(doc, op.Path, value, true)
	case "copy":
		value, err := Get(doc, op.From)
		if err != nil {
			return nil, err
		}
		return set(doc, op.Path, Clone(value), true)
	case "test":
		value, err := Get(doc, op.Path)
		if err != nil {
			return nil, err
		}
		if !Equal(value, op.Value) {
			return nil, fmt.Errorf("the value there is not the one tested for")
		}
		return doc, nil
	}
	return nil, fmt.Errorf("unknown operation %q", op.Op)
}

// set writes a value at a pointer. In a list, insert adds before the index
// and otherwise the element there is replaced.
func set(doc any, pointer string, value any, insert bool) (any, error) {
	parts, err := Split(pointer)
	if err != nil {
		return nil, err
	}
	if len(parts) == 0 {
		return value, nil
	}
	return setIn(doc, parts, value, insert)
}

func setIn(node any, parts []string, value any, insert bool) (any, error) {
	key := parts[0]
	switch container := node.(type) {
	case map[string]any:
		if len(parts) == 1 {
			container[key] = value
			return container, nil
		}
		child, ok := container[key]
		if !ok {
			return nil, fmt.Errorf("nothing at %q to write into", key)
		}
		updated, err := setIn(child, parts[1:], value, insert)
		if err != nil {
			return nil, err
		}
		container[key] = updated
		return container, nil
	case []any:
		if len(parts) == 1 {
			index, err := arrayIndex(key, len(container), insert)
			if err != nil {
				return nil, err
			}
			if !insert {
				container[index] = value
				return container, nil
			}
			container = append(container, nil)
			copy(container[index+1:], container[index:])
			container[index] = value
			return container, nil
		}
		index, err := arrayIndex(key, len(container), false)
		if err != nil {
			return nil, err
		}
		updated, err := setIn(container[index], parts[1:], value, insert)
		if err != nil {
			return nil, err
		}
		container[index] = updated
		return container, nil
	}
	return nil, fmt.Errorf("cannot write %q into a value that is not an object or a list", key)
}

func remove(doc any, pointer string) (any, error) {
	parts, err := Split(pointer)
	if err != nil {
		return nil, err
	}
	if len(parts) == 0 {
		return nil, fmt.Errorf("the whole document cannot be removed")
	}
	return removeIn(doc, parts)
}

func removeIn(node any, parts []string) (any, error) {
	key := parts[0]
	switch container := node.(type) {
	case map[string]any:
		child, ok := container[key]
		if !ok {
			return nil, fmt.Errorf("nothing at %q to remove", key)
		}
		if len(parts) == 1 {
			delete(container, key)
			return container, nil
		}
		updated, err := removeIn(child, parts[1:])
		if err != nil {
			return nil, err
		}
		container[key] = updated
		return container, nil
	case []any:
		index, err := arrayIndex(key, len(container), false)
		if err != nil {
			return nil, err
		}
		if len(parts) == 1 {
			return append(container[:index:index], container[index+1:]...), nil
		}
		updated, err := removeIn(container[index], parts[1:])
		if err != nil {
			return nil, err
		}
		container[index] = updated
		return container, nil
	}
	return nil, fmt.Errorf("nothing at %q to remove", key)
}

// Clone is a deep copy of decoded JSON.
func Clone(value any) any {
	switch v := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, item := range v {
			out[key] = Clone(item)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = Clone(item)
		}
		return out
	}
	return value
}

// Equal says whether two decoded JSON values are the same. Numbers are
// compared by value, so 3 and 3.0 are equal.
func Equal(a, b any) bool {
	if an, ok := number(a); ok {
		bn, ok := number(b)
		return ok && an == bn
	}
	switch av := a.(type) {
	case map[string]any:
		bv, ok := b.(map[string]any)
		if !ok || len(av) != len(bv) {
			return false
		}
		for key, item := range av {
			other, ok := bv[key]
			if !ok || !Equal(item, other) {
				return false
			}
		}
		return true
	case []any:
		bv, ok := b.([]any)
		if !ok || len(av) != len(bv) {
			return false
		}
		for i := range av {
			if !Equal(av[i], bv[i]) {
				return false
			}
		}
		return true
	}
	return reflect.DeepEqual(a, b)
}

func number(value any) (float64, bool) {
	switch n := value.(type) {
	case float64:
		return n, true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	}
	return 0, false
}

// Diff is a patch that turns one document into another. Objects are
// compared member by member. A list that only grew at its end, or only
// lost elements, is patched element by element; any other change to a list
// replaces it whole, which is always right and seldom large for the lists
// a mat's state holds (orders of ids).
func Diff(from, to any) []Op {
	var ops []Op
	diff(&ops, nil, from, to)
	return ops
}

func diff(ops *[]Op, path []string, from, to any) {
	if Equal(from, to) {
		return
	}
	pointer := Pointer(path...)
	switch fromValue := from.(type) {
	case map[string]any:
		toValue, ok := to.(map[string]any)
		if !ok {
			break
		}
		keys := make([]string, 0, len(fromValue)+len(toValue))
		for key := range fromValue {
			keys = append(keys, key)
		}
		for key := range toValue {
			if _, ok := fromValue[key]; !ok {
				keys = append(keys, key)
			}
		}
		sort.Strings(keys)
		for _, key := range keys {
			child := append(path[:len(path):len(path)], key)
			before, had := fromValue[key]
			after, has := toValue[key]
			switch {
			case had && !has:
				*ops = append(*ops, Remove(Pointer(child...)))
			case !had && has:
				*ops = append(*ops, Add(Pointer(child...), after))
			default:
				diff(ops, child, before, after)
			}
		}
		return
	case []any:
		toValue, ok := to.([]any)
		if !ok {
			break
		}
		if listOps, ok := diffList(path, fromValue, toValue); ok {
			*ops = append(*ops, listOps...)
			return
		}
	}
	if len(path) == 0 {
		// The whole document changed its kind: there is no pointer for
		// that but the empty one.
		*ops = append(*ops, Replace("", to))
		return
	}
	*ops = append(*ops, Replace(pointer, to))
}

// diffList patches a list that grew at its end or lost some elements.
func diffList(path []string, from, to []any) ([]Op, bool) {
	if len(to) > len(from) {
		for i := range from {
			if !Equal(from[i], to[i]) {
				return nil, false
			}
		}
		var ops []Op
		for _, item := range to[len(from):] {
			ops = append(ops, Add(Pointer(append(path[:len(path):len(path)], "-")...), item))
		}
		return ops, true
	}
	if len(to) < len(from) {
		// Is "to" what is left of "from" with some elements taken out?
		var removed []int
		j := 0
		for i := range from {
			if j < len(to) && Equal(from[i], to[j]) {
				j++
				continue
			}
			removed = append(removed, i)
		}
		if j != len(to) {
			return nil, false
		}
		var ops []Op
		for k := len(removed) - 1; k >= 0; k-- {
			ops = append(ops, Remove(Pointer(append(path[:len(path):len(path)], strconv.Itoa(removed[k]))...)))
		}
		return ops, true
	}
	return nil, false
}
