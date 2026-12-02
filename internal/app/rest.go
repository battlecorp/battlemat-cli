package app

import (
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/battlecorp/battlemat-cli/internal/api"
	"github.com/battlecorp/battlemat-cli/internal/cli"
	"github.com/battlecorp/battlemat-cli/internal/fail"
)

// rest describes a command that is one request to one route. Most of the
// CLI's resource commands are written this way: the route's parameters
// become arguments, and flags become its query or the fields of its body.
type rest struct {
	name    string
	summary string
	help    string
	method  string
	// route is the route's path. {game_id}, {mat_id} and {user_id} are
	// filled from the game, the mat and the signed-in user; every other
	// parameter is a positional argument named for it.
	route string
	// argUsage describes the positional arguments, by name.
	argUsage map[string]string
	// query and body are the flags that go into the query and the body.
	query []field
	body  []field
	// rawBody adds --data, for a body written out as JSON.
	rawBody bool
	// ifMatch adds --if-match, sent as the If-Match header.
	ifMatch bool
	// cols makes a list answer a table for a person.
	cols []Col
	// listKey is where the list is, when the answer is an object holding it.
	listKey     string
	scope       string
	destructive bool
	// confirm is the question a destructive command asks.
	confirm  string
	examples []string
	// positional makes the game or the mat an optional first argument as
	// well as a flag: "game" or "mat".
	positional string
	// extraFlags are flags the command reads itself, in before or after.
	extraFlags []cli.Flag
	// args are further positional arguments, read in before.
	args []cli.Arg
	// covers names the routes the command uses, when they are not simply
	// its method and route.
	covers []string
	// before may change the request before it is sent.
	before func(c *Ctx, req *api.Request) error
	// after may change the answer before it is printed.
	after func(c *Ctx, answer any) (any, error)
}

// field is a flag whose value is sent in a request.
type field struct {
	flag cli.Flag
	// key is the name it is sent under; the flag's name with underscores
	// when empty.
	key      string
	required bool
	// json reads the flag's value as JSON rather than as text.
	json bool
}

func (f field) name() string {
	if f.key != "" {
		return f.key
	}
	return strings.ReplaceAll(f.flag.Name, "-", "_")
}

// value is the flag's value as it is sent.
func (f field) value(inv *cli.Invocation) (any, error) {
	raw := inv.String(f.flag.Name)
	switch {
	case f.json:
		var out any
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			return nil, fail.Usagef("--%s must be JSON: %v", f.flag.Name, err)
		}
		return out, nil
	case f.flag.Kind == cli.Bool:
		return inv.Bool(f.flag.Name), nil
	case f.flag.Kind == cli.Int:
		return inv.Int(f.flag.Name), nil
	case f.flag.Kind == cli.Float:
		return inv.Float(f.flag.Name), nil
	case f.flag.Kind == cli.List:
		return inv.List(f.flag.Name), nil
	}
	return raw, nil
}

var routeParam = regexp.MustCompile(`\{([a-z_]+)\}`)

// argName is the positional argument a route parameter becomes:
// {token_id} is <token>.
func argName(param string) string { return strings.TrimSuffix(param, "_id") }

// command builds the table entry.
func (r rest) command() *cli.Command {
	cmd := &cli.Command{
		Path: words(r.name), Summary: r.summary, Help: r.help, Examples: r.examples,
		Routes: []string{r.method + " " + r.route}, Scope: r.scope, Destructive: r.destructive,
	}
	if cmd.Scope == "" {
		cmd.Scope = "write"
		if r.method == http.MethodGet {
			cmd.Scope = "read"
		}
	}
	needsGame, needsMat := false, false
	for _, match := range routeParam.FindAllStringSubmatch(r.route, -1) {
		switch param := match[1]; param {
		case "game_id":
			needsGame = true
		case "mat_id":
			needsGame, needsMat = true, true
		case "user_id":
		default:
			cmd.Args = append(cmd.Args, cli.Arg{Name: argName(param), Usage: r.argUsage[argName(param)]})
		}
	}
	cmd.Args = append(cmd.Args, r.args...)
	if len(r.covers) > 0 {
		cmd.Routes = r.covers
	}
	if r.positional != "" {
		usage := "The game, as --game takes it"
		if r.positional == "mat" {
			usage = "The mat, as --mat takes it"
		}
		// An optional argument can only come last.
		cmd.Args = append(cmd.Args, cli.Arg{Name: r.positional, Optional: true, Usage: usage})
	}
	if needsGame {
		cmd.Flags = append(cmd.Flags, gameFlag())
	}
	if needsMat {
		cmd.Flags = append(cmd.Flags, matFlag())
	}
	for _, f := range r.query {
		cmd.Flags = append(cmd.Flags, f.flag)
	}
	if r.rawBody {
		cmd.Flags = append(cmd.Flags, dataFlag())
	}
	for _, f := range r.body {
		cmd.Flags = append(cmd.Flags, f.flag)
	}
	if r.ifMatch {
		cmd.Flags = append(cmd.Flags, cli.Flag{Name: "if-match", Value: "<version>",
			Usage: "Refuse the change unless this is still the version (as the last read answered it)"})
	}
	cmd.Flags = append(cmd.Flags, r.extraFlags...)
	cmd.Handler = handler(r.run)
	return cmd
}

