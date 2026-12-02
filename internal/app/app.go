// Package app is the Battlemat CLI itself: the command table and what each
// command does.
package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/battlecorp/battlemat-cli/internal/api"
	"github.com/battlecorp/battlemat-cli/internal/cli"
	"github.com/battlecorp/battlemat-cli/internal/config"
	"github.com/battlecorp/battlemat-cli/internal/fail"
)

// App is the program's surroundings: its streams, its environment and the
// few things tests replace.
type App struct {
	// Program is the name the binary was run as ("battlemat", or "bm").
	Program string
	Version string

	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	// StdinTTY, StdoutTTY and StderrTTY say which streams are a terminal.
	StdinTTY  bool
	StdoutTTY bool
	StderrTTY bool

	Env func(string) string
	// HTTP is the client requests are sent with; nil for the default.
	HTTP *http.Client
	// ReadSecret reads a line without showing it, for a pasted token.
	ReadSecret func(prompt string) (string, error)
	// Sleep waits; tests replace it.
	Sleep func(context.Context, time.Duration) error
	// Now is the time; tests replace it.
	Now func() time.Time
	// Roll rolls a die with that many sides; tests replace it.
	Roll func(sides int) int
	// OpenBrowser opens an address in the user's browser.
	OpenBrowser func(url string) error
	// Edit opens a file in the user's editor and returns when it is closed.
	Edit func(path string) error

	table *cli.Table
}

// Ctx is one run of one command.
type Ctx struct {
	context.Context
	*App
	Inv    *cli.Invocation
	Global *cli.Invocation

	cfg    *config.File
	client *api.Client
	me     *whoami
	// patience is how long a command waits for an answer when --timeout
	// does not say: set by the commands whose routes are slow.
	patience time.Duration
}

// Run runs a command line and answers the exit code.
func (a *App) Run(ctx context.Context, argv []string) int {
	table := a.Table()
	if len(argv) > 0 && argv[0] == "__complete" {
		for _, candidate := range table.Complete(argv[1:]) {
			fmt.Fprintln(a.Stdout, candidate)
		}
		return fail.ExitOK
	}

	parsed, err := table.Parse(argv)
	if err != nil {
		jsonErrors := !a.StderrTTY
		if parsed != nil && parsed.Global.Has("json") {
			jsonErrors = true
		}
		failure := fail.Usagef("%s", err.Error())
		if usage, ok := err.(*cli.UsageError); ok && usage.Command != nil {
			failure.Hint = fmt.Sprintf("`%s %s --help` shows how it is used", a.Program, usage.Command.Name())
		} else {
			failure.Hint = fmt.Sprintf("`%s --help` lists the commands", a.Program)
		}
		a.reportError(failure, jsonErrors)
		return fail.ExitUsage
	}
	if parsed.Help {
		table.WriteHelp(a.Stdout, parsed.Path)
		return fail.ExitOK
	}

	c := &Ctx{Context: ctx, App: a, Inv: parsed.Invocation, Global: parsed.Global}
	if err := c.run(); err != nil {
		failure := fail.From(err)
		c.explainOldServer(failure)
		a.reportError(failure, c.jsonErrors())
		return fail.ExitCode(err)
	}
	return fail.ExitOK
}

// run runs the context's command.
func (c *Ctx) run() error {
	handler, ok := c.Inv.Command.Handler.(func(*Ctx) error)
	if !ok {
		return fail.New(fail.Other, "%s cannot be run", c.Inv.Command.Name())
	}
	return handler(c)
}

// reportError writes a failure to stderr: as JSON for a program, as a line
// or two for a person.
func (a *App) reportError(e *fail.Error, asJSON bool) {
	if asJSON {
		body := map[string]any{"kind": e.Kind, "message": e.Message, "retryable": e.Retryable}
		if e.Status != 0 {
			body["status"] = e.Status
		}
		if e.Hint != "" {
			body["hint"] = e.Hint
		}
		if e.Detail != nil {
			body["detail"] = e.Detail
		}
		encoded, _ := api.Marshal(map[string]any{"error": body})
		fmt.Fprintln(a.Stderr, string(encoded))
		return
	}
	fmt.Fprintf(a.Stderr, "%s: %s\n", a.Program, e.Message)
	if e.Hint != "" {
		fmt.Fprintf(a.Stderr, "  %s\n", e.Hint)
	}
}

