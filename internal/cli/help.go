package cli

import (
	"fmt"
	"io"
	"sort"
	"strings"
)

// WriteHelp writes the help page for a path: a command's own page, or the
// list of what a group holds, or both when a command has others under it.
func (t *Table) WriteHelp(w io.Writer, path []string) {
	cmd := t.Find(path...)
	name := strings.TrimSpace(t.Program + " " + strings.Join(path, " "))

	if cmd != nil && cmd.Handler != nil {
		fmt.Fprintf(w, "%s\n\nUsage: %s%s\n", cmd.Summary, name, usageTail(cmd))
		if cmd.Help != "" {
			fmt.Fprintf(w, "\n%s\n", strings.TrimSpace(cmd.Help))
		}
		if len(cmd.Args) > 0 {
			fmt.Fprintln(w, "\nArguments:")
			rows := make([][2]string, 0, len(cmd.Args))
			for _, arg := range cmd.Args {
				rows = append(rows, [2]string{"<" + arg.Name + ">", arg.Usage})
			}
			writeRows(w, rows)
		}
		if rows := flagRows(cmd.Flags); len(rows) > 0 {
			fmt.Fprintln(w, "\nFlags:")
			writeRows(w, rows)
		}
		if len(cmd.Examples) > 0 {
			fmt.Fprintln(w, "\nExamples:")
			for _, example := range cmd.Examples {
				// Examples are written for the binary's own name, and shown
				// under the name it was run as.
				if rest, ok := strings.CutPrefix(example, "battlemat "); ok {
					example = t.Program + " " + rest
				}
				fmt.Fprintf(w, "  %s\n", strings.ReplaceAll(example, "| battlemat ", "| "+t.Program+" "))
			}
		}
	} else if len(path) == 0 {
		fmt.Fprintf(w, "%s\n\nUsage: %s <command> [arguments] [flags]\n", t.Summary, t.Program)
	} else {
		fmt.Fprintf(w, "Usage: %s <command> [arguments] [flags]\n", name)
	}

	if children := t.Children(path); len(children) > 0 {
		fmt.Fprintln(w, "\nCommands:")
		rows := make([][2]string, 0, len(children))
		for _, word := range children {
			rows = append(rows, [2]string{word, t.describe(append(path[:len(path):len(path)], word))})
		}
		writeRows(w, rows)
	}
	if rows := flagRows(t.Global); len(rows) > 0 {
		fmt.Fprintln(w, "\nFlags for every command:")
		writeRows(w, rows)
	}
	if len(path) == 0 {
		fmt.Fprintf(w, "\n%s <command> --help says more about a command.\n", t.Program)
	}
}

// describe is one line about a path: its command's summary, or the
// commands it groups.
func (t *Table) describe(path []string) string {
	if cmd := t.Find(path...); cmd != nil && cmd.Handler != nil {
		return cmd.Summary
	}
	return strings.Join(t.Children(path), ", ")
}

func usageTail(cmd *Command) string {
	var b strings.Builder
	for _, arg := range cmd.Args {
		token := "<" + arg.Name + ">"
		if arg.Variadic {
			token += "..."
		}
		if arg.Optional {
			token = "[" + token + "]"
		}
		b.WriteString(" " + token)
	}
	if len(cmd.Flags) > 0 {
		b.WriteString(" [flags]")
	}
	return b.String()
}

func flagRows(flags []Flag) [][2]string {
	var rows [][2]string
	for _, flag := range flags {
		if flag.Hidden {
			continue
		}
		left := "    --" + flag.Name
		if flag.Short != "" {
			left = "-" + flag.Short + ", --" + flag.Name
		}
		if flag.Kind != Bool {
			value := flag.Value
			if value == "" {
				value = "<" + flag.Kind.String() + ">"
			}
			left += " " + value
		}
		usage := flag.Usage
		if len(flag.Enum) > 0 {
			usage += " (" + strings.Join(flag.Enum, ", ") + ")"
		}
		if flag.Env != "" {
			usage += " [$" + flag.Env + "]"
		}
		rows = append(rows, [2]string{left, usage})
	}
	return rows
}

func writeRows(w io.Writer, rows [][2]string) {
	width := 0
	for _, row := range rows {
		if len(row[0]) > width && len(row[0]) <= 30 {
			width = len(row[0])
		}
	}
	for _, row := range rows {
		if len(row[0]) > width {
			fmt.Fprintf(w, "  %s\n  %*s  %s\n", row[0], width, "", row[1])
			continue
		}
		fmt.Fprintf(w, "  %-*s  %s\n", width, row[0], row[1])
	}
}

// CatalogEntry describes a command to a program: what `commands --json`
// prints, and what the MCP mode builds its tools from.
type CatalogEntry struct {
	Command     string        `json:"command"`
	Summary     string        `json:"summary"`
	Help        string        `json:"help,omitempty"`
	Args        []CatalogArg  `json:"args,omitempty"`
	Flags       []CatalogFlag `json:"flags,omitempty"`
	Routes      []string      `json:"routes,omitempty"`
	Scope       string        `json:"scope,omitempty"`
	Destructive bool          `json:"destructive,omitempty"`
	Interactive bool          `json:"interactive,omitempty"`
	Examples    []string      `json:"examples,omitempty"`
}

