package app

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/battlecorp/battlemat-cli/internal/api"
	"github.com/battlecorp/battlemat-cli/internal/cli"
	"github.com/battlecorp/battlemat-cli/internal/fail"
)

// The MCP mode serves the command table to an agent as tools, over stdio
// (the Model Context Protocol: JSON-RPC 2.0, one message to a line). A
// tool is a command: its arguments and flags are the tool's input, and
// what the command prints is the tool's result.

// notTools are commands that make no sense as a tool: they are about the
// terminal, or would hand the agent the token itself.
var notTools = map[string]bool{
	"auth token": true, "auth logout": true, "auth use": true, "auth profiles": true,
	"context set": true, "context clear": true, "completion": true, "help": true, "mcp": true,
}

const mcpProtocolVersion = "2025-06-18"

func mcpCommands() []*cli.Command {
	return []*cli.Command{{
		Path: words("mcp"), Summary: "Serve the commands to an agent as tools, over stdio (the Model Context Protocol)",
		Help: `Each command is a tool, named for its words joined with "_" (mat_token_move),
taking the command's arguments and flags. The server uses the token and the
defaults this process has: BATTLEMAT_TOKEN, BATTLEMAT_URL, BATTLEMAT_GAME and
BATTLEMAT_MAT, or a stored profile.

There are many commands. --groups offers only some of them, by their first
word: --groups game,mat,pin,roll is enough to run a table.

A tool that reads a file reads it as you, from this machine: offer the file
tools (game import, mat token add --file, api --data @file) only to an agent
you would let read your files.`,
		Flags: []cli.Flag{{Name: "groups", Kind: cli.List, Value: "<words>",
			Usage: "Only offer the commands that start with these words"}},
		Examples:    []string{"battlemat mcp", "battlemat mcp --groups game,mat,pin,roll,asset"},
		Interactive: true,
		Handler:     handler(serveMCP),
	}}
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// toolName is a command's name as a tool.
func toolName(cmd *cli.Command) string { return strings.Join(cmd.Path, "_") }

// inputName is a flag's or an argument's name as a tool's input.
func inputName(name string) string { return strings.ReplaceAll(name, "-", "_") }

// tools are the commands offered as tools, by tool name.
func (c *Ctx) tools() map[string]*cli.Command {
	groups := map[string]bool{}
	for _, word := range c.Inv.List("groups") {
		groups[word] = true
	}
	out := map[string]*cli.Command{}
	for _, cmd := range c.Table_().Commands {
		if cmd.Hidden || cmd.Interactive || cmd.Handler == nil || notTools[cmd.Name()] {
			continue
		}
		if len(groups) > 0 && !groups[cmd.Path[0]] {
			continue
		}
		out[toolName(cmd)] = cmd
	}
	return out
}

// toolSchema is a command's arguments and flags as a JSON Schema.
func toolSchema(cmd *cli.Command) map[string]any {
	properties := map[string]any{}
	required := []string{}
	for _, arg := range cmd.Args {
		property := map[string]any{"type": "string", "description": arg.Usage}
		if arg.Variadic {
			property = map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": arg.Usage}
		}
		properties[inputName(arg.Name)] = property
		if !arg.Optional {
			required = append(required, inputName(arg.Name))
		}
	}
	for _, flag := range cmd.Flags {
		if flag.Hidden {
			continue
		}
		property := map[string]any{"description": flag.Usage}
		switch flag.Kind {
		case cli.Bool:
			property["type"] = "boolean"
		case cli.Int:
			property["type"] = "integer"
		case cli.Float:
			property["type"] = "number"
		case cli.List:
			property["type"] = "array"
			property["items"] = map[string]any{"type": "string"}
		default:
			property["type"] = "string"
			if len(flag.Enum) > 0 {
				property["enum"] = flag.Enum
			}
		}
		name := inputName(flag.Name)
		if _, taken := properties[name]; taken {
			continue // an argument of the same name says it already
		}
		properties[name] = property
	}
	properties["stdin"] = map[string]any{"type": "string",
		"description": "Text for the command to read as its standard input, where it reads a file given as -"}
	if cmd.Destructive {
		properties["yes"] = map[string]any{"type": "boolean", "description": "Must be true: this cannot be undone"}
		required = append(required, "yes")
	}
	return map[string]any{"type": "object", "properties": properties, "required": required, "additionalProperties": false}
}

func serveMCP(c *Ctx) error {
	tools := c.tools()
	reader := bufio.NewReaderSize(c.Stdin, 1<<20)
	reply := func(id json.RawMessage, result any, failure *rpcError) {
		if len(id) == 0 {
			return // a notification is not answered
		}
		message := map[string]any{"jsonrpc": "2.0", "id": id}
		if failure != nil {
			message["error"] = failure
		} else {
			message["result"] = result
		}
		encoded, _ := api.Marshal(message)
		c.Stdout.Write(append(encoded, '\n'))
	}
	for {
		line, err := reader.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			var request rpcRequest
			if jsonErr := json.Unmarshal(line, &request); jsonErr != nil {
				reply(json.RawMessage("null"), nil, &rpcError{Code: -32700, Message: "not valid JSON"})
			} else {
				result, failure := c.handleMCP(tools, request)
				reply(request.ID, result, failure)
			}
		}
		if err != nil || c.Err() != nil {
			return nil // the client closed the stream: the session is over
		}
	}
}

