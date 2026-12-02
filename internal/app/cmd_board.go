package app

import (
	"sort"
	"strings"

	"github.com/battlecorp/battlemat-cli/internal/api"
	"github.com/battlecorp/battlemat-cli/internal/cli"
	"github.com/battlecorp/battlemat-cli/internal/fail"
)

// The board verbs: the everyday changes to what is on a mat. All but
// adding a token and adding a pin are a patch the CLI works out from the
// mat's state, so each takes --dry-run to show that patch instead.

func editFlags(more ...cli.Flag) []cli.Flag {
	return append(more, gameFlag(), matFlag(), dryRunFlag())
}

var allFlag = cli.Flag{Name: "all", Kind: cli.Bool, Usage: "Every piece the name fits, not only one"}

// verb is a board command that runs one operation.
func verb(name, summary, op string, args []cli.Arg, flags []cli.Flag, build func(c *Ctx) (opArgs, error), help string, examples ...string) *cli.Command {
	return &cli.Command{
		Path: words(name), Summary: summary, Help: help, Args: args, Flags: editFlags(flags...), Examples: examples,
		Routes: []string{"GET /mats/{mat_id}", "PATCH /mats/{mat_id}"}, Scope: "write",
		Handler: handler(func(c *Ctx) error {
			args, err := build(c)
			if err != nil {
				return err
			}
			matID, err := c.Mat()
			if err != nil {
				return err
			}
			receipt, err := c.runOps(matID, []opCall{{op, args}})
			if err != nil {
				return err
			}
			return c.Print(receipt)
		}),
	}
}

