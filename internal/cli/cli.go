// Package cli is the command table and what is made from it: parsing a
// command line, the help text, shell completion and the machine-readable
// catalog. It knows nothing of Battlemat: a command is a path of words, its
// arguments and flags, and a function to run.
package cli

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// Kind is the type of a flag's value.
type Kind int

const (
	String Kind = iota
	Bool
	Int
	Float
	// List is a string flag that may be given several times.
	List
)

func (k Kind) String() string {
	switch k {
	case Bool:
		return "boolean"
	case Int:
		return "integer"
	case Float:
		return "number"
	case List:
		return "list"
	}
	return "string"
}

// Flag is an option of a command: --name, or -s for its short form.
type Flag struct {
	Name  string
	Short string
	Kind  Kind
	// Value names the value in help text ("<id>"); empty for a boolean.
	Value string
	Usage string
	// Enum lists the values a string flag takes, when they are fixed.
	Enum []string
	// Env names the environment variable that gives the flag's value when
	// the flag is not given. It is documentation: the command reads it.
	Env    string
	Hidden bool
}

// Arg is a positional argument.
type Arg struct {
	Name     string
	Usage    string
	Optional bool
	// Variadic takes every remaining word; only the last argument may be.
	Variadic bool
}

// Command is one entry of the command table.
type Command struct {
	// Path is the words that name it: {"mat", "token", "add"}.
	Path    []string
	Summary string
	// Help is further text for the command's own help page.
	Help     string
	Args     []Arg
	Flags    []Flag
	Examples []string
	// Routes are the API routes the command uses, as "GET /games/{game_id}".
	// The coverage test and the catalog read them.
	Routes []string
	// Scope is the token scope the command needs: "read", "write" or "".
	Scope string
	// Destructive commands ask for --yes when there is nobody to ask.
	Destructive bool
	// Interactive commands need a terminal or run until stopped, so they
	// are not offered as tools to an agent over MCP.
	Interactive bool
	Hidden      bool
	// Handler is what runs the command. This package only looks at whether
	// there is one: a path without one is a group of commands.
	Handler any
}

// Name is the command's path as typed.
func (c *Command) Name() string { return strings.Join(c.Path, " ") }

// Table is every command, and the flags all of them take.
type Table struct {
	// Program is the name the binary was run as, for help text.
	Program  string
	Summary  string
	Global   []Flag
	Commands []*Command
}

// UsageError is a command line that cannot be run as written.
type UsageError struct {
	Message string
	// Command is the command the line named, when it got that far.
	Command *Command
}

func (e *UsageError) Error() string { return e.Message }

func usagef(cmd *Command, format string, args ...any) *UsageError {
	return &UsageError{Message: fmt.Sprintf(format, args...), Command: cmd}
}

// Invocation is a command with the arguments and flags it was given.
type Invocation struct {
	Command *Command
	args    map[string][]string
	flags   map[string][]string
}

// Arg is the value of a positional argument, or "" when it was left out.
func (inv *Invocation) Arg(name string) string {
	if values := inv.args[name]; len(values) > 0 {
		return values[0]
	}
	return ""
}

// ArgList is every value of a variadic argument.
func (inv *Invocation) ArgList(name string) []string { return inv.args[name] }

// Has says whether a flag was given on the command line.
func (inv *Invocation) Has(name string) bool { _, ok := inv.flags[name]; return ok }

// String is a flag's value, or "" when it was not given.
func (inv *Invocation) String(name string) string {
	if values := inv.flags[name]; len(values) > 0 {
		return values[len(values)-1]
	}
	return ""
}

// List is every value a repeatable flag was given, each split at commas.
func (inv *Invocation) List(name string) []string {
	var out []string
	for _, value := range inv.flags[name] {
		for _, part := range strings.Split(value, ",") {
			if part = strings.TrimSpace(part); part != "" {
				out = append(out, part)
			}
		}
	}
	return out
}

// RawList is every value a repeatable flag was given, as given.
func (inv *Invocation) RawList(name string) []string { return inv.flags[name] }

// Bool is a boolean flag: true when given without a value or with a true one.
func (inv *Invocation) Bool(name string) bool {
	if !inv.Has(name) {
		return false
	}
	value, err := parseBool(inv.String(name))
	return err == nil && value
}

// Int is an integer flag. The flag's value was checked when it was parsed.
func (inv *Invocation) Int(name string) int {
	n, _ := strconv.Atoi(inv.String(name))
	return n
}

// Float is a number flag.
func (inv *Invocation) Float(name string) float64 {
	n, _ := strconv.ParseFloat(inv.String(name), 64)
	return n
}

