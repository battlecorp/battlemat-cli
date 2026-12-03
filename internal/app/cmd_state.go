package app

import (
	"encoding/json"
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/battlecorp/battlemat-cli/internal/api"
	"github.com/battlecorp/battlemat-cli/internal/cli"
	"github.com/battlecorp/battlemat-cli/internal/fail"
	"github.com/battlecorp/battlemat-cli/internal/jsonpatch"
)

// The state commands read and write a mat's state in detail: a part of it,
// one value in it, a patch, or the whole of it in an editor.

// fieldAliases are short names for the parts of a mat's state.
var fieldAliases = map[string][]string{
	"tokens": {"tokensById", "tokenOrder"}, "objects": {"objectsById", "objectOrder"}, "walls": {"wallsById", "wallOrder"},
	"lines": {"markersById", "markerOrder"}, "paint": {"paintRegionsByColor"}, "fog": {"fogRegions"},
	"grid": {"gridSize", "gridType"}, "permissions": {"matPermissions"}, "background": {"backgroundPlacement"},
}

// stateFieldsFrom reads --only: short names and the state's own field
// names, as the fields to ask the server for.
func stateFieldsFrom(names []string) ([]string, error) {
	var fields []string
	for _, name := range names {
		if expanded, ok := fieldAliases[name]; ok {
			fields = append(fields, expanded...)
			continue
		}
		known := false
		for _, field := range stateFields {
			if field == name {
				known = true
			}
		}
		if !known {
			return nil, fail.Usagef("%q is not a part of a mat's state: tokens, objects, walls, lines, paint, fog, grid, permissions, background, or a field (%s)",
				name, strings.Join(stateFields, ", "))
		}
		fields = append(fields, name)
	}
	return uniqueSorted(fields), nil
}