// --- Settings: flags, then the environment, then the profile. ---

// JSONMode says whether results are written as JSON: when --json is given,
// or when stdout is not a terminal.
func (c *Ctx) JSONMode() bool { return c.Global.Bool("json") || !c.StdoutTTY }

func (c *Ctx) jsonErrors() bool { return c.Global.Bool("json") || !c.StderrTTY }

// Quiet says whether notes on stderr are unwanted: when --quiet is given,
// and when stderr is not a terminal, where the only thing written is an
// error a program can parse.
func (c *Ctx) Quiet() bool { return c.Global.Bool("quiet") || !c.StderrTTY }

// Notef writes a note for a person to stderr. Results never go here.
func (c *Ctx) Notef(format string, args ...any) {
	if !c.Quiet() {
		fmt.Fprintf(c.Stderr, format+"\n", args...)
	}
}

// Config is the config file, read once.
func (c *Ctx) Config() (*config.File, error) {
	if c.cfg != nil {
		return c.cfg, nil
	}
	file, err := config.Load(c.Env)
	if err != nil {
		return nil, fail.New(fail.Other, "%v", err)
	}
	c.cfg = file
	return file, nil
}

// ProfileName is the profile in use.
func (c *Ctx) ProfileName() (string, error) {
	if name := c.Global.String("profile"); name != "" {
		return name, nil
	}
	if name := c.Env("BATTLEMAT_PROFILE"); name != "" {
		return name, nil
	}
	file, err := c.Config()
	if err != nil {
		return "", err
	}
	if file.Current != "" {
		return file.Current, nil
	}
	return config.DefaultProfile, nil
}

// profile is the stored profile in use; empty when there is none.
func (c *Ctx) profile() (*config.Profile, error) {
	name, err := c.ProfileName()
	if err != nil {
		return nil, err
	}
	file, err := c.Config()
	if err != nil {
		return nil, err
	}
	if profile := file.Lookup(name); profile != nil {
		return profile, nil
	}
	if c.Global.Has("profile") || c.Env("BATTLEMAT_PROFILE") != "" {
		if c.Env("BATTLEMAT_TOKEN") == "" && len(file.Profiles) > 0 {
			return nil, fail.NotFoundf("there is no profile %q", name).WithHint("profiles: %s", strings.Join(file.Names(), ", "))
		}
	}
	return &config.Profile{}, nil
}

// BaseURL is the server's address.
func (c *Ctx) BaseURL() (string, error) {
	base := c.Global.String("url")
	if base == "" {
		base = c.Env("BATTLEMAT_URL")
	}
	if base == "" {
		profile, err := c.profile()
		if err != nil {
			return "", err
		}
		base = profile.URL
	}
	if base == "" {
		base = config.DefaultURL
	}
	if !strings.HasPrefix(base, "http://") && !strings.HasPrefix(base, "https://") {
		return "", fail.Usagef("the server address %q must start with http:// or https://", base)
	}
	return strings.TrimRight(base, "/"), nil
}

// Token is the credential in use and where it comes from: "environment" or
// the profile's name. It is "" when there is none.
func (c *Ctx) Token() (token, source string, err error) {
	if token := strings.TrimSpace(c.Env("BATTLEMAT_TOKEN")); token != "" {
		return token, "environment", nil
	}
	profile, err := c.profile()
	if err != nil {
		return "", "", err
	}
	name, _ := c.ProfileName()
	return profile.Token, "profile " + name, nil
}

func (c *Ctx) httpClient() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	timeout := 60 * time.Second
	if c.patience > 0 {
		timeout = c.patience
	}
	if c.Global.Has("timeout") {
		timeout = time.Duration(c.Global.Float("timeout") * float64(time.Second))
	}
	return &http.Client{Timeout: timeout}
}