func boardCommands() []*cli.Command {
	pieceCommands := func(p pieces, listCols []Col) []*cli.Command {
		noun := p.noun
		pieceArg := cli.Arg{Name: noun, Usage: "The " + noun + ": its id, or name:<its name>"}
		return []*cli.Command{
			{
				Path: words("mat " + noun + " list"), Summary: "List the " + noun + "s on a mat",
				Flags: []cli.Flag{gameFlag(), matFlag()}, Routes: []string{"GET /mats/{mat_id}"}, Scope: "read",
				Handler: handler(func(c *Ctx) error { return listPieces(c, p, listCols) }),
			},
			verb("mat "+noun+" move", "Move a "+noun+" to a cell, or by an amount", noun+".move",
				[]cli.Arg{pieceArg, {Name: "to", Optional: true, Usage: "Where to: x,y, the 0-based cell of its top-left corner"}},
				[]cli.Flag{{Name: "by", Value: "<dx,dy>", Usage: "Move by this many cells instead"}, allFlag},
				func(c *Ctx) (opArgs, error) {
					args := opArgs{noun: c.Inv.Arg(noun), "all": c.Inv.Bool("all")}
					if to := c.Inv.Arg("to"); to != "" {
						args["to"] = to
					}
					if c.Inv.Has("by") {
						args["by"] = c.Inv.String("by")
					}
					return args, nil
				}, "",
				"battlemat mat "+noun+" move name:Goblin 5,7", "battlemat mat "+noun+" move name:Goblin --by -1,0 --all"),
			verb("mat "+noun+" remove", "Take a "+noun+" off a mat", noun+".remove",
				[]cli.Arg{pieceArg}, []cli.Flag{allFlag},
				func(c *Ctx) (opArgs, error) { return opArgs{noun: c.Inv.Arg(noun), "all": c.Inv.Bool("all")}, nil },
				"Its metadata (name, description, rolls) is kept, so undoing brings it back whole."),
		}
	}

	commands := pieceCommands(tokenPieces, []Col{{"id", "id"}, {"name", "name"}, {"x", "x"}, {"y", "y"}, {"size", "size"},
		{"hp", "hitPoints"}, {"init", "initiative"}, {"hidden", "isHidden"}, {"active", "isActive"}, {"owner", "owner"}})
	commands = append(commands, pieceCommands(objectPieces, []Col{{"id", "id"}, {"name", "name"}, {"emoji", "emoji"},
		{"x", "x"}, {"y", "y"}, {"size", "size"}, {"hidden", "isHidden"}, {"links to", "linkedMatId"}})...)

	setHelp := func(noun string, fields string) string {
		return "Fields are given as name=value. A value is read as JSON when it is JSON (5, true, null,\n" +
			`["poisoned"]) and as text otherwise; null removes a field. The names: ` + fields + ".\n" +
			"Any other name is written to the " + noun + " as it is."
	}
	commands = append(commands,
		&cli.Command{
			Path: words("mat token set"), Summary: "Change a token on the board: its look, its numbers, whether it is hidden",
			Help: setHelp("token", "name, color, size, icon, hidden, hp, initiative, init_mod, conditions, altitude, owner, active, asset") +
				"\n\nThis changes the piece on the board. Its metadata (the name, hit points and initiative\nmodifier a token starts with) is changed too with --metadata, or with \"token update\".",
			Args: []cli.Arg{{Name: "token", Usage: "The token: its id, or name:<its name>"},
				{Name: "field", Variadic: true, Usage: "Fields to set, as name=value"}},
			Flags:    editFlags(allFlag, cli.Flag{Name: "metadata", Kind: cli.Bool, Usage: "Also write name, hp and init_mod to the token's metadata"}),
			Examples: []string{`battlemat mat token set name:Goblin hp=3 conditions='["prone"]'`, "battlemat mat token set name:Rogue hidden=true"},
			Routes:   []string{"GET /mats/{mat_id}", "PATCH /mats/{mat_id}", "PUT /tokens/{token_id}"}, Scope: "write",
			Handler: handler(setToken),
		},
		verb("mat object set", "Change an object on the board", "object.set",
			[]cli.Arg{{Name: "object", Usage: "The object: its id, or name:<its name>"}, {Name: "field", Variadic: true, Usage: "Fields to set, as name=value"}},
			[]cli.Flag{allFlag},
			func(c *Ctx) (opArgs, error) {
				values, err := parseAssignments(c.Inv.ArgList("field"))
				if err != nil {
					return nil, err
				}
				return opArgs{"object": c.Inv.Arg("object"), "all": c.Inv.Bool("all"), "set": values}, nil
			}, setHelp("object", "name, emoji, size, hidden, asset, linked_mat, trigger"),
			`battlemat mat object set name:Hatch hidden=false`),
		verb("mat object add", "Put a plain object on a mat: an emoji on a cell", "object.add", nil,
			[]cli.Flag{{Name: "at", Value: "<x,y>", Usage: "Its cell: the 0-based top-left corner"},
				{Name: "emoji", Value: "<emoji>", Usage: "What it shows (📍)"},
				{Name: "size", Enum: sizes, Usage: "How large it is"},
				{Name: "name", Value: "<name>", Usage: "Its name, shown on hover"},
				{Name: "hidden", Kind: cli.Bool, Usage: "Hide it from the players"}},
			func(c *Ctx) (opArgs, error) {
				if !c.Inv.Has("at") {
					return nil, fail.Usagef("where? Give --at x,y")
				}
				args := opArgs{"at": c.Inv.String("at"), "hidden": c.Inv.Bool("hidden")}
				for _, name := range []string{"emoji", "size", "name"} {
					if c.Inv.Has(name) {
						args[name] = c.Inv.String(name)
					}
				}
				return args, nil
			}, `A pin, an object with a description, notes, rolls or a trigger, is made with "pin add".`,
			`battlemat mat object add --at 8,8 --emoji 🌲 --size large`),

		&cli.Command{
			Path: words("mat wall list"), Summary: "List the walls on a mat", Flags: []cli.Flag{gameFlag(), matFlag()},
			Routes: []string{"GET /mats/{mat_id}"}, Scope: "read",
			Handler: handler(func(c *Ctx) error {
				return listOrdered(c, "wallsById", "wallOrder", []Col{{"id", "id"}, {"from x", "start.x"}, {"from y", "start.y"}, {"to x", "end.x"}, {"to y", "end.y"}})
			}),
		},
		verb("mat wall add", "Add walls along a path of points", "wall.add",
			[]cli.Arg{{Name: "point", Variadic: true, Usage: "The path's points, as x,y in grid units: two make a wall, more a run of them"}}, nil,
			func(c *Ctx) (opArgs, error) { return opArgs{"points": strings.Join(c.Inv.ArgList("point"), " ")}, nil },
			"Walls block line of sight. Points are corners of cells: 0,0 is the board's top-left corner.",
			"battlemat mat wall add 2,2 8,2 8,6"),
		verb("mat wall remove", "Remove a wall, or with --all every wall", "wall.remove",
			[]cli.Arg{{Name: "wall", Optional: true, Usage: "The wall's id"}}, []cli.Flag{{Name: "all", Kind: cli.Bool, Usage: "Every wall on the mat"}},
			func(c *Ctx) (opArgs, error) { return opArgs{"wall": c.Inv.Arg("wall"), "all": c.Inv.Bool("all")}, nil }, ""),

		&cli.Command{
			Path: words("mat line list"), Summary: "List the marker lines on a mat", Flags: []cli.Flag{gameFlag(), matFlag()},
			Routes: []string{"GET /mats/{mat_id}"}, Scope: "read",
			Handler: handler(func(c *Ctx) error {
				return listOrdered(c, "markersById", "markerOrder", []Col{{"id", "id"}, {"color", "color"}, {"width", "width"}, {"wall", "wall"}, {"points", "points"}})
			}),
		},
		verb("mat line add", "Draw a marker line along a path of points", "line.add",
			[]cli.Arg{{Name: "point", Variadic: true, Usage: "The path's points, as x,y in grid units"}},
			[]cli.Flag{{Name: "color", Value: "<#RRGGBB>", Usage: "Its color (#e53935)"},
				{Name: "width", Kind: cli.Float, Value: "<cells>", Usage: "Its width in cells, above 0 and at most 1 (0.12)"},
				{Name: "wall", Kind: cli.Bool, Usage: "It also blocks line of sight"}},
			func(c *Ctx) (opArgs, error) {
				args := opArgs{"points": strings.Join(c.Inv.ArgList("point"), " "), "wall": c.Inv.Bool("wall")}
				if c.Inv.Has("color") {
					args["color"] = c.Inv.String("color")
				}
				if c.Inv.Has("width") {
					args["width"] = c.Inv.Float("width")
				}
				return args, nil
			}, "", "battlemat mat line add 3,3 6,3 6,7 --color '#33aaff'"),
		verb("mat line remove", "Remove a marker line, or with --all every line", "line.remove",
			[]cli.Arg{{Name: "line", Optional: true, Usage: "The line's id"}}, []cli.Flag{{Name: "all", Kind: cli.Bool, Usage: "Every line on the mat"}},
			func(c *Ctx) (opArgs, error) { return opArgs{"line": c.Inv.Arg("line"), "all": c.Inv.Bool("all")}, nil }, ""),

		&cli.Command{
			Path: words("mat grid"), Summary: "Show a mat's grid, or resize it or change its kind",
			Help: "Without flags the grid is shown.",
			Flags: editFlags(cli.Flag{Name: "rows", Kind: cli.Int, Usage: "Rows of cells, 4 to 128"},
				cli.Flag{Name: "columns", Kind: cli.Int, Usage: "Columns of cells, 4 to 128"},
				cli.Flag{Name: "type", Enum: []string{"square", "hexPointy", "hexFlat"}, Usage: "Squares, or hexes with two sides vertical or horizontal"}),
			Routes: []string{"GET /mats/{mat_id}", "PATCH /mats/{mat_id}"}, Scope: "write",
			Handler: handler(func(c *Ctx) error {
				matID, err := c.Mat()
				if err != nil {
					return err
				}
				args := opArgs{}
				for _, name := range []string{"rows", "columns", "type"} {
					if c.Inv.Has(name) {
						args[name] = c.Inv.String(name)
					}
				}
				if len(args) == 0 {
					_, state, err := fetchMat(c, c.mustClient(), matID, []string{"gridSize", "gridType"})
					if err != nil {
						return err
					}
					kind := text(state["gridType"])
					if kind == "" {
						kind = "square"
					}
					grid, _ := state["gridSize"].(map[string]any)
					return c.Print(map[string]any{"rows": grid["rows"], "columns": grid["columns"], "type": kind})
				}
				receipt, err := c.runOps(matID, []opCall{{"grid.set", args}})
				if err != nil {
					return err
				}
				return c.Print(receipt)
			}),
		},
		&cli.Command{
			Path: words("mat permissions"), Summary: "Show what players may do on a mat, or change it",
			Help: "Without arguments the permissions are shown. They are set as name=true or name=false: tokens\n" +
				"(place tokens), objects (place objects), paint (paint and draw lines), cross-walls (move through\nwalls) and hobo (guests may do all three).",
			Args:  []cli.Arg{{Name: "permission", Optional: true, Variadic: true, Usage: "Permissions to set, as name=true or name=false"}},
			Flags: editFlags(), Routes: []string{"GET /mats/{mat_id}", "PATCH /mats/{mat_id}"}, Scope: "write",
			Examples: []string{"battlemat mat permissions paint=false tokens=false"},
			Handler: handler(func(c *Ctx) error {
				matID, err := c.Mat()
				if err != nil {
					return err
				}
				if len(c.Inv.ArgList("permission")) == 0 {
					_, state, err := fetchMat(c, c.mustClient(), matID, []string{"matPermissions"})
					if err != nil {
						return err
					}
					return c.Print(state["matPermissions"])
				}
				values, err := parseAssignments(c.Inv.ArgList("permission"))
				if err != nil {
					return err
				}
				receipt, err := c.runOps(matID, []opCall{{"permissions.set", opArgs{"set": values}}})
				if err != nil {
					return err
				}
				return c.Print(receipt)
			}),
		},

		&cli.Command{
			Path: words("mat initiative list"), Summary: "Show the turn order: tokens by initiative, as the app orders them",
			Flags: []cli.Flag{gameFlag(), matFlag()}, Routes: []string{"GET /mats/{mat_id}"}, Scope: "read",
			Handler: handler(func(c *Ctx) error {
				matID, err := c.Mat()
				if err != nil {
					return err
				}
				_, state, err := fetchMat(c, c.mustClient(), matID, []string{"tokensById"})
				if err != nil {
					return err
				}
				rows := []any{}
				for _, token := range turnOrder(state) {
					rows = append(rows, map[string]any{"id": text(token["id"]), "name": token["name"],
						"initiative": number(token["initiative"]) + number(token["initiativeModifier"]),
						"roll":       number(token["initiative"]), "modifier": number(token["initiativeModifier"]),
						"active": token["isActive"] == true, "hp": token["hitPoints"]})
				}
				return c.Table(rows, Col{"active", "active"}, Col{"initiative", "initiative"}, Col{"name", "name"}, Col{"hp", "hp"}, Col{"id", "id"})
			}),
		},
		verb("mat initiative set", "Give a token its initiative roll", "initiative.set",
			[]cli.Arg{{Name: "token", Usage: "The token: its id, or name:<its name>"}, {Name: "value", Usage: "What it rolled, before its modifier"}},
			[]cli.Flag{allFlag},
			func(c *Ctx) (opArgs, error) {
				return opArgs{"token": c.Inv.Arg("token"), "value": c.Inv.Arg("value"), "all": c.Inv.Bool("all")}, nil
			}, ""),
		verb("mat initiative roll", "Roll initiative for a token, or with --all for every token", "initiative.roll",
			[]cli.Arg{{Name: "token", Optional: true, Usage: "The token: its id, or name:<its name>"}},
			[]cli.Flag{{Name: "all", Kind: cli.Bool, Usage: "Every token on the mat, or every token the name fits"}},
			func(c *Ctx) (opArgs, error) {
				if c.Inv.Arg("token") == "" && !c.Inv.Bool("all") {
					return nil, fail.Usagef("which token? Name one, or give --all")
				}
				return opArgs{"token": c.Inv.Arg("token"), "all": c.Inv.Bool("all")}, nil
			}, "A d20 is rolled here for each token; its initiative modifier is added by the order."),
		verb("mat initiative next", "Pass the turn to the next token in the order", "initiative.next", nil, nil,
			func(c *Ctx) (opArgs, error) { return opArgs{}, nil }, "With no token active, the first in the order becomes active."),
		verb("mat initiative previous", "Pass the turn back to the token before", "initiative.previous", nil, nil,
			func(c *Ctx) (opArgs, error) { return opArgs{}, nil }, ""),
		verb("mat initiative clear", "End the turn order: no token is active", "initiative.clear", nil,
			[]cli.Flag{{Name: "reset", Kind: cli.Bool, Usage: "Also forget every token's roll and place in the order"}},
			func(c *Ctx) (opArgs, error) { return opArgs{"reset": c.Inv.Bool("reset")}, nil }, ""),

		verb("mat background place", "Place the background image on the grid, when its own grid does not meet the board's edges", "background.place", nil,
			[]cli.Flag{{Name: "x", Kind: cli.Float, Usage: "Its left edge, in cells"}, {Name: "y", Kind: cli.Float, Usage: "Its top edge, in cells"},
				{Name: "width", Kind: cli.Float, Usage: "Its width, in cells"}, {Name: "height", Kind: cli.Float, Usage: "Its height, in cells"}},
			func(c *Ctx) (opArgs, error) {
				args := opArgs{}
				for _, name := range []string{"x", "y", "width", "height"} {
					if !c.Inv.Has(name) {
						return nil, fail.Usagef("a placement needs --x, --y, --width and --height")
					}
					args[name] = c.Inv.Float(name)
				}
				return args, nil
			}, ""),
		verb("mat background fill", "Stretch the background image over the whole grid again", "background.fill", nil, nil,
			func(c *Ctx) (opArgs, error) { return opArgs{}, nil }, ""),

		&cli.Command{
			Path: words("mat token add"), Summary: "Place tokens on a mat, each with its metadata and rolls, as one change",
			Help: `One token is described with flags. Many are read from a file (--file, or - for
stdin): JSON or YAML holding a token, a list of them, or {"tokens": [...]}, each
with the fields the flags name (x, y, name, size, color, hit_points, hidden,
dm_notes, rolls, ...). Up to 50 are placed as one change to the mat: one
revision and one step to undo, made or refused as a whole.`,
			Flags: append([]cli.Flag{
				{Name: "file", Short: "f", Value: "<file>", Usage: "Read the tokens from a file, or - for stdin"},
				{Name: "at", Value: "<x,y>", Usage: "Its cell: the 0-based top-left corner"},
				{Name: "name", Value: "<name>", Usage: "Its name (Token)"},
				{Name: "size", Enum: sizes, Usage: "How large it is"},
				{Name: "color", Value: "<#RRGGBB>", Usage: "Its color (#3498db)"},
				{Name: "icon", Value: "<icon>", Usage: "A letter or one of the app's portraits, when it has no image"},
				{Name: "asset", Value: "<asset>", Usage: "An asset's id for its image"},
				{Name: "owner", Value: "<user>", Usage: "The player it belongs to, who may then move it (you)"},
				{Name: "hidden", Kind: cli.Bool, Usage: "Hide it from the players"},
				{Name: "hp", Kind: cli.Int, Usage: "Hit points (10)"},
				{Name: "initiative", Kind: cli.Int, Usage: "Its initiative roll"},
				{Name: "init-mod", Kind: cli.Int, Usage: "Its initiative modifier"},
				{Name: "condition", Kind: cli.List, Value: "<name>", Usage: "A condition such as poisoned; may be given more than once"},
				{Name: "altitude", Kind: cli.Int, Usage: "Cells above the mat"},
				{Name: "id", Value: "<id>", Usage: "An id of your choosing"},
				{Name: "description", Value: "<text>", Usage: "What players read"},
				{Name: "description-hidden", Kind: cli.Bool, Usage: "Keep the description from the players"},
				{Name: "dm-notes", Value: "<text>", Usage: "Notes only the DM reads"},
				{Name: "source", Value: "<token>", Usage: "A library token of yours it is made from"},
				{Name: "roll", Kind: cli.List, Value: "<name:dice>", Usage: "A roll, as Scimitar:1d6+2; may be given more than once"},
			}, gameFlag(), matFlag()),
			Examples: []string{
				`battlemat mat token add --at 10,12 --name "Goblin Boss" --size large --hp 21 --hidden --roll Scimitar:1d6+2`,
				`battlemat mat token add -f goblins.yaml -m name:Yard -g name:Mill`,
			},
			Routes: []string{"POST /mats/{mat_id}/tokens"}, Scope: "write",
			Handler: handler(addTokens),
		},
		&cli.Command{
			Path: words("pin add"), Summary: "Place a pin on a mat: an object with a description, notes, rolls, a trigger or a link",
			Flags: append([]cli.Flag{
				dataFlag(),
				{Name: "at", Value: "<x,y>", Usage: "Its cell: the 0-based top-left corner"},
				{Name: "name", Value: "<name>", Usage: "Its name"},
				{Name: "emoji", Value: "<emoji>", Usage: "What it shows (📍)"},
				{Name: "size", Enum: sizes, Usage: "How large it is"},
				{Name: "asset", Value: "<asset>", Usage: "An asset's id for its image"},
				{Name: "hidden", Kind: cli.Bool, Usage: "Hide it from the players"},
				{Name: "description", Value: "<text>", Usage: "What players read when they open it"},
				{Name: "description-hidden", Kind: cli.Bool, Usage: "Keep the description from the players"},
				{Name: "dm-notes", Value: "<text>", Usage: "Notes only the DM reads"},
				{Name: "id", Value: "<id>", Usage: "An id of your choosing"},
				{Name: "link", Value: "<mat>", Usage: "The mat it leads to, as --mat takes one"},
				{Name: "trigger", Kind: cli.Bool, Usage: "Alert the DM when a player's token reaches it"},
				{Name: "trigger-radius", Kind: cli.Float, Value: "<cells>", Usage: "A circle of this many cells around it sets it off (its own squares)"},
				{Name: "trigger-crossing", Kind: cli.Bool, Usage: "A token passing through sets it off, not only one stopping there"},
				{Name: "trigger-repeat", Kind: cli.Bool, Usage: "It goes off every time, not once"},
				{Name: "roll", Kind: cli.List, Value: "<name:dice>", Usage: "A roll, as \"Dexterity save:1d20\"; may be given more than once"},
			}, gameFlag(), matFlag()),
			Examples: []string{`battlemat pin add --at 12,7 --name "Pit trap" --hidden --trigger --trigger-crossing --dm-notes "DC 12 Dexterity save or fall 20 ft." --roll "Falling damage:2d6"`},
			Routes:   []string{"POST /mats/{mat_id}/pins"}, Scope: "write",
			Handler: handler(addPin),
		},
		&cli.Command{
			Path: words("mat do"), Summary: "Make many changes to a mat as one: one patch, one revision, one step to undo",
			Help: `Reads operations from a file (--file) or stdin: a JSON or YAML list, or one
JSON object to a line. Each names what to do and gives its arguments:

  {"do": "token.move", "token": "name:Goblin", "to": [5, 7]}
  {"do": "token.set", "token": "name:Goblin", "set": {"hp": 3}}
  {"do": "wall.add", "points": [[2, 2], [8, 2]]}

They are made in order on one copy of the mat's state and sent as one patch,
so they all happen or none does. --list lists the operations.`,
			Flags: editFlags(cli.Flag{Name: "file", Short: "f", Value: "<file>", Usage: "Read the operations from a file (stdin)"},
				cli.Flag{Name: "list", Kind: cli.Bool, Usage: "List the operations there are"}),
			Routes: []string{"GET /mats/{mat_id}", "PATCH /mats/{mat_id}"}, Scope: "write",
			Handler: handler(doOps),
		},
	)
	return commands
}