func stateCommands() []*cli.Command {
	onlyFlag := cli.Flag{Name: "only", Kind: cli.List, Value: "<parts>",
		Usage: "Only these parts of the state: tokens, objects, walls, lines, paint, fog, grid, permissions, background, or field names"}
	return []*cli.Command{
		{
			Path: words("mat show"), Summary: "Show a mat: all of it, a part of its state, or a summary",
			Help: `A busy mat's paint and fog run to megabytes, so ask for the part you need:
--only tokens,walls reads just those, and --summary counts what is on the mat
without reading the paint and fog at all.`,
			Args: []cli.Arg{{Name: "mat", Optional: true, Usage: "The mat, as --mat takes it"}},
			Flags: []cli.Flag{gameFlag(), matFlag(), onlyFlag,
				{Name: "state", Kind: cli.Bool, Usage: "Print only the mat's state, not its name and details"},
				{Name: "summary", Kind: cli.Bool, Usage: "Print what is on the mat in numbers"}},
			Examples: []string{"battlemat mat show --summary", "battlemat mat show --only tokens --state"},
			Routes:   []string{"GET /mats/{mat_id}"}, Scope: "read",
			Handler: handler(showMat),
		},
		{
			Path: words("mat get"), Summary: "Print the value at a JSON Pointer in a mat's state",
			Args:     []cli.Arg{{Name: "pointer", Usage: "Where in the state, such as /tokensById/abc/x"}},
			Flags:    []cli.Flag{gameFlag(), matFlag()},
			Examples: []string{"battlemat mat get /gridSize", "battlemat mat get /tokensById/abc/hitPoints"},
			Routes:   []string{"GET /mats/{mat_id}"}, Scope: "read",
			Handler: handler(func(c *Ctx) error {
				pointer := c.Inv.Arg("pointer")
				parts, err := jsonpatch.Split(pointer)
				if err != nil || len(parts) == 0 {
					return fail.Usagef("%q is not a pointer into the state: write it like /tokensById/abc/x", pointer)
				}
				client, err := c.Client()
				if err != nil {
					return err
				}
				matID, err := c.Mat()
				if err != nil {
					return err
				}
				_, state, err := fetchMat(c, client, matID, parts[:1])
				if err != nil {
					return err
				}
				value, err := jsonpatch.Get(state, pointer)
				if err != nil {
					return fail.NotFoundf("there is nothing at %s in the mat's state", pointer)
				}
				return c.Print(value)
			}),
		},
		verb("mat set", "Write a value at a JSON Pointer in a mat's state", "set",
			[]cli.Arg{{Name: "pointer", Usage: "Where in the state, such as /tokensById/abc/x"},
				{Name: "value", Usage: "The value: JSON when it is JSON, text otherwise"}}, nil,
			func(c *Ctx) (opArgs, error) {
				return opArgs{"path": c.Inv.Arg("pointer"), "value": parseValue(c.Inv.Arg("value"))}, nil
			}, "The server checks the whole state after every change and refuses one that leaves it malformed.",
			"battlemat mat set /tokensById/abc/x 11", `battlemat mat set /tokensById/abc/conditions '["poisoned"]'`),
		verb("mat unset", "Remove what is at a JSON Pointer in a mat's state", "unset",
			[]cli.Arg{{Name: "pointer", Usage: "Where in the state"}}, nil,
			func(c *Ctx) (opArgs, error) { return opArgs{"path": c.Inv.Arg("pointer")}, nil }, ""),
		{
			Path: words("mat patch"), Summary: "Send a JSON Patch (RFC 6902) to a mat's state",
			Help: `The patch is read from --file or stdin: a list of operations, or
{"patch": [...]}. It is sent as written. With --if-match it is refused when
the mat is no longer at that revision; with --retry as well, a refused patch
is sent again against the revision the mat is at now, which is right only
for a patch that does not depend on what was read.`,
			Flags: []cli.Flag{gameFlag(), matFlag(),
				{Name: "file", Short: "f", Value: "<file>", Usage: "Read the patch from a file (stdin)"},
				{Name: "if-match", Kind: cli.Int, Value: "<revision>", Usage: "Refuse the patch unless the mat is at this revision"},
				{Name: "retry", Kind: cli.Bool, Usage: "On a conflict, send the patch again against the mat as it now is"}},
			Examples: []string{`echo '[{"op":"replace","path":"/tokensById/abc/x","value":11}]' | battlemat mat patch`},
			Routes:   []string{"PATCH /mats/{mat_id}", "GET /mats/{mat_id}"}, Scope: "write",
			Handler: handler(patchMat),
		},
		{
			Path: words("mat put"), Summary: "Replace a mat's whole state with a file's",
			Help:   "The file holds the state: the mat's \"data\", or a mat with it. Everything on the mat that is not in the file is gone.",
			Flags:  []cli.Flag{gameFlag(), matFlag(), {Name: "file", Short: "f", Value: "<file>", Usage: "Read the state from a file (stdin)"}},
			Routes: []string{"PUT /mats/{mat_id}"}, Scope: "write", Destructive: true,
			Handler: handler(putMat),
		},
		{
			Path: words("mat diff"), Summary: "Show the patch that would make a mat's state what a file says, and with --apply send it",
			Help: `The file holds a state, or the parts of one: only the fields it has are
compared, so a file with just "tokensById" and "tokenOrder" leaves the rest
of the mat alone.`,
			Flags: []cli.Flag{gameFlag(), matFlag(), {Name: "file", Short: "f", Value: "<file>", Usage: "Read the state from a file (stdin)"},
				{Name: "apply", Kind: cli.Bool, Usage: "Send the patch"}},
			Routes: []string{"GET /mats/{mat_id}", "PATCH /mats/{mat_id}"}, Scope: "write",
			Handler: handler(diffMat),
		},
		{
			Path: words("mat edit"), Summary: "Open a mat's state in your editor, and send what you changed",
			Help:   "The editor is $VISUAL, or $EDITOR. --only opens a part of the state. Nothing is sent when nothing was changed.",
			Flags:  []cli.Flag{gameFlag(), matFlag(), onlyFlag},
			Routes: []string{"GET /mats/{mat_id}", "PATCH /mats/{mat_id}"}, Scope: "write", Interactive: true,
			Handler: handler(editMatInEditor),
		},
	}
}

func showMat(c *Ctx) error {
	client, err := c.Client()
	if err != nil {
		return err
	}
	matID, err := c.Mat()
	if err != nil {
		return err
	}
	if c.Inv.Bool("summary") {
		if c.Inv.Has("only") || c.Inv.Bool("state") {
			return fail.Usagef("--summary goes alone")
		}
		// Everything but the paint and the fog, which are the heavy part.
		mat, state, err := fetchMat(c, client, matID, []string{"gridSize", "gridType", "tokensById", "objectsById", "wallsById", "markersById", "matPermissions"})
		if err != nil {
			return err
		}
		count := func(key string) int { m, _ := state[key].(map[string]any); return len(m) }
		kind := text(state["gridType"])
		if kind == "" {
			kind = "square"
		}
		hidden, pins := 0, 0
		for _, raw := range object(state, "tokensById") {
			if token, _ := raw.(map[string]any); token["isHidden"] == true {
				hidden++
			}
		}
		for _, raw := range object(state, "objectsById") {
			if piece, _ := raw.(map[string]any); piece["name"] != nil {
				pins++
			}
		}
		grid, _ := state["gridSize"].(map[string]any)
		return c.Print(map[string]any{
			"id": mat["id"], "name": mat["name"], "game_id": mat["game_id"], "revision": state["revision"],
			"grid":   map[string]any{"rows": grid["rows"], "columns": grid["columns"], "type": kind},
			"tokens": count("tokensById"), "hidden_tokens": hidden, "objects": count("objectsById"), "named_objects": pins,
			"walls": count("wallsById"), "lines": count("markersById"),
			"background_asset_id": mat["background_asset_id"], "description": mat["description"],
			"permissions": state["matPermissions"],
		})
	}
	fields, err := stateFieldsFrom(c.Inv.List("only"))
	if err != nil {
		return err
	}
	mat, state, err := fetchMat(c, client, matID, fields)
	if err != nil {
		return err
	}
	if c.Inv.Bool("state") {
		return c.Print(state)
	}
	return c.Print(mat)
}

