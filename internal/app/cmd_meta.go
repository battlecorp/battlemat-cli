package app

import (
	"io"
	"runtime"
	"strings"

	"github.com/battlecorp/battlemat-cli/internal/api"
	"github.com/battlecorp/battlemat-cli/internal/cli"
	"github.com/battlecorp/battlemat-cli/internal/docs"
	"github.com/battlecorp/battlemat-cli/internal/fail"
)

// The commands by which the CLI explains itself.

func metaCommands() []*cli.Command {
	return []*cli.Command{
		{
			Path: words("commands"), Summary: "List every command, for a person or as JSON for a program",
			Help: "With --json (or when piped) the answer is the catalog: each command with its arguments, flags, the routes it uses and the scope it needs.",
			Handler: handler(func(c *Ctx) error {
				table := c.Table_()
				if c.JSONMode() {
					return c.Print(map[string]any{"program": c.Program, "version": c.Version,
						"flags": table.GlobalCatalog(), "commands": table.Catalog()})
				}
				rows := []any{}
				for _, entry := range table.Catalog() {
					rows = append(rows, map[string]any{"command": entry.Command, "summary": entry.Summary})
				}
				return c.Table(rows, Col{"command", "command"}, Col{"what it does", "summary"})
			}),
		},
		{
			Path: words("schema"), Summary: "Print a schema: mat-state, game-document or operations",
			Help: `mat-state is the JSON Schema of a mat's state: what "mat show --state" prints
and patches change. game-document is the schema of the file "game import"
reads. operations lists what "mat do" can do.`,
			Args: []cli.Arg{{Name: "name", Optional: true, Usage: "mat-state, game-document or operations"}},
			Handler: handler(func(c *Ctx) error {
				switch c.Inv.Arg("name") {
				case "":
					return c.Table([]any{
						map[string]any{"name": "mat-state", "what": "The JSON Schema of a mat's state"},
						map[string]any{"name": "game-document", "what": "The JSON Schema of the file \"game import\" reads"},
						map[string]any{"name": "operations", "what": "What \"mat do\" can do"},
					}, Col{"name", "name"}, Col{"what", "what"})
				case "mat-state":
					_, err := io.WriteString(c.Stdout, docs.MatState)
					return err
				case "game-document":
					_, err := io.WriteString(c.Stdout, docs.GameDocument)
					return err
				case "operations":
					rows := []any{}
					for _, name := range sortedOps() {
						rows = append(rows, map[string]any{"do": name, "what": boardOps[name].summary})
					}
					return c.Table(rows, Col{"do", "do"}, Col{"what", "what"})
				}
				return fail.NotFoundf("there is no schema %q: mat-state, game-document and operations are", c.Inv.Arg("name"))
			}),
		},
		{
			Path: words("skill"), Summary: "Print the guide to this CLI for agents, or with --api the server's guide to its API",
			Flags:  []cli.Flag{{Name: "api", Kind: cli.Bool, Usage: "Print the server's guide to the HTTP API instead"}},
			Routes: []string{"GET /skill.md"},
			Handler: handler(func(c *Ctx) error {
				if !c.Inv.Bool("api") {
					_, err := io.WriteString(c.Stdout, strings.ReplaceAll(docs.Skill, "{{program}}", "battlemat"))
					return err
				}
				client, err := c.AnonymousClient()
				if err != nil {
					return err
				}
				resp, err := client.Do(c, api.Request{Method: "GET", Path: "/skill.md", NoAuth: true, Header: map[string][]string{"Accept": {"text/markdown, */*"}}})
				if err != nil {
					return err
				}
				_, err = c.Stdout.Write(resp.Body)
				return err
			}),
		},
		{
			Path: words("version"), Summary: "Print the CLI's version, and with --server the server's",
			Flags:  []cli.Flag{{Name: "server", Kind: cli.Bool, Usage: "Also ask the server for its version"}},
			Routes: []string{"GET /health"},
			Handler: handler(func(c *Ctx) error {
				out := map[string]any{"version": c.Version, "go": runtime.Version(), "os": runtime.GOOS, "arch": runtime.GOARCH}
				if c.Inv.Bool("server") {
					client, err := c.Client()
					if err != nil {
						return err
					}
					var health map[string]any
					if err := client.Get(c, "/health", nil, &health); err != nil {
						return err
					}
					out["server"] = map[string]any{"url": client.BaseURL, "version": health["app_version"]}
				}
				if c.JSONMode() {
					return c.Print(out)
				}
				_, err := io.WriteString(c.Stdout, c.Program+" "+c.Version+"\n")
				if server, ok := out["server"].(map[string]any); ok && err == nil {
					_, err = io.WriteString(c.Stdout, "server "+text(server["version"])+" at "+text(server["url"])+"\n")
				}
				return err
			}),
		},
		{
			Path: words("completion"), Summary: "Print the shell code that completes commands: bash, zsh or fish",
			Help: "Load it from your shell's start-up file, such as: eval \"$(battlemat completion bash)\"",
			Args: []cli.Arg{{Name: "shell", Usage: "bash, zsh or fish"}},
			Handler: handler(func(c *Ctx) error {
				script, err := cli.CompletionScript(c.Inv.Arg("shell"), c.Program)
				if err != nil {
					return fail.Usagef("%v", err)
				}
				_, err = io.WriteString(c.Stdout, script)
				return err
			}),
		},
		{
			Path: words("help"), Summary: "Show help for a command",
			Args: []cli.Arg{{Name: "command", Optional: true, Variadic: true, Usage: "The command's words"}},
			Handler: handler(func(c *Ctx) error {
				path := c.Inv.ArgList("command")
				table := c.Table_()
				if len(path) > 0 && table.Find(path...) == nil && len(table.Children(path)) == 0 {
					return fail.Usagef("there is no command %q", strings.Join(path, " "))
				}
				table.WriteHelp(c.Stdout, path)
				return nil
			}),
		},
	}
}

// Table_ is the command table, from a command's context.
func (c *Ctx) Table_() *cli.Table { return c.App.Table() }