func (r rest) run(c *Ctx) error {
	client, err := c.Client()
	if err != nil {
		return err
	}
	path, err := c.fillRoute(r.route)
	if err != nil {
		return err
	}
	req := api.Request{Method: r.method, Path: path, Query: url.Values{}, Header: http.Header{}}
	for _, f := range r.query {
		if !c.Inv.Has(f.flag.Name) {
			if f.required {
				return fail.Usagef("--%s is needed", f.flag.Name)
			}
			continue
		}
		if f.flag.Kind == cli.List {
			req.Query.Set(f.name(), strings.Join(c.Inv.List(f.flag.Name), ","))
			continue
		}
		req.Query.Set(f.name(), c.Inv.String(f.flag.Name))
	}
	if r.rawBody || len(r.body) > 0 {
		body, err := c.bodyFrom(r.body)
		if err != nil {
			return err
		}
		req.Body = body
	}
	if r.ifMatch && c.Inv.Has("if-match") {
		req.Header.Set("If-Match", quoteETag(c.Inv.String("if-match")))
	}
	if r.before != nil {
		if err := r.before(c, &req); err != nil {
			return err
		}
	}
	if r.destructive {
		question := r.confirm
		if question == "" {
			question = strings.ToUpper(r.summary[:1]) + strings.TrimSuffix(r.summary[1:], ".") + "?"
		}
		if err := c.Confirm(question); err != nil {
			return err
		}
	}
	resp, err := client.Do(c, req)
	if err != nil {
		return err
	}
	var answer any
	if len(strings.TrimSpace(string(resp.Body))) > 0 {
		if err := resp.JSON(&answer); err != nil {
			return err
		}
	}
	if answer == nil {
		answer = map[string]any{"ok": true}
	}
	if r.after != nil {
		if answer, err = r.after(c, answer); err != nil {
			return err
		}
	}
	return c.printAnswer(answer, r.listKey, r.cols)
}

// printAnswer prints an answer: a list as a table when columns are given.
func (c *Ctx) printAnswer(answer any, listKey string, cols []Col) error {
	if len(cols) > 0 {
		list, isList := answer.([]any)
		if !isList && listKey != "" {
			if object, ok := answer.(map[string]any); ok {
				list, isList = object[listKey].([]any)
			}
		}
		if isList && !c.JSONMode() {
			return c.Table(list, cols...)
		}
	}
	return c.Print(answer)
}

// fillRoute fills a route's parameters from the game, the mat, the user
// and the command's arguments.
func (c *Ctx) fillRoute(route string) (string, error) {
	var failure error
	path := routeParam.ReplaceAllStringFunc(route, func(match string) string {
		param := match[1 : len(match)-1]
		var value string
		var err error
		switch param {
		case "game_id":
			value, err = c.Game()
		case "mat_id":
			value, err = c.Mat()
		case "user_id":
			value, err = c.UserID()
		default:
			value = c.Inv.Arg(argName(param))
			if value == "" {
				err = fail.Usagef("missing <%s>", argName(param))
			}
		}
		if err != nil && failure == nil {
			failure = err
		}
		return url.PathEscape(value)
	})
	return path, failure
}

// bodyFrom builds a JSON body: --data as its base, when given, with the
// fields the flags set written over it.
func (c *Ctx) bodyFrom(fields []field) (map[string]any, error) {
	body := map[string]any{}
	if c.Inv.Has("data") {
		if err := c.ReadJSON(c.Inv.String("data"), &body); err != nil {
			return nil, fail.Usagef("--data: %v", err)
		}
		if body == nil {
			return nil, fail.Usagef("--data must be a JSON object")
		}
	}
	for _, f := range fields {
		if !c.Inv.Has(f.flag.Name) {
			if _, given := body[f.name()]; f.required && !given {
				return nil, fail.Usagef("--%s is needed", f.flag.Name)
			}
			continue
		}
		value, err := f.value(c.Inv)
		if err != nil {
			return nil, err
		}
		body[f.name()] = value
	}
	return body, nil
}

// quoteETag writes a version as the If-Match header wants it. A mat's
// revision is a bare number; a details version is a quoted string.
func quoteETag(version string) string {
	if strings.HasPrefix(version, `"`) || strings.HasPrefix(version, "W/") {
		return version
	}
	if _, err := strconv.Atoi(version); err == nil {
		return version
	}
	return `"` + version + `"`
}

// Field makers, to keep the command tables short.

func str(name, usage string) field {
	return field{flag: cli.Flag{Name: name, Usage: usage}}
}

func strAs(name, key, usage string) field {
	return field{flag: cli.Flag{Name: name, Usage: usage}, key: key}
}

func num(name, usage string) field {
	return field{flag: cli.Flag{Name: name, Kind: cli.Int, Usage: usage}}
}

func boolean(name, usage string) field {
	return field{flag: cli.Flag{Name: name, Kind: cli.Bool, Usage: usage}}
}

func enum(name, usage string, values ...string) field {
	return field{flag: cli.Flag{Name: name, Usage: usage, Enum: values}}
}

func list(name, usage string) field {
	return field{flag: cli.Flag{Name: name, Kind: cli.List, Usage: usage}}
}

func (f field) need() field          { f.required = true; return f }
func (f field) as(key string) field  { f.key = key; return f }
func (f field) shown(v string) field { f.flag.Value = v; return f }
func (f field) short(s string) field { f.flag.Short = s; return f }