// readPatch reads a JSON Patch: a list of operations, or {"patch": [...]}.
// The operations are kept as they were written, every member of them, so
// that what is sent is what the file says. They are only looked over for
// what cannot be a patch: an operation without its "op" or its "path" is
// refused here, and never guessed at.
func readPatch(c *Ctx, source string) ([]any, error) {
	data, err := c.ReadFile(source)
	if err != nil {
		return nil, err
	}
	notAPatch := fail.Invalidf("%s is not a JSON Patch: a list of operations, or {\"patch\": [...]}", describeSource(source))
	var decoded any
	if err := json.Unmarshal(data, &decoded); err != nil {
		return nil, notAPatch
	}
	if wrapped, ok := decoded.(map[string]any); ok {
		decoded = wrapped["patch"]
	}
	ops, ok := decoded.([]any)
	if !ok {
		return nil, notAPatch
	}
	for i, raw := range ops {
		op, ok := raw.(map[string]any)
		if !ok {
			return nil, fail.Invalidf("operation %d of the patch is not an object", i)
		}
		name, _ := op["op"].(string)
		switch name {
		case "add", "remove", "replace", "move", "copy", "test":
		default:
			return nil, fail.Invalidf("operation %d of the patch has no \"op\" that is add, remove, replace, move, copy or test", i)
		}
		path, hasPath := op["path"].(string)
		if !hasPath || (path != "" && !strings.HasPrefix(path, "/")) {
			return nil, fail.Invalidf("operation %d of the patch (%s) needs a \"path\" that starts with /", i, name)
		}
		if _, hasValue := op["value"]; !hasValue && (name == "add" || name == "replace" || name == "test") {
			return nil, fail.Invalidf("operation %d of the patch (%s %s) has no \"value\"", i, name, path)
		}
		if _, hasFrom := op["from"].(string); !hasFrom && (name == "move" || name == "copy") {
			return nil, fail.Invalidf("operation %d of the patch (%s %s) has no \"from\"", i, name, path)
		}
	}
	return ops, nil
}

func fileOrStdin(c *Ctx) string {
	if c.Inv.Has("file") {
		return c.Inv.String("file")
	}
	return "-"
}

// sendPatch sends operations to a mat and answers the receipt.
func sendPatch(c *Ctx, client *api.Client, matID string, ops any, count int, revision *int) (map[string]any, error) {
	header := http.Header{"Prefer": {"return=minimal"}}
	if revision != nil {
		header.Set("If-Match", strconv.Itoa(*revision))
	}
	var answer map[string]any
	_, err := doInto(c, client, api.Request{Method: http.MethodPatch, Path: api.Path("/mats/{mat_id}", "mat_id", matID),
		Header: header, Body: map[string]any{"patch": ops}}, &answer)
	if err != nil {
		return nil, err
	}
	answer["operations"] = count
	return answer, nil
}

func patchMat(c *Ctx) error {
	client, err := c.Client()
	if err != nil {
		return err
	}
	ops, err := readPatch(c, fileOrStdin(c))
	if err != nil {
		return err
	}
	matID, err := c.Mat()
	if err != nil {
		return err
	}
	var revision *int
	if c.Inv.Has("if-match") {
		n := c.Inv.Int("if-match")
		revision = &n
	}
	for attempt := 1; ; attempt++ {
		receipt, err := sendPatch(c, client, matID, ops, len(ops), revision)
		if err == nil {
			return c.Print(receipt)
		}
		if failure := fail.From(err); failure.Kind != fail.Conflict || !c.Inv.Bool("retry") || attempt >= maxEditAttempts {
			if failure.Kind == fail.Conflict && !c.Inv.Bool("retry") {
				failure.Hint = "read the mat again and make the patch for it as it now is, or give --retry if the patch does not depend on what was read"
			}
			return err
		}
		_, state, err := fetchMat(c, client, matID, []string{"revision"})
		if err != nil {
			return err
		}
		n := int(number(state["revision"]))
		revision = &n
		c.Notef("the mat is at revision %d: sending the patch again", n)
	}
}