// mustClient is the client, once a command has already made one.
func (c *Ctx) mustClient() *api.Client {
	client, err := c.Client()
	if err != nil {
		return &api.Client{}
	}
	return client
}

func listPieces(c *Ctx, p pieces, cols []Col) error {
	return listOrdered(c, p.byID, p.order, cols)
}

// listOrdered lists the members of one of a state's maps, in its order.
func listOrdered(c *Ctx, byIDKey, orderKey string, cols []Col) error {
	client, err := c.Client()
	if err != nil {
		return err
	}
	matID, err := c.Mat()
	if err != nil {
		return err
	}
	_, state, err := fetchMat(c, client, matID, []string{byIDKey, orderKey})
	if err != nil {
		return err
	}
	byID, _ := state[byIDKey].(map[string]any)
	rows := []any{}
	seen := map[string]bool{}
	for _, raw := range order(state, orderKey) {
		id := text(raw)
		if item, ok := byID[id]; ok && !seen[id] {
			seen[id] = true
			rows = append(rows, item)
		}
	}
	var rest []string
	for id := range byID {
		if !seen[id] {
			rest = append(rest, id)
		}
	}
	sort.Strings(rest)
	for _, id := range rest {
		rows = append(rows, byID[id])
	}
	return c.Table(rows, cols...)
}

