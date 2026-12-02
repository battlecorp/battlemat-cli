package app

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/battlecorp/battlemat-cli/internal/fail"
)

// loadDocument reads a document a person or a program wrote: JSON, or YAML
// when the file's name or its text says so. What it answers is as decoded
// JSON is: objects with text keys, and numbers as float64.
func loadDocument(data []byte, name string) (any, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, fail.Invalidf("%s is empty", describeSource(name))
	}
	ext := strings.ToLower(filepath.Ext(name))
	looksJSON := trimmed[0] == '{' || trimmed[0] == '['
	if ext == ".json" || (ext != ".yaml" && ext != ".yml" && looksJSON) {
		var out any
		if err := json.Unmarshal(trimmed, &out); err != nil {
			return nil, fail.Invalidf("%s is not valid JSON: %v", describeSource(name), err)
		}
		return out, nil
	}
	var node yaml.Node
	if err := yaml.Unmarshal(data, &node); err != nil {
		return nil, fail.Invalidf("%s is not valid YAML: %v", describeSource(name), err)
	}
	keepDatesAsText(&node)
	var out any
	if err := node.Decode(&out); err != nil {
		return nil, fail.Invalidf("%s is not valid YAML: %v", describeSource(name), err)
	}
	return plain(out), nil
}

// keepDatesAsText keeps what YAML would read as a date (a name such as
// 2024-01-02, written without quotes) as the text it was written as. JSON
// has no dates, and nothing in a document is one.
func keepDatesAsText(node *yaml.Node) {
	if node.Kind == yaml.ScalarNode && node.ShortTag() == "!!timestamp" {
		node.Tag = "!!str"
	}
	for _, child := range node.Content {
		keepDatesAsText(child)
	}
}

func describeSource(name string) string {
	if name == "" || name == "-" {
		return "the input"
	}
	return name
}

// plain turns what the YAML decoder answers into what the JSON decoder
// would have: every number a float64, every object keyed by text.
func plain(value any) any {
	switch v := value.(type) {
	case map[string]any:
		for key, item := range v {
			v[key] = plain(item)
		}
		return v
	case map[any]any:
		out := make(map[string]any, len(v))
		for key, item := range v {
			out[text(plain(key))] = plain(item)
		}
		return out
	case []any:
		for i, item := range v {
			v[i] = plain(item)
		}
		return v
	case int:
		return float64(v)
	case int64:
		return float64(v)
	case uint64:
		return float64(v)
	}
	return value
}

// loadList reads a list of objects: a JSON or YAML list, an object holding
// one under a key, a single object, or one JSON object to a line.
func loadList(data []byte, name, key string) ([]map[string]any, error) {
	var items []any
	doc, err := loadDocument(data, name)
	if err != nil {
		// One object to a line?
		lines, lineErr := loadLines(data)
		if lineErr != nil {
			return nil, err
		}
		items = lines
	} else {
		switch v := doc.(type) {
		case []any:
			items = v
		case map[string]any:
			if list, ok := v[key].([]any); ok && key != "" {
				items = list
			} else {
				items = []any{v}
			}
		default:
			return nil, fail.Invalidf("%s must hold an object or a list of them", describeSource(name))
		}
	}
	out := make([]map[string]any, 0, len(items))
	for i, item := range items {
		object, ok := item.(map[string]any)
		if !ok {
			return nil, fail.Invalidf("entry %d of %s is not an object", i+1, describeSource(name))
		}
		out = append(out, object)
	}
	return out, nil
}

func loadLines(data []byte) ([]any, error) {
	var out []any
	decoder := json.NewDecoder(bytes.NewReader(data))
	for decoder.More() {
		var item any
		if err := decoder.Decode(&item); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, nil
}

// jsonText is a value as JSON, for an error message.
func jsonText(value any) (string, error) {
	encoded, err := json.Marshal(value)
	return string(encoded), err
}

// parseValue reads a value written on the command line: JSON when it is
// JSON (a number, true, null, a list, quoted text), and text otherwise.
func parseValue(raw string) any {
	var out any
	if err := json.Unmarshal([]byte(raw), &out); err == nil {
		return out
	}
	return raw
}

// parseAssignments reads name=value pairs.
func parseAssignments(pairs []string) (map[string]any, error) {
	out := map[string]any{}
	for _, pair := range pairs {
		name, value, ok := strings.Cut(pair, "=")
		if !ok || name == "" {
			return nil, fail.Usagef("%q is not name=value", pair)
		}
		out[name] = parseValue(value)
	}
	return out, nil
}