type CatalogArg struct {
	Name     string `json:"name"`
	Usage    string `json:"usage,omitempty"`
	Optional bool   `json:"optional,omitempty"`
	Variadic bool   `json:"variadic,omitempty"`
}

type CatalogFlag struct {
	Name  string   `json:"name"`
	Short string   `json:"short,omitempty"`
	Type  string   `json:"type"`
	Usage string   `json:"usage,omitempty"`
	Enum  []string `json:"enum,omitempty"`
	Env   string   `json:"env,omitempty"`
}

// Catalog is every command that can be run, in the table's order.
func (t *Table) Catalog() []CatalogEntry {
	var out []CatalogEntry
	for _, cmd := range t.Commands {
		if cmd.Hidden || cmd.Handler == nil {
			continue
		}
		entry := CatalogEntry{
			Command: cmd.Name(), Summary: cmd.Summary, Help: strings.TrimSpace(cmd.Help), Routes: cmd.Routes,
			Scope: cmd.Scope, Destructive: cmd.Destructive, Interactive: cmd.Interactive, Examples: cmd.Examples,
		}
		for _, arg := range cmd.Args {
			entry.Args = append(entry.Args, CatalogArg{Name: arg.Name, Usage: arg.Usage, Optional: arg.Optional, Variadic: arg.Variadic})
		}
		for _, flag := range cmd.Flags {
			if !flag.Hidden {
				entry.Flags = append(entry.Flags, catalogFlag(flag))
			}
		}
		out = append(out, entry)
	}
	return out
}

// GlobalCatalog is the flags every command takes.
func (t *Table) GlobalCatalog() []CatalogFlag {
	var out []CatalogFlag
	for _, flag := range t.Global {
		if !flag.Hidden {
			out = append(out, catalogFlag(flag))
		}
	}
	return out
}

func catalogFlag(flag Flag) CatalogFlag {
	return CatalogFlag{Name: flag.Name, Short: flag.Short, Type: flag.Kind.String(), Usage: flag.Usage, Enum: flag.Enum, Env: flag.Env}
}

// Complete answers what could come next on a command line whose last word
// is being typed: the words that continue a command, a flag's name, or the
// values a flag takes.
func (t *Table) Complete(words []string) []string {
	if len(words) == 0 {
		words = []string{""}
	}
	current := words[len(words)-1]
	before := words[:len(words)-1]

	var path []string
	var cmd *Command
	var previous *Flag
	for _, word := range before {
		previous = nil
		if strings.HasPrefix(word, "-") {
			name, _, hasValue := strings.Cut(strings.TrimLeft(word, "-"), "=")
			if flag := t.flag(cmd, name, !strings.HasPrefix(word, "--")); flag != nil && flag.Kind != Bool && !hasValue {
				previous = flag
			}
			continue
		}
		if t.hasPrefix(append(path[:len(path):len(path)], word)) {
			path = append(path, word)
			cmd = t.Find(path...)
		}
	}

	var out []string
	switch {
	case previous != nil:
		out = previous.Enum
	case strings.HasPrefix(current, "-"):
		flags := t.Global
		if cmd != nil {
			flags = append(append([]Flag{}, cmd.Flags...), t.Global...)
		}
		for _, flag := range flags {
			if !flag.Hidden {
				out = append(out, "--"+flag.Name)
			}
		}
	default:
		out = t.Children(path)
	}
	var matched []string
	for _, candidate := range out {
		if strings.HasPrefix(candidate, current) {
			matched = append(matched, candidate)
		}
	}
	sort.Strings(matched)
	return matched
}

func (t *Table) flag(cmd *Command, name string, short bool) *Flag {
	var flags []Flag
	if cmd != nil {
		flags = append(flags, cmd.Flags...)
	}
	flags = append(flags, t.Global...)
	for i := range flags {
		if (short && flags[i].Short == name) || (!short && flags[i].Name == name) {
			return &flags[i]
		}
	}
	return nil
}

// CompletionScript is the shell code that asks the program for completions.
func CompletionScript(shell, program string) (string, error) {
	fn := "_" + strings.NewReplacer("-", "_", ".", "_").Replace(program) + "_complete"
	switch shell {
	case "bash":
		return fmt.Sprintf(`%[2]s() {
  local IFS=$'\n'
  COMPREPLY=($(%[1]s __complete "${COMP_WORDS[@]:1:$COMP_CWORD}" 2>/dev/null))
}
complete -o default -F %[2]s %[1]s
`, program, fn), nil
	case "zsh":
		return fmt.Sprintf(`#compdef %[1]s
%[2]s() {
  local -a candidates
  candidates=("${(@f)$(%[1]s __complete "${(@)words[2,CURRENT]}" 2>/dev/null)}")
  compadd -- $candidates
}
compdef %[2]s %[1]s
`, program, fn), nil
	case "fish":
		return fmt.Sprintf(`complete -c %[1]s -f -a '(%[1]s __complete (commandline -opc)[2..-1] (commandline -ct) 2>/dev/null)'
`, program), nil
	}
	return "", fmt.Errorf("no completion for %q: bash, zsh and fish are supported", shell)
}
