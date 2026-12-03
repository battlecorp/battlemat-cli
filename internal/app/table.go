package app

import (
	"strings"

	"github.com/battlecorp/battlemat-cli/internal/cli"
)

// Table is the command table: every command the CLI has. Help, completion,
// the catalog, the MCP tools and the route coverage test are all made from
// it, so a command is described once, here.
func (a *App) Table() *cli.Table {
	if a.table != nil {
		return a.table
	}
	table := &cli.Table{
		Program: a.Program,
		Summary: "battlemat (bm) is the command line interface for https://battlemat.app.",
		Global: []cli.Flag{
			{Name: "json", Kind: cli.Bool, Usage: "Write results as JSON (the default when the output is not a terminal)"},
			{Name: "pretty", Kind: cli.Bool, Usage: "Indent JSON output"},
			{Name: "quiet", Short: "q", Kind: cli.Bool, Usage: "Write no notes to stderr"},
			{Name: "yes", Short: "y", Kind: cli.Bool, Usage: "Do not ask before a destructive command"},
			{Name: "profile", Value: "<name>", Usage: "Use this stored profile", Env: "BATTLEMAT_PROFILE"},
			{Name: "url", Value: "<address>", Usage: "The server to talk to", Env: "BATTLEMAT_URL"},
			{Name: "timeout", Kind: cli.Float, Value: "<seconds>", Usage: "How long to wait for each answer (60)"},
		},
	}
	for _, group := range [][]*cli.Command{
		authCommands(), gameCommands(), matCommands(), stateCommands(), boardCommands(), overlayCommands(),
		tokenCommands(), rollCommands(), assetCommands(), adventureCommands(), peopleCommands(),
		authoringCommands(), liveCommands(), rawCommands(), metaCommands(), mcpCommands(),
	} {
		table.Commands = append(table.Commands, group...)
	}
	a.table = table
	return table
}

// words splits a command's name into its path.
func words(name string) []string { return strings.Fields(name) }

// Flags shared by many commands.

func gameFlag() cli.Flag {
	return cli.Flag{Name: "game", Short: "g", Value: "<game>", Env: "BATTLEMAT_GAME",
		Usage: "The game: its id, or name:<its name>"}
}

func matFlag() cli.Flag {
	return cli.Flag{Name: "mat", Short: "m", Value: "<mat>", Env: "BATTLEMAT_MAT",
		Usage: "The mat: its id, name:<its name>, or active for the game's active mat (the default)"}
}

func dataFlag() cli.Flag {
	return cli.Flag{Name: "data", Short: "d", Value: "<json>",
		Usage: "The request body as JSON: the text itself, @file, or - for stdin. Other flags set fields on top of it"}
}

func dryRunFlag() cli.Flag {
	return cli.Flag{Name: "dry-run", Kind: cli.Bool, Usage: "Show the patch that would be sent, and send nothing"}
}

// handler makes a command's Handler from a function of the context.
func handler(run func(c *Ctx) error) any { return run }