func setToken(c *Ctx) error {
	values, err := parseAssignments(c.Inv.ArgList("field"))
	if err != nil {
		return err
	}
	matID, err := c.Mat()
	if err != nil {
		return err
	}
	receipt, err := c.runOps(matID, []opCall{{"token.set", opArgs{"token": c.Inv.Arg("token"), "all": c.Inv.Bool("all"), "set": values}}})
	if err != nil {
		return err
	}
	if c.Inv.Bool("metadata") && receipt["dry_run"] != true {
		metadata := map[string]any{}
		for from, to := range map[string]string{"name": "name", "hp": "hit_points", "hit_points": "hit_points", "hitPoints": "hit_points",
			"init_mod": "initiative_modifier", "initiative_modifier": "initiative_modifier", "initiativeModifier": "initiative_modifier"} {
			if value, ok := values[from]; ok {
				metadata[to] = value
			}
		}
		ids, _ := receipt["tokens"].([]string)
		if len(metadata) > 0 {
			for _, id := range ids {
				if err := c.mustClient().Put(c, api.Path("/tokens/{token_id}", "token_id", id), nil, metadata, nil); err != nil {
					failure := fail.From(err)
					failure.Message = "the board was changed, but not the metadata of " + id + ": " + failure.Message
					return failure
				}
			}
			receipt["metadata"] = ids
		}
	}
	return c.Print(receipt)
}