func (c *Ctx) handleMCP(tools map[string]*cli.Command, request rpcRequest) (any, *rpcError) {
	switch request.Method {
	case "initialize":
		var params struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		json.Unmarshal(request.Params, &params)
		version := mcpProtocolVersion
		if params.ProtocolVersion != "" && params.ProtocolVersion < version {
			version = params.ProtocolVersion
		}
		return map[string]any{
			"protocolVersion": version,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "battlemat", "version": c.Version},
			"instructions": "Battlemat is a virtual tabletop. Each tool is a command of the battlemat CLI; the `skill` tool prints the guide to them. " +
				"Games and mats are named by id, or as name:<their name>; a mat left out is the game's active mat.",
		}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		names := make([]string, 0, len(tools))
		for name := range tools {
			names = append(names, name)
		}
		sort.Strings(names)
		list := make([]any, 0, len(names))
		for _, name := range names {
			cmd := tools[name]
			description := cmd.Summary + "."
			if cmd.Help != "" {
				description += "\n\n" + strings.TrimSpace(cmd.Help)
			}
			list = append(list, map[string]any{"name": name, "description": description, "inputSchema": toolSchema(cmd)})
		}
		return map[string]any{"tools": list}, nil
	case "tools/call":
		var params struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(request.Params, &params); err != nil {
			return nil, &rpcError{Code: -32602, Message: "the call's parameters cannot be read"}
		}
		cmd, ok := tools[params.Name]
		if !ok {
			return nil, &rpcError{Code: -32602, Message: fmt.Sprintf("there is no tool %q", params.Name)}
		}
		text, failed := c.callTool(cmd, params.Arguments)
		return map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}, "isError": failed}, nil
	}
	if strings.HasPrefix(request.Method, "notifications/") {
		return nil, nil
	}
	return nil, &rpcError{Code: -32601, Message: fmt.Sprintf("the method %q is not one this server has", request.Method)}
}

// callTool runs a command with a tool call's arguments, and answers what
// it printed: its result, or its error.
func (c *Ctx) callTool(cmd *cli.Command, arguments map[string]any) (string, bool) {
	inv := cli.NewInvocation(cmd)
	global := c.Global.Clone()
	global.Set("json", "true")
	global.Set("quiet", "true")
	stdin := ""

	known := map[string]func(value any) error{}
	for _, arg := range cmd.Args {
		arg := arg
		known[inputName(arg.Name)] = func(value any) error {
			values, err := inputValues(value, arg.Variadic)
			if err != nil {
				return fmt.Errorf("%s: %v", inputName(arg.Name), err)
			}
			inv.SetArg(arg.Name, values...)
			return nil
		}
	}
	for _, flag := range cmd.Flags {
		flag := flag
		name := inputName(flag.Name)
		if _, taken := known[name]; taken {
			continue
		}
		known[name] = func(value any) error {
			if flag.Kind == cli.Bool {
				enabled, ok := value.(bool)
				if !ok {
					return fmt.Errorf("%s must be true or false", name)
				}
				if enabled {
					inv.Set(flag.Name, "true")
				}
				return nil
			}
			values, err := inputValues(value, flag.Kind == cli.List)
			if err != nil {
				return fmt.Errorf("%s: %v", name, err)
			}
			// The same checks the command line makes: a number where one
			// is wanted, one of the choices where they are fixed.
			for _, text := range values {
				if err := flag.Check(text); err != nil {
					return fmt.Errorf("%s: %v", name, err)
				}
			}
			inv.Set(flag.Name, values...)
			return nil
		}
	}
	known["stdin"] = func(value any) error {
		text, ok := value.(string)
		if !ok {
			return fmt.Errorf("stdin must be text")
		}
		stdin = text
		return nil
	}
	known["yes"] = func(value any) error {
		if value == true {
			global.Set("yes", "true")
		}
		return nil
	}

	fail_ := func(e *fail.Error) (string, bool) {
		var out bytes.Buffer
		(&App{Program: c.Program, Stderr: &out}).reportError(e, true)
		return strings.TrimSpace(out.String()), true
	}
	for name, value := range arguments {
		set, ok := known[name]
		if !ok {
			return fail_(fail.Usagef("%s takes no %q", toolName(cmd), name))
		}
		if value == nil {
			continue
		}
		if err := set(value); err != nil {
			return fail_(fail.Usagef("%v", err))
		}
	}
	for _, arg := range cmd.Args {
		if !arg.Optional && len(inv.ArgList(arg.Name)) == 0 {
			return fail_(fail.Usagef("%s needs %q", toolName(cmd), inputName(arg.Name)))
		}
	}

	var stdout bytes.Buffer
	app := *c.App
	app.Stdin, app.Stdout, app.Stderr = strings.NewReader(stdin), &stdout, &bytes.Buffer{}
	app.StdinTTY, app.StdoutTTY, app.StderrTTY = false, false, false
	call := &Ctx{Context: c.Context, App: &app, Inv: inv, Global: global}
	if err := call.run(); err != nil {
		return fail_(fail.From(err))
	}
	return strings.TrimSpace(stdout.String()), false
}

// inputValues is a tool input as the text a command line would carry.
func inputValues(value any, many bool) ([]string, error) {
	one := func(v any) (string, error) {
		switch typed := v.(type) {
		case string:
			return typed, nil
		case float64:
			return strconv.FormatFloat(typed, 'f', -1, 64), nil
		case bool:
			return strconv.FormatBool(typed), nil
		}
		encoded, err := api.Marshal(v)
		return string(encoded), err
	}
	if list, ok := value.([]any); ok && many {
		out := make([]string, 0, len(list))
		for _, item := range list {
			text, err := one(item)
			if err != nil {
				return nil, err
			}
			out = append(out, text)
		}
		return out, nil
	}
	text, err := one(value)
	if err != nil {
		return nil, err
	}
	return []string{text}, nil
}