// AnonymousClient is a client that sends no token: for the routes that
// start a sign-in.
func (c *Ctx) AnonymousClient() (*api.Client, error) {
	base, err := c.BaseURL()
	if err != nil {
		return nil, err
	}
	return c.newClient(base, ""), nil
}

func (c *Ctx) newClient(base, token string) *api.Client {
	return &api.Client{
		BaseURL: base, Token: token, UserAgent: "battlemat-cli/" + c.Version, HTTP: c.httpClient(),
		MaxRateLimitRetries: 3, Sleep: c.Sleep,
		OnRetry: func(wait time.Duration, attempt int) {
			c.Notef("rate limited: waiting %s (retry %d of 3)", wait.Round(time.Second), attempt)
		},
	}
}

// Client is the API client for the credential in use. Having none is an
// error that says how to sign in.
func (c *Ctx) Client() (*api.Client, error) {
	if c.client != nil {
		return c.client, nil
	}
	base, err := c.BaseURL()
	if err != nil {
		return nil, err
	}
	token, _, err := c.Token()
	if err != nil {
		return nil, err
	}
	if token == "" {
		return nil, fail.New(fail.Auth, "not signed in").
			WithHint("run `%s auth login`, or set BATTLEMAT_TOKEN to an API token", c.Program)
	}
	c.client = c.newClient(base, token)
	return c.client, nil
}

// whoami is what GET /auth/whoami answers.
type whoami struct {
	UserID     string         `json:"user_id"`
	Name       string         `json:"name"`
	IsAdmin    bool           `json:"is_admin"`
	Credential string         `json:"credential"`
	ExpiresAt  *string        `json:"expires_at"`
	Scopes     []string       `json:"scopes"`
	APIToken   map[string]any `json:"api_token,omitempty"`
}

// Whoami asks the server who the credential is, once.
func (c *Ctx) Whoami() (*whoami, error) {
	if c.me != nil {
		return c.me, nil
	}
	client, err := c.Client()
	if err != nil {
		return nil, err
	}
	var me whoami
	if err := client.Get(c, "/auth/whoami", nil, &me); err != nil {
		return nil, err
	}
	c.me = &me
	return c.me, nil
}

// UserID is the id of the user the credential is. A stored profile
// remembers it from the sign-in; a token from the environment is asked
// about.
func (c *Ctx) UserID() (string, error) {
	if c.me != nil {
		return c.me.UserID, nil
	}
	if _, source, err := c.Token(); err == nil && source != "environment" {
		if profile, err := c.profile(); err == nil && profile.UserID != "" {
			return profile.UserID, nil
		}
	}
	me, err := c.Whoami()
	if err != nil {
		return "", err
	}
	return me.UserID, nil
}

// --- Output ---

// Print writes a result. A program gets one line of JSON; a person at a
// terminal gets it indented.
func (c *Ctx) Print(value any) error {
	if raw, ok := value.(json.RawMessage); ok {
		var decoded any
		if err := json.Unmarshal(raw, &decoded); err != nil {
			_, err := c.Stdout.Write(append(raw, '\n'))
			return err
		}
		value = decoded
	}
	var data []byte
	var err error
	if c.Global.Bool("pretty") || c.StdoutTTY {
		data, err = marshalIndent(value)
	} else {
		data, err = api.Marshal(value)
	}
	if err != nil {
		return err
	}
	_, err = c.Stdout.Write(append(data, '\n'))
	return err
}