// Set gives a flag a value, as if it had been typed. MCP calls and batch
// files build invocations this way.
func (inv *Invocation) Set(name string, values ...string) {
	if inv.flags == nil {
		inv.flags = map[string][]string{}
	}
	inv.flags[name] = values
}

// SetArg gives a positional argument its values.
func (inv *Invocation) SetArg(name string, values ...string) {
	if inv.args == nil {
		inv.args = map[string][]string{}
	}
	inv.args[name] = values
}

// Clone is a copy of an invocation, to change without changing it.
func (inv *Invocation) Clone() *Invocation {
	out := &Invocation{Command: inv.Command, args: map[string][]string{}, flags: map[string][]string{}}
	for name, values := range inv.args {
		out.args[name] = append([]string{}, values...)
	}
	for name, values := range inv.flags {
		out.flags[name] = append([]string{}, values...)
	}
	return out
}

// NewInvocation is an invocation of a command with nothing given yet.
func NewInvocation(cmd *Command) *Invocation {
	return &Invocation{Command: cmd, args: map[string][]string{}, flags: map[string][]string{}}
}

func parseBool(value string) (bool, error) {
	switch strings.ToLower(value) {
	case "", "true", "1", "yes", "on":
		return true, nil
	case "false", "0", "no", "off":
		return false, nil
	}
	return false, fmt.Errorf("%q is not true or false", value)
}

// Find is the command with exactly this path.
func (t *Table) Find(path ...string) *Command {
	for _, cmd := range t.Commands {
		if equal(cmd.Path, path) {
			return cmd
		}
	}
	return nil
}

// Children are the next words that continue a path, with what each leads
// to: a command, a group of commands, or both.
func (t *Table) Children(path []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, cmd := range t.Commands {
		if cmd.Hidden || len(cmd.Path) <= len(path) || !equal(cmd.Path[:len(path)], path) {
			continue
		}
		if word := cmd.Path[len(path)]; !seen[word] {
			seen[word] = true
			out = append(out, word)
		}
	}
	sort.Strings(out)
	return out
}

func (t *Table) hasPrefix(path []string) bool {
	for _, cmd := range t.Commands {
		if len(cmd.Path) >= len(path) && equal(cmd.Path[:len(path)], path) {
			return true
		}
	}
	return false
}

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// Parsed is what a command line came to.
type Parsed struct {
	// Path is the words that named a command or a group.
	Path []string
	// Invocation is set when Path names a command that can be run.
	Invocation *Invocation
	// Help is set when the line asked for help rather than to run.
	Help bool
	// Global holds the flags every command takes.
	Global *Invocation
}

// Parse reads a command line (without the program's name). Flags may come
// anywhere after the words that name the command; the flags every command
// takes may also come before them. "--" ends the flags.
func (t *Table) Parse(argv []string) (*Parsed, error) {
	parsed := &Parsed{Global: &Invocation{flags: map[string][]string{}}}
	var cmd *Command
	var positionals []string
	flags := map[string][]string{}
	named := false // the command's words are complete: the rest are arguments
	onlyArgs := false

	lookup := func(name string, short bool) (*Flag, bool) {
		if cmd != nil {
			for i := range cmd.Flags {
				if (short && cmd.Flags[i].Short == name) || (!short && cmd.Flags[i].Name == name) {
					return &cmd.Flags[i], false
				}
			}
		}
		for i := range t.Global {
			if (short && t.Global[i].Short == name) || (!short && t.Global[i].Name == name) {
				return &t.Global[i], true
			}
		}
		return nil, false
	}

	for i := 0; i < len(argv); i++ {
		word := argv[i]
		if onlyArgs || word == "-" || !strings.HasPrefix(word, "-") || looksNumeric(word) {
			if !named && t.hasPrefix(append(parsed.Path[:len(parsed.Path):len(parsed.Path)], word)) {
				parsed.Path = append(parsed.Path, word)
				cmd = t.Find(parsed.Path...)
				continue
			}
			if cmd == nil {
				return parsed, t.unknown(parsed.Path, word)
			}
			named = true
			positionals = append(positionals, word)
			continue
		}
		if word == "--" {
			onlyArgs = true
			named = cmd != nil
			continue
		}
		name, value, hasValue := strings.Cut(strings.TrimLeft(word, "-"), "=")
		short := !strings.HasPrefix(word, "--")
		if name == "help" || (short && name == "h") {
			parsed.Help = true
			continue
		}
		flag, global := lookup(name, short)
		if flag == nil {
			return parsed, usagef(cmd, "unknown flag %s%s", word, suggestFlag(name, cmd, t.Global))
		}
		if flag.Kind == Bool {
			if !hasValue {
				value = "true"
			} else if _, err := parseBool(value); err != nil {
				return parsed, usagef(cmd, "--%s: %v", flag.Name, err)
			}
		} else {
			if !hasValue {
				if i+1 >= len(argv) {
					return parsed, usagef(cmd, "--%s needs a value", flag.Name)
				}
				i++
				value = argv[i]
			}
			if err := checkValue(flag, value); err != nil {
				return parsed, usagef(cmd, "--%s: %v", flag.Name, err)
			}
		}
		target := flags
		if global {
			target = parsed.Global.flags
		} else {
			// A flag of the command's own ends the command's words: a word
			// after it is an argument, not a command under this one, whose
			// flags these would not be.
			named = true
		}
		if flag.Kind == List {
			target[flag.Name] = append(target[flag.Name], value)
		} else {
			target[flag.Name] = []string{value}
		}
	}

	if parsed.Help || cmd == nil || cmd.Handler == nil {
		if cmd == nil && len(parsed.Path) == 0 && len(argv) > 0 && !parsed.Help && len(positionals) > 0 {
			return parsed, t.unknown(nil, positionals[0])
		}
		parsed.Help = true
		return parsed, nil
	}

	inv := &Invocation{Command: cmd, args: map[string][]string{}, flags: flags}
	rest := positionals
	for _, arg := range cmd.Args {
		switch {
		case arg.Variadic:
			if len(rest) == 0 && !arg.Optional {
				return parsed, usagef(cmd, "missing <%s>", arg.Name)
			}
			inv.args[arg.Name] = rest
			rest = nil
		case len(rest) > 0:
			inv.args[arg.Name] = rest[:1]
			rest = rest[1:]
		case !arg.Optional:
			return parsed, usagef(cmd, "missing <%s>", arg.Name)
		}
	}
	if len(rest) > 0 {
		return parsed, usagef(cmd, "unexpected argument %q", rest[0])
	}
	parsed.Invocation = inv
	return parsed, nil
}