// rollsFrom reads --roll flags, each "Name:2d6+3".
func rollsFrom(values []string) ([]any, error) {
	var rolls []any
	for _, value := range values {
		split := strings.LastIndex(value, ":")
		if split <= 0 {
			return nil, fail.Usagef("--roll %q must be a name and dice, as Scimitar:1d6+2", value)
		}
		terms, modifier, err := parseDice(value[split+1:])
		if err != nil {
			return nil, err
		}
		if len(terms) != 1 || terms[0].negative {
			return nil, fail.Usagef("--roll %q: a roll is one kind of die and a modifier, such as 2d6+3", value)
		}
		rolls = append(rolls, map[string]any{"name": strings.TrimSpace(value[:split]),
			"num_dice": terms[0].count, "dice_type": terms[0].sides, "modifier": modifier})
	}
	return rolls, nil
}

func addTokens(c *Ctx) error {
	client, err := c.Client()
	if err != nil {
		return err
	}
	var tokens []map[string]any
	if c.Inv.Has("file") {
		for _, flag := range c.Inv.Command.Flags {
			if c.Inv.Has(flag.Name) && flag.Name != "file" && flag.Name != "game" && flag.Name != "mat" {
				return fail.Usagef("--%s cannot be given with --file: write it in the file", flag.Name)
			}
		}
		data, err := c.ReadFile(c.Inv.String("file"))
		if err != nil {
			return err
		}
		if tokens, err = loadList(data, c.Inv.String("file"), "tokens"); err != nil {
			return err
		}
		for i, token := range tokens {
			// A file may give a place as "at", as the flags do.
			if at, ok := token["at"]; ok {
				x, y, err := pointOf("at", at)
				if err != nil {
					return fail.Usagef("token %d: %v", i+1, err)
				}
				delete(token, "at")
				token["x"], token["y"] = x, y
			}
		}
	} else {
		if !c.Inv.Has("at") {
			return fail.Usagef("where? Give --at x,y, or --file for many tokens")
		}
		x, y, err := parsePoint(c.Inv.String("at"))
		if err != nil {
			return err
		}
		token := map[string]any{"x": x, "y": y}
		for flag, key := range map[string]string{"name": "name", "size": "size", "color": "color", "icon": "icon", "asset": "asset_id",
			"owner": "owner", "id": "id", "description": "description", "dm-notes": "dm_notes", "source": "source_token_id"} {
			if c.Inv.Has(flag) {
				token[key] = c.Inv.String(flag)
			}
		}
		for flag, key := range map[string]string{"hp": "hit_points", "initiative": "initiative", "init-mod": "initiative_modifier", "altitude": "altitude"} {
			if c.Inv.Has(flag) {
				token[key] = c.Inv.Int(flag)
			}
		}
		for flag, key := range map[string]string{"hidden": "hidden", "description-hidden": "description_hidden"} {
			if c.Inv.Has(flag) {
				token[key] = c.Inv.Bool(flag)
			}
		}
		if c.Inv.Has("condition") {
			token["conditions"] = c.Inv.List("condition")
		}
		if c.Inv.Has("roll") {
			rolls, err := rollsFrom(c.Inv.RawList("roll"))
			if err != nil {
				return err
			}
			token["rolls"] = rolls
		}
		tokens = []map[string]any{token}
	}
	if len(tokens) == 0 {
		return fail.Usagef("no tokens were given")
	}
	if len(tokens) > 50 {
		return fail.Invalidf("%d tokens: 50 at most are placed as one change", len(tokens)).WithHint("place them in parts")
	}
	matID, err := c.Mat()
	if err != nil {
		return err
	}
	var answer map[string]any
	if err := client.Post(c, api.Path("/mats/{mat_id}/tokens", "mat_id", matID), nil, map[string]any{"tokens": tokens}, &answer); err != nil {
		return err
	}
	if c.JSONMode() {
		return c.Print(placedReceipt(answer, matID))
	}
	placed, _ := answer["tokens"].([]any)
	rows := make([]any, 0, len(placed))
	for _, entry := range placed {
		if object, ok := entry.(map[string]any); ok {
			rows = append(rows, object["token"])
		}
	}
	c.Notef("placed %d at revision %s", len(rows), text(answer["revision"]))
	return c.Table(rows, Col{"id", "id"}, Col{"name", "name"}, Col{"x", "x"}, Col{"y", "y"}, Col{"size", "size"}, Col{"hp", "hitPoints"})
}

