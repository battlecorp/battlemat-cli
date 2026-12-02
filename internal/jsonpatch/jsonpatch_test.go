package jsonpatch

import (
	"encoding/json"
	"testing"
)

func decode(t *testing.T, text string) any {
	t.Helper()
	var out any
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatalf("bad JSON in the test: %v", err)
	}
	return out
}

func encode(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestPointers(t *testing.T) {
	if got := Pointer("tokensById", "a/b", "m~n"); got != "/tokensById/a~1b/m~0n" {
		t.Errorf("Pointer escaped wrongly: %s", got)
	}
	parts, err := Split("/tokensById/a~1b/m~0n")
	if err != nil || len(parts) != 3 || parts[1] != "a/b" || parts[2] != "m~n" {
		t.Errorf("Split: %v %v", parts, err)
	}
	if _, err := Split("tokensById"); err == nil {
		t.Error("a pointer without its leading / was accepted")
	}
	doc := decode(t, `{"a": {"b": [10, 20, {"c": null}]}}`)
	for pointer, want := range map[string]string{"": `{"a":{"b":[10,20,{"c":null}]}}`, "/a/b/1": "20", "/a/b/2/c": "null"} {
		got, err := Get(doc, pointer)
		if err != nil || encode(t, got) != want {
			t.Errorf("Get(%q) = %s, %v; want %s", pointer, encode(t, got), err, want)
		}
	}
	for _, pointer := range []string{"/a/x", "/a/b/3", "/a/b/-", "/a/b/01", "/a/b/1/c"} {
		if Has(doc, pointer) {
			t.Errorf("Has(%q) is true", pointer)
		}
	}
}

func TestApply(t *testing.T) {
	cases := []struct {
		name, doc, patch, want string
	}{
		{"add a member", `{"a": 1}`, `[{"op":"add","path":"/b","value":2}]`, `{"a":1,"b":2}`},
		{"add replaces a member", `{"a": 1}`, `[{"op":"add","path":"/a","value":null}]`, `{"a":null}`},
		{"add inserts in a list", `[1, 3]`, `[{"op":"add","path":"/1","value":2}]`, `[1,2,3]`},
		{"add appends with -", `[1]`, `[{"op":"add","path":"/-","value":2}]`, `[1,2]`},
		{"replace in a list", `[1, 2]`, `[{"op":"replace","path":"/0","value":9}]`, `[9,2]`},
		{"remove", `{"a": [1, 2, 3], "b": 1}`, `[{"op":"remove","path":"/a/1"},{"op":"remove","path":"/b"}]`, `{"a":[1,3]}`},
		{"move", `{"a": {"x": 1}, "b": {}}`, `[{"op":"move","from":"/a/x","path":"/b/y"}]`, `{"a":{},"b":{"y":1}}`},
		{"copy", `{"a": [1]}`, `[{"op":"copy","from":"/a","path":"/b"}]`, `{"a":[1],"b":[1]}`},
		{"test passes", `{"a": 3}`, `[{"op":"test","path":"/a","value":3.0},{"op":"replace","path":"/a","value":4}]`, `{"a":4}`},
	}
	for _, c := range cases {
		var patch []Op
		if err := json.Unmarshal([]byte(c.patch), &patch); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		original := decode(t, c.doc)
		got, err := Apply(original, patch)
		if err != nil || encode(t, got) != c.want {
			t.Errorf("%s: got %s, %v; want %s", c.name, encode(t, got), err, c.want)
		}
		if encode(t, original) != encode(t, decode(t, c.doc)) {
			t.Errorf("%s: Apply changed the document it was given", c.name)
		}
	}
	for name, patch := range map[string]string{
		"replace of nothing": `[{"op":"replace","path":"/x","value":1}]`,
		"remove of nothing":  `[{"op":"remove","path":"/x"}]`,
		"failed test":        `[{"op":"test","path":"/a","value":2}]`,
		"unknown operation":  `[{"op":"flip","path":"/a"}]`,
		"into a number":      `[{"op":"add","path":"/a/b","value":1}]`,
	} {
		var ops []Op
		json.Unmarshal([]byte(patch), &ops)
		if _, err := Apply(decode(t, `{"a": 1}`), ops); err == nil {
			t.Errorf("%s was applied", name)
		}
	}
}

func TestOperationsKeepANullValue(t *testing.T) {
	if got := encode(t, []Op{Add("/a", nil), Remove("/b"), Replace("/c", false)}); got !=
		`[{"op":"add","path":"/a","value":null},{"op":"remove","path":"/b"},{"op":"replace","path":"/c","value":false}]` {
		t.Errorf("operations are written as %s", got)
	}
}

// TestDiffTurnsOneIntoTheOther checks Diff the only way that matters:
// applying its patch to the first document gives the second.
func TestDiffTurnsOneIntoTheOther(t *testing.T) {
	cases := []struct {
		name, from, to string
		// ops is how many operations are expected, to hold Diff to small
		// patches; -1 does not check.
		ops int
	}{
		{"nothing", `{"a": [1, {"b": 2}]}`, `{"a": [1, {"b": 2.0}]}`, 0},
		{"a moved token", `{"tokensById": {"t": {"x": 1, "y": 2, "name": "G"}}}`, `{"tokensById": {"t": {"x": 5, "y": 2, "name": "G"}}}`, 1},
		{"a member added and one removed", `{"a": 1, "b": 2}`, `{"a": 1, "c": {"d": []}}`, 2},
		{"a list that grew", `{"order": ["a"]}`, `{"order": ["a", "b", "c"]}`, 2},
		{"a list that lost elements", `{"order": ["a", "b", "c", "d"]}`, `{"order": ["a", "c"]}`, 2},
		{"a list reordered", `{"order": ["a", "b", "c"]}`, `{"order": ["c", "a", "b"]}`, 1},
		{"a list emptied", `{"order": ["a", "b"]}`, `{"order": []}`, 2},
		{"a value that changed kind", `{"a": {"b": 1}}`, `{"a": [1]}`, 1},
		{"keys that need escaping", `{"a/b": {"m~n": 1}}`, `{"a/b": {"m~n": 2}}`, 1},
		{"null and absent differ", `{"a": null}`, `{}`, 1},
		{"deep", `{"a": {"b": {"c": [1, 2, {"d": true}]}}}`, `{"a": {"b": {"c": [1, 2, {"d": false}], "e": 1}}}`, 2},
	}
	for _, c := range cases {
		from, to := decode(t, c.from), decode(t, c.to)
		ops := Diff(from, to)
		if c.ops >= 0 && len(ops) != c.ops {
			t.Errorf("%s: %d operations, want %d: %s", c.name, len(ops), c.ops, encode(t, ops))
		}
		got, err := Apply(from, ops)
		if err != nil {
			t.Errorf("%s: the patch does not apply: %v (%s)", c.name, err, encode(t, ops))
			continue
		}
		if !Equal(got, to) {
			t.Errorf("%s: the patch gives %s, want %s", c.name, encode(t, got), encode(t, to))
		}
	}
}

func TestEqualComparesNumbersByValue(t *testing.T) {
	if !Equal(decode(t, `{"a": [1, 2.50]}`), map[string]any{"a": []any{1, 2.5}}) {
		t.Error("1 and 1.0 differ")
	}
	if Equal(decode(t, `[1, "1"]`), decode(t, `[1, 1]`)) {
		t.Error("a number equals its text")
	}
}