// readState reads a mat's state from a file: the state itself, or a mat
// with it as "data".
func readState(c *Ctx, source string) (map[string]any, error) {
	data, err := c.ReadFile(source)
	if err != nil {
		return nil, err
	}
	doc, err := loadDocument(data, source)
	if err != nil {
		return nil, err
	}
	state, ok := doc.(map[string]any)
	if !ok {
		return nil, fail.Invalidf("%s does not hold a mat's state", describeSource(source))
	}
	if inner, ok := state["data"].(map[string]any); ok {
		state = inner
	}
	return state, nil
}

func putMat(c *Ctx) error {
	client, err := c.Client()
	if err != nil {
		return err
	}
	state, err := readState(c, fileOrStdin(c))
	if err != nil {
		return err
	}
	if err := c.requireNamed("/mats/{mat_id}"); err != nil {
		return err
	}
	matID, err := c.Mat()
	if err != nil {
		return err
	}
	if err := c.Confirm("Replace the whole state of the mat " + c.nameOf(client, api.Path("/mats/{mat_id}", "mat_id", matID)) + "?"); err != nil {
		return err
	}
	var answer map[string]any
	_, err = doInto(c, client, api.Request{Method: http.MethodPut, Path: api.Path("/mats/{mat_id}", "mat_id", matID),
		Header: http.Header{"Prefer": {"return=minimal"}}, Body: map[string]any{"data": state}}, &answer)
	if err != nil {
		return err
	}
	return c.Print(answer)
}

func diffMat(c *Ctx) error {
	wanted, err := readState(c, fileOrStdin(c))
	if err != nil {
		return err
	}
	delete(wanted, "revision")
	delete(wanted, "schemaVersion")
	if len(wanted) == 0 {
		return fail.Invalidf("the file names no part of a state")
	}
	fields, err := stateFieldsFrom(sortedKeys(wanted))
	if err != nil {
		return err
	}
	matID, err := c.Mat()
	if err != nil {
		return err
	}
	// Reuse the edit machinery: the change is "make these fields the file's".
	if !c.Inv.Bool("apply") {
		c.Inv.Set("dry-run", "true")
	}
	return c.editMat(matID, edit{fields: fields, apply: func(env *editEnv) error {
		for key, value := range wanted {
			env.state[key] = jsonpatch.Clone(value)
		}
		return nil
	}})
}

func editMatInEditor(c *Ctx) error {
	if c.Edit == nil || !c.StdinTTY {
		return fail.Usagef("mat edit needs a terminal").WithHint("use `%s mat patch` or `%s mat diff --apply` from a program", c.Program, c.Program)
	}
	client, err := c.Client()
	if err != nil {
		return err
	}
	fields, err := stateFieldsFrom(c.Inv.List("only"))
	if err != nil {
		return err
	}
	matID, err := c.Mat()
	if err != nil {
		return err
	}
	_, state, err := fetchMat(c, client, matID, fields)
	if err != nil {
		return err
	}
	revision := int(number(state["revision"]))
	delete(state, "revision")
	delete(state, "schemaVersion")
	original, err := marshalIndent(state)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp("", "battlemat-mat-*.json")
	if err != nil {
		return fail.New(fail.Other, "cannot make a file to edit: %v", err)
	}
	defer os.Remove(file.Name())
	if _, err := file.Write(append(original, '\n')); err != nil {
		file.Close()
		return fail.New(fail.Other, "cannot write %s: %v", file.Name(), err)
	}
	file.Close()

	for {
		if err := c.Edit(file.Name()); err != nil {
			return fail.New(fail.Other, "the editor failed: %v", err)
		}
		edited, err := os.ReadFile(file.Name())
		if err != nil {
			return fail.New(fail.Other, "cannot read %s back: %v", file.Name(), err)
		}
		var changed map[string]any
		if err := json.Unmarshal(edited, &changed); err != nil {
			c.Notef("that is not valid JSON: %v", err)
			if err := c.Confirm("Edit it again?"); err != nil {
				return fail.New(fail.Other, "nothing was sent")
			}
			continue
		}
		ops := jsonpatch.Diff(any(state), any(changed))
		if len(ops) == 0 {
			return c.Print(map[string]any{"id": matID, "revision": revision, "changed": false})
		}
		receipt, err := sendPatch(c, client, matID, ops, len(ops), &revision)
		if err != nil {
			if failure := fail.From(err); failure.Kind == fail.Conflict {
				failure.Hint = "the mat changed while you were editing: run the command again and redo the change"
			}
			return err
		}
		return c.Print(receipt)
	}
}