// placedReceipt is what placing tokens answers, made short: the mat's
// revision and each token's id, name and place, not everything about it.
func placedReceipt(answer map[string]any, matID string) map[string]any {
	receipt := map[string]any{"id": matID, "revision": answer["revision"]}
	tokens := []any{}
	placed, _ := answer["tokens"].([]any)
	for _, entry := range placed {
		object, _ := entry.(map[string]any)
		token, _ := object["token"].(map[string]any)
		if token == nil {
			continue
		}
		rolls, _ := object["rolls"].([]any)
		tokens = append(tokens, map[string]any{"id": text(token["id"]), "name": token["name"], "x": token["x"], "y": token["y"], "rolls": len(rolls)})
	}
	receipt["tokens"] = tokens
	if patch, ok := answer["patch"]; ok {
		receipt["patch"] = patch
	}
	return receipt
}

func addPin(c *Ctx) error {
	client, err := c.Client()
	if err != nil {
		return err
	}
	pin := map[string]any{}
	if c.Inv.Has("data") {
		if err := c.ReadJSON(c.Inv.String("data"), &pin); err != nil {
			return fail.Usagef("--data: %v", err)
		}
	}
	if c.Inv.Has("at") {
		x, y, err := parsePoint(c.Inv.String("at"))
		if err != nil {
			return err
		}
		pin["x"], pin["y"] = x, y
	}
	if _, ok := pin["x"]; !ok {
		return fail.Usagef("where? Give --at x,y")
	}
	for flag, key := range map[string]string{"name": "name", "emoji": "emoji", "size": "size", "asset": "asset_id", "description": "description",
		"dm-notes": "dm_notes", "id": "id"} {
		if c.Inv.Has(flag) {
			pin[key] = c.Inv.String(flag)
		}
	}
	for flag, key := range map[string]string{"hidden": "hidden", "description-hidden": "description_hidden"} {
		if c.Inv.Has(flag) {
			pin[key] = c.Inv.Bool(flag)
		}
	}
	if c.Inv.Bool("trigger") || c.Inv.Has("trigger-radius") || c.Inv.Bool("trigger-crossing") || c.Inv.Bool("trigger-repeat") {
		trigger := map[string]any{"radius": 0, "crossing": c.Inv.Bool("trigger-crossing"), "repeat": c.Inv.Bool("trigger-repeat")}
		if c.Inv.Has("trigger-radius") {
			trigger["radius"] = c.Inv.Float("trigger-radius")
		}
		pin["trigger"] = trigger
	}
	if c.Inv.Has("roll") {
		rolls, err := rollsFrom(c.Inv.RawList("roll"))
		if err != nil {
			return err
		}
		pin["rolls"] = rolls
	}
	if c.Inv.Has("link") {
		linked, err := c.resolveMat(c.Inv.String("link"))
		if err != nil {
			return err
		}
		pin["linked_mat_id"] = linked
	}
	matID, err := c.Mat()
	if err != nil {
		return err
	}
	var answer map[string]any
	if err := client.Post(c, api.Path("/mats/{mat_id}/pins", "mat_id", matID), nil, pin, &answer); err != nil {
		return err
	}
	placed, _ := answer["object"].(map[string]any)
	rolls, _ := answer["rolls"].([]any)
	return c.Print(map[string]any{"id": matID, "revision": answer["revision"],
		"pin": map[string]any{"id": text(placed["id"]), "name": placed["name"], "x": placed["x"], "y": placed["y"], "rolls": len(rolls)}})
}