func marshalIndent(value any) ([]byte, error) {
	compact, err := api.Marshal(value)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := json.Indent(&buf, compact, "", "  "); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Col is a column of a table: its heading and the value's key in a row.
// A key may reach into an object with dots ("gridSize.rows").
type Col struct {
	Head string
	Key  string
}

// Table writes a list. A program gets the list as JSON, whole; a person
// gets the chosen columns.
func (c *Ctx) Table(rows []any, cols ...Col) error {
	if c.JSONMode() {
		if rows == nil {
			rows = []any{}
		}
		return c.Print(rows)
	}
	if len(rows) == 0 {
		c.Notef("(none)")
		return nil
	}
	cells := make([][]string, 0, len(rows)+1)
	head := make([]string, len(cols))
	for i, col := range cols {
		head[i] = strings.ToUpper(col.Head)
	}
	cells = append(cells, head)
	for _, row := range rows {
		line := make([]string, len(cols))
		for i, col := range cols {
			line[i] = cell(lookup(row, col.Key))
		}
		cells = append(cells, line)
	}
	widths := make([]int, len(cols))
	for _, line := range cells {
		for i, text := range line {
			if n := len([]rune(text)); n > widths[i] {
				widths[i] = n
			}
		}
	}
	for _, line := range cells {
		var b strings.Builder
		for i, text := range line {
			if i > 0 {
				b.WriteString("  ")
			}
			b.WriteString(text)
			if i < len(line)-1 {
				b.WriteString(strings.Repeat(" ", widths[i]-len([]rune(text))))
			}
		}
		fmt.Fprintln(c.Stdout, strings.TrimRight(b.String(), " "))
	}
	return nil
}

func lookup(row any, key string) any {
	current := row
	for _, part := range strings.Split(key, ".") {
		object, ok := current.(map[string]any)
		if !ok {
			return nil
		}
		current = object[part]
	}
	return current
}

// cell is a value as a table shows it: short, and on one line.
func cell(value any) string {
	var text string
	switch v := value.(type) {
	case nil:
		return ""
	case string:
		text = v
	case bool:
		if v {
			return "yes"
		}
		return ""
	case float64:
		text = formatNumber(v)
	default:
		encoded, _ := api.Marshal(v)
		text = string(encoded)
	}
	text = strings.Join(strings.Fields(text), " ")
	if runes := []rune(text); len(runes) > 60 {
		text = string(runes[:59]) + "…"
	}
	return text
}

func formatNumber(n float64) string {
	if n == float64(int64(n)) {
		return fmt.Sprintf("%d", int64(n))
	}
	return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.4f", n), "0"), ".")
}

// --- Input ---

// ReadInput reads what an argument names: "-" is stdin, "@path" a file,
// and anything else is the text itself.
func (c *Ctx) ReadInput(value string) ([]byte, error) {
	switch {
	case value == "-":
		data, err := io.ReadAll(c.Stdin)
		if err != nil {
			return nil, fail.New(fail.Other, "cannot read stdin: %v", err)
		}
		return data, nil
	case strings.HasPrefix(value, "@"):
		return c.ReadFile(value[1:])
	}
	return []byte(value), nil
}

// ReadFile reads a file, or stdin for "-".
func (c *Ctx) ReadFile(path string) ([]byte, error) {
	if path == "-" {
		return c.ReadInput("-")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fail.NotFoundf("cannot read %s: %v", path, unwrapPathError(err))
	}
	return data, nil
}

func unwrapPathError(err error) error {
	if pathErr, ok := err.(*os.PathError); ok {
		return pathErr.Err
	}
	return err
}

// ReadJSON reads JSON from what an argument names.
func (c *Ctx) ReadJSON(value string, out any) error {
	data, err := c.ReadInput(value)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fail.Invalidf("not valid JSON: %v", err)
	}
	return nil
}

// Confirm stands between a destructive command and what it destroys: --yes
// passes, a person at a terminal is asked, and anything else is refused.
func (c *Ctx) Confirm(question string) error {
	if c.Global.Bool("yes") {
		return nil
	}
	if !c.StdinTTY || !c.StderrTTY {
		return fail.Usagef("%s needs --yes when there is nobody to ask (as a tool: \"yes\": true)", c.Inv.Command.Name())
	}
	fmt.Fprintf(c.Stderr, "%s [y/N] ", question)
	var answer string
	fmt.Fscanln(c.Stdin, &answer)
	if answer = strings.ToLower(strings.TrimSpace(answer)); answer != "y" && answer != "yes" {
		return fail.New(fail.Other, "not done")
	}
	return nil
}
