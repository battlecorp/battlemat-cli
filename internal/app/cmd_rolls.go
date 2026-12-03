package app

import (
	"strings"

	"github.com/battlecorp/battlemat-cli/internal/api"
	"github.com/battlecorp/battlemat-cli/internal/cli"
	"github.com/battlecorp/battlemat-cli/internal/fail"
)

func rollCommands() []*cli.Command {
	logFlags := []cli.Flag{
		gameFlag(), matFlag(),
		{Name: "show", Kind: cli.Bool, Usage: "Show the roll to everyone at the mat as it is logged"},
		{Name: "as", Value: "<name>", Usage: "The name the log gives the roll (yours)"},
		{Name: "no-log", Kind: cli.Bool, Usage: "Only roll: write nothing to the game's log"},
	}
	commands := []*cli.Command{
		{
			Path: words("roll"), Summary: "Roll dice, and write the result to the game's roll log",
			Help: `The dice are rolled here: the server has no route that rolls. With a game
(--game or BATTLEMAT_GAME) the result is added to its roll log, and with
--show everyone at the mat sees it as it lands. With no game the dice are
only rolled.`,
			Args:     []cli.Arg{{Name: "dice", Usage: "The dice, such as 2d6+3 or d20"}},
			Flags:    logFlags,
			Examples: []string{"battlemat roll 2d6+3", "battlemat roll d20 -g name:Mill --show"},
			Routes:   []string{"POST /games/{game_id}/rolls"}, Scope: "write",
			Handler: handler(func(c *Ctx) error {
				terms, modifier, err := parseDice(c.Inv.Arg("dice"))
				if err != nil {
					return err
				}
				return rollAndLog(c, terms, modifier, formatDice(terms, modifier), nil)
			}),
		},
		{
			Path: words("roll token"), Summary: "Roll one of a token's rolls by name, and log it",
			Args:   []cli.Arg{{Name: "token", Usage: "The token's or the pin's id"}, {Name: "name", Usage: "The roll's name, or the start of it"}},
			Flags:  logFlags,
			Routes: []string{"GET /tokens/{token_id}", "GET /tokens/{token_id}/rolls", "POST /games/{game_id}/rolls"}, Scope: "write",
			Handler: handler(rollToken),
		},
	}
	return append(commands, commandsOf(
		rest{name: "roll list", summary: "Show a game's roll log", method: "GET", route: "/games/{game_id}/rolls",
			query: []field{num("limit", "How many entries (50)"), num("offset", "From which entry")},
			cols:  []Col{{"when", "created_at"}, {"who", "username"}, {"rolled", "roll_expression"}, {"result", "result"}}},
	)...)
}

// rollAndLog rolls the dice and, when there is a game, logs the result.
func rollAndLog(c *Ctx, terms []diceTerm, modifier int, expression string, extra map[string]any) error {
	total, dice := c.rollDice(terms, modifier)
	result := map[string]any{"expression": expression, "dice": dice, "modifier": modifier, "result": total, "logged": false}
	for key, value := range extra {
		result[key] = value
	}
	if c.Inv.Bool("no-log") || c.gameSelector() == "" {
		if c.Inv.Bool("show") {
			return fail.Usagef("--show needs a game to log the roll in")
		}
		return c.Print(result)
	}
	client, err := c.Client()
	if err != nil {
		return err
	}
	gameID, err := c.Game()
	if err != nil {
		return err
	}
	me, err := c.Whoami()
	if err != nil {
		return err
	}
	entry := map[string]any{"user_id": me.UserID, "username": me.Name, "roll_expression": expression, "result": total}
	if c.Inv.Has("as") {
		entry["username"] = c.Inv.String("as")
	}
	if c.Inv.Bool("show") {
		matID, err := c.Mat()
		if err != nil {
			return err
		}
		entry["mat_id"] = matID
		result["shown_at"] = matID
	}
	var logged map[string]any
	if err := client.Post(c, api.Path("/games/{game_id}/rolls", "game_id", gameID), nil, entry, &logged); err != nil {
		return err
	}
	result["logged"], result["game_id"] = true, gameID
	if id := logged["id"]; id != nil {
		result["roll_id"] = id
	}
	return c.Print(result)
}

func rollToken(c *Ctx) error {
	client, err := c.Client()
	if err != nil {
		return err
	}
	var token map[string]any
	if err := client.Get(c, api.Path("/tokens/{token_id}", "token_id", c.Inv.Arg("token")), nil, &token); err != nil {
		return err
	}
	// A token made from a library token keeps its rolls there.
	source := text(token["source_token_id"])
	if source == "" {
		source = text(token["id"])
	}
	var rolls []map[string]any
	if err := client.Get(c, api.Path("/tokens/{token_id}/rolls", "token_id", source), nil, &rolls); err != nil {
		return err
	}
	wanted := strings.ToLower(strings.TrimSpace(c.Inv.Arg("name")))
	var matched []map[string]any
	var names []string
	for _, roll := range rolls {
		name := text(roll["name"])
		names = append(names, name)
		if strings.EqualFold(name, wanted) {
			matched = []map[string]any{roll}
			break
		}
		if strings.HasPrefix(strings.ToLower(name), wanted) {
			matched = append(matched, roll)
		}
	}
	if len(matched) != 1 {
		e := fail.NotFoundf("%q has no roll named %q", text(token["name"]), c.Inv.Arg("name"))
		if len(matched) > 1 {
			e = fail.Usagef("%q has %d rolls that start with %q", text(token["name"]), len(matched), c.Inv.Arg("name"))
		}
		if len(names) > 0 {
			e.Hint = "its rolls: " + strings.Join(names, ", ")
		}
		return e
	}
	roll := matched[0]
	terms := []diceTerm{{count: int(number(roll["num_dice"])), sides: int(number(roll["dice_type"]))}}
	modifier := int(number(roll["modifier"]))
	if terms[0].count < 1 || terms[0].sides < 2 {
		return fail.New(fail.Other, "the roll %q is not one that can be rolled", text(roll["name"]))
	}
	expression := text(roll["name"]) + ": " + formatDice(terms, modifier)
	return rollAndLog(c, terms, modifier, expression, map[string]any{"token": token["name"], "roll": roll["name"]})
}

// number is a decoded JSON number, or 0.
func number(value any) float64 {
	n, _ := value.(float64)
	return n
}