func doOps(c *Ctx) error {
	if c.Inv.Bool("list") {
		rows := []any{}
		for _, name := range sortedOps() {
			rows = append(rows, map[string]any{"do": name, "what": boardOps[name].summary})
		}
		return c.Table(rows, Col{"do", "do"}, Col{"what", "what"})
	}
	source := "-"
	if c.Inv.Has("file") {
		source = c.Inv.String("file")
	}
	data, err := c.ReadFile(source)
	if err != nil {
		return err
	}
	entries, err := loadList(data, source, "operations")
	if err != nil {
		return err
	}
	if len(entries) == 0 {
		return fail.Usagef("no operations were given")
	}
	calls := make([]opCall, 0, len(entries))
	for i, entry := range entries {
		name := text(entry["do"])
		if name == "" {
			return fail.Usagef("operation %d does not say what to do: give \"do\"", i+1)
		}
		args := opArgs{}
		for key, value := range entry {
			if key != "do" {
				args[key] = value
			}
		}
		calls = append(calls, opCall{name, args})
	}
	matID, err := c.Mat()
	if err != nil {
		return err
	}
	receipt, err := c.runOps(matID, calls)
	if err != nil {
		return err
	}
	receipt["done"] = len(calls)
	return c.Print(receipt)
}

func sortedOps() []string {
	names := make([]string, 0, len(boardOps))
	for name := range boardOps {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