// looksNumeric says whether a word that starts with "-" is a negative
// number or a coordinate (-3, -1.5, -2,4) rather than a flag.
func looksNumeric(word string) bool {
	if len(word) < 2 || word[0] != '-' {
		return false
	}
	return word[1] >= '0' && word[1] <= '9' || (word[1] == '.' && len(word) > 2)
}

// Check says whether a value is one the flag takes.
func (f *Flag) Check(value string) error { return checkValue(f, value) }

func checkValue(flag *Flag, value string) error {
	switch flag.Kind {
	case Int:
		if _, err := strconv.Atoi(value); err != nil {
			return fmt.Errorf("%q is not a whole number", value)
		}
	case Float:
		if _, err := strconv.ParseFloat(value, 64); err != nil {
			return fmt.Errorf("%q is not a number", value)
		}
	}
	if len(flag.Enum) > 0 {
		for _, allowed := range flag.Enum {
			if value == allowed {
				return nil
			}
		}
		return fmt.Errorf("%q is not one of %s", value, strings.Join(flag.Enum, ", "))
	}
	return nil
}

func (t *Table) unknown(path []string, word string) *UsageError {
	children := t.Children(path)
	where := t.Program
	if len(path) > 0 {
		where += " " + strings.Join(path, " ")
	}
	message := fmt.Sprintf("unknown command %q for %q", word, where)
	if near := nearest(word, children); near != "" {
		message += fmt.Sprintf(" (did you mean %q?)", near)
	}
	return &UsageError{Message: message, Command: t.Find(path...)}
}

func suggestFlag(name string, cmd *Command, global []Flag) string {
	var names []string
	if cmd != nil {
		for _, flag := range cmd.Flags {
			names = append(names, flag.Name)
		}
	}
	for _, flag := range global {
		names = append(names, flag.Name)
	}
	if near := nearest(name, names); near != "" {
		return fmt.Sprintf(" (did you mean --%s?)", near)
	}
	return ""
}

// nearest is the candidate closest to a word, when one is close enough to
// be what was meant.
func nearest(word string, candidates []string) string {
	best, bestDistance := "", 3
	for _, candidate := range candidates {
		if strings.HasPrefix(candidate, word) && word != "" {
			return candidate
		}
		if d := distance(word, candidate); d < bestDistance {
			best, bestDistance = candidate, d
		}
	}
	return best
}

func distance(a, b string) int {
	previous := make([]int, len(b)+1)
	for j := range previous {
		previous[j] = j
	}
	for i := 1; i <= len(a); i++ {
		current := make([]int, len(b)+1)
		current[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			current[j] = min(previous[j]+1, current[j-1]+1, previous[j-1]+cost)
		}
		previous = current
	}
	return previous[len(b)]
}
