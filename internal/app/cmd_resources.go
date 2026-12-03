package app

import (
	"strings"

	"github.com/battlecorp/battlemat-cli/internal/api"
	"github.com/battlecorp/battlemat-cli/internal/cli"
	"github.com/battlecorp/battlemat-cli/internal/fail"
)

// The resource commands: one per route, each a request and its answer.

var detailsFields = []field{
	str("name", "Its name, 1 to 100 characters"),
	str("description", "What everyone at the table reads. Blank clears it"),
	str("dm-notes", "Notes only the DM reads. Blank clears them"),
	strAs("image", "image_asset_id", "An asset's id for its picture, or none to remove it"),
}

// noneIsNull turns the word "none" into null for a body field, so that a
// flag can clear what it sets.
func noneIsNull(keys ...string) func(*Ctx, *api.Request) error {
	return func(c *Ctx, req *api.Request) error {
		body, _ := req.Body.(map[string]any)
		for _, key := range keys {
			if value, ok := body[key].(string); ok && (value == "none" || value == "null") {
				body[key] = nil
			}
		}
		return nil
	}
}

func commandsOf(entries ...rest) []*cli.Command {
	out := make([]*cli.Command, 0, len(entries))
	for _, entry := range entries {
		out = append(out, entry.command())
	}
	return out
}

func gameCommands() []*cli.Command {
	gameCols := []Col{{"id", "id"}, {"name", "name"}, {"dm", "user_name"}, {"active mat", "active_mat_id"}}
	commands := commandsOf(
		rest{name: "game list", summary: "List the games you run and the games you play in",
			method: "GET", route: "/users/{user_id}/accessible-games", cols: gameCols,
			covers:     []string{"GET /users/{user_id}/accessible-games", "GET /users/{user_id}/games"},
			extraFlags: []cli.Flag{{Name: "owned", Kind: cli.Bool, Usage: "Only the games you run"}},
			before: func(c *Ctx, req *api.Request) error {
				if c.Inv.Bool("owned") {
					req.Path = strings.TrimSuffix(req.Path, "/accessible-games") + "/games"
				}
				return nil
			}},
		rest{name: "game create", summary: "Make a game", method: "POST", route: "/games",
			args:     []cli.Arg{{Name: "name", Usage: "The game's name"}},
			examples: []string{`battlemat game create "The Sunken Shrine"`},
			before: func(c *Ctx, req *api.Request) error {
				req.Query.Set("name", c.Inv.Arg("name"))
				return nil
			}},
		rest{name: "game show", summary: "Show a game: its active mat, settings, description and, for the DM, notes",
			method: "GET", route: "/games/{game_id}", positional: "game"},
		rest{name: "game delete", summary: "Delete a game and everything in it", method: "DELETE", route: "/games/{game_id}",
			positional: "game", destructive: true, confirm: "Delete the game %s, with its mats and everything on them?"},
		rest{name: "game details", summary: "Show a game's name, description, DM notes and image, with their version",
			method: "GET", route: "/games/{game_id}/details", positional: "game"},
		rest{name: "game update", summary: "Change a game's name, description, DM notes or image",
			help:   "A field left out stays as it is. Read the details first and pass their version as --if-match when you build on what is there.",
			method: "PUT", route: "/games/{game_id}/details", body: detailsFields, rawBody: true, ifMatch: true,
			positional: "game", before: noneIsNull("image_asset_id"),
			examples: []string{`battlemat game update -g name:Shrine --description "The village priest has vanished."`}},
	)

	commands = append(commands, &cli.Command{
		Path: words("game settings"), Summary: "Show a game's settings, or change them",
		Help:   "Without --snap-to-grid the settings are shown.",
		Args:   []cli.Arg{{Name: "game", Optional: true, Usage: "The game, as --game takes it"}},
		Flags:  []cli.Flag{gameFlag(), {Name: "snap-to-grid", Enum: []string{"on", "off"}, Value: "<on|off>", Usage: "Whether pieces land on whole cells"}},
		Routes: []string{"GET /games/{game_id}", "PUT /games/{game_id}/settings"}, Scope: "write",
		Handler: handler(func(c *Ctx) error {
			client, err := c.Client()
			if err != nil {
				return err
			}
			gameID, err := c.Game()
			if err != nil {
				return err
			}
			if !c.Inv.Has("snap-to-grid") {
				var game map[string]any
				if err := client.Get(c, api.Path("/games/{game_id}", "game_id", gameID), nil, &game); err != nil {
					return err
				}
				return c.Print(game["settings"])
			}
			var settings any
			body := map[string]any{"snapToGrid": c.Inv.String("snap-to-grid") == "on"}
			if err := client.Put(c, api.Path("/games/{game_id}/settings", "game_id", gameID), nil, body, &settings); err != nil {
				return err
			}
			return c.Print(settings)
		}),
	})
	return commands
}

func matCommands() []*cli.Command {
	return commandsOf(
		rest{name: "mat list", summary: "List a game's mats", method: "GET", route: "/games/{game_id}/mats",
			cols: []Col{{"id", "id"}, {"name", "name"}, {"background", "background_asset_id"}}},
		rest{name: "mat create", summary: "Make a mat in a game", method: "POST", route: "/games/{game_id}/mats",
			args:       []cli.Arg{{Name: "name", Usage: "The mat's name"}},
			query:      []field{num("rows", "Rows of cells, 4 to 128 (48)"), num("columns", "Columns of cells, 4 to 128 (48)")},
			extraFlags: []cli.Flag{{Name: "activate", Kind: cli.Bool, Usage: "Make it the game's active mat"}},
			covers:     []string{"POST /games/{game_id}/mats", "PUT /games/{game_id}/active-mat/{mat_id}"},
			examples:   []string{`battlemat mat create "Mill yard" -g name:Mill --rows 20 --columns 30 --activate`},
			before: func(c *Ctx, req *api.Request) error {
				req.Query.Set("name", c.Inv.Arg("name"))
				return nil
			},
			after: func(c *Ctx, answer any) (any, error) {
				mat, _ := answer.(map[string]any)
				if mat == nil {
					return answer, nil
				}
				// A new mat's state is empty but for its grid: the receipt
				// says the grid and leaves the state to "mat show".
				if state, ok := mat["data"].(map[string]any); ok {
					mat["grid"] = state["gridSize"]
					delete(mat, "data")
				}
				if !c.Inv.Bool("activate") {
					return mat, nil
				}
				path := api.Path("/games/{game_id}/active-mat/{mat_id}", "game_id", text(mat["game_id"]), "mat_id", text(mat["id"]))
				if err := c.client.Put(c, path, nil, nil, nil); err != nil {
					return nil, err
				}
				mat["active"] = true
				return mat, nil
			}},
		rest{name: "mat delete", summary: "Delete a mat and everything on it", method: "DELETE", route: "/mats/{mat_id}",
			positional: "mat", destructive: true, confirm: "Delete the mat %s and everything on it?"},
		rest{name: "mat details", summary: "Show a mat's name, description, DM notes and image, with their version",
			method: "GET", route: "/mats/{mat_id}/details", positional: "mat"},
		rest{name: "mat update", summary: "Change a mat's name, description, DM notes or image",
			help:   "A field left out stays as it is. Read the details first and pass their version as --if-match when you build on what is there.",
			method: "PUT", route: "/mats/{mat_id}/details", body: detailsFields, rawBody: true, ifMatch: true,
			positional: "mat", before: noneIsNull("image_asset_id")},
		rest{name: "mat activate", summary: "Make a mat the game's active mat: the one the table is at",
			method: "PUT", route: "/games/{game_id}/active-mat/{mat_id}", positional: "mat"},
		rest{name: "mat deactivate", summary: "Leave the game with no active mat", method: "PUT",
			route: "/games/{game_id}/active-mat/none", covers: []string{"PUT /games/{game_id}/active-mat/{mat_id}"}},
	)
}

func tokenCommands() []*cli.Command {
	metadata := []field{
		str("name", "Its name"),
		str("description", "What players read; rolls are found in it"),
		str("dm-notes", "Notes only the DM reads"),
		field{flag: cli.Flag{Name: "hp", Kind: cli.Int, Usage: "Hit points"}, key: "hit_points"},
		field{flag: cli.Flag{Name: "init-mod", Kind: cli.Int, Usage: "Initiative modifier"}, key: "initiative_modifier"},
		strAs("asset", "asset_id", "An asset's id for its image, or none"),
		strAs("source", "source_token_id", "The library token it was made from"),
	}
	hidden := field{flag: cli.Flag{Name: "hidden", Enum: []string{"true", "false"}, Value: "<true|false>",
		Usage: "Keep its description from the players"}}
	hiddenIsBool := func(c *Ctx, req *api.Request) error {
		body, _ := req.Body.(map[string]any)
		if value, ok := body["hidden"].(string); ok {
			body["hidden"] = value == "true"
		}
		return noneIsNull("asset_id", "source_token_id")(c, req)
	}
	rollFields := []field{
		str("name", "The roll's name, such as Scimitar"),
		strAs("dice", "dice", "The dice, such as 2d6+3").shown("<NdS+M>"),
	}
	// rollBody turns --dice 2d6+3 into the three numbers the route takes.
	rollBody := func(c *Ctx, req *api.Request) error {
		body, _ := req.Body.(map[string]any)
		if dice, ok := body["dice"].(string); ok {
			delete(body, "dice")
			terms, modifier, err := parseDice(dice)
			if err != nil {
				return err
			}
			if len(terms) != 1 {
				return fail.Usagef("a roll is one kind of die and a modifier, such as 2d6+3")
			}
			body["num_dice"], body["dice_type"], body["modifier"] = terms[0].count, terms[0].sides, modifier
		}
		for _, key := range []string{"name", "num_dice", "dice_type"} {
			if _, ok := body[key]; !ok {
				return fail.Usagef("a roll needs --name and --dice")
			}
		}
		return nil
	}

	return commandsOf(
		rest{name: "token list", summary: "List your library tokens", method: "GET", route: "/users/{user_id}/tokens",
			cols: []Col{{"id", "id"}, {"name", "name"}, {"hp", "hit_points"}, {"description", "description"}}},
		rest{name: "token create", summary: "Make a token's metadata: a library token, or with --mat a mat's",
			help: `This makes the token's name, description, notes and numbers, not a piece on
the board: "mat token add" places a token with its metadata in one step, and
"pin add" a pin. Use this for library tokens, and for building a piece step
by step.`,
			method: "POST", route: "/tokens", rawBody: true,
			body: append(append([]field{}, metadata...), hidden, strAs("id", "id", "A mat token's id, when you choose it")),
			extraFlags: []cli.Flag{
				{Name: "mat", Short: "m", Value: "<mat>", Usage: "Make it a token of this mat rather than of your library"},
				gameFlag(),
				{Name: "object", Kind: cli.Bool, Usage: "It is a pin's metadata, not a token's"},
			},
			before: func(c *Ctx, req *api.Request) error {
				body, _ := req.Body.(map[string]any)
				if _, ok := body["entity_type"]; !ok {
					body["entity_type"] = "token"
				}
				if c.Inv.Bool("object") {
					body["entity_type"] = "object"
				}
				if c.Inv.Has("mat") {
					matID, err := c.resolveMat(c.Inv.String("mat"))
					if err != nil {
						return err
					}
					req.Query.Set("mat_id", matID)
				}
				return hiddenIsBool(c, req)
			}},
		rest{name: "token show", summary: "Show a token's or a pin's metadata", method: "GET", route: "/tokens/{token_id}"},
		rest{name: "token update", summary: "Change a token's or a pin's metadata", method: "PUT", route: "/tokens/{token_id}",
			help: "A field left out stays as it is. This is the metadata; a piece's place and look on the board are changed with \"mat token set\".",
			body: append(append([]field{}, metadata...), hidden), rawBody: true, before: hiddenIsBool},
		rest{name: "token delete", summary: "Delete a token's or a pin's metadata", method: "DELETE", route: "/tokens/{token_id}",
			destructive: true, confirm: "Delete the token's metadata and rolls?"},
		rest{name: "token roll list", summary: "List a token's rolls: what it can roll, not what was rolled",
			method: "GET", route: "/tokens/{token_id}/rolls",
			cols: []Col{{"id", "id"}, {"name", "name"}, {"dice", "num_dice"}, {"d", "dice_type"}, {"modifier", "modifier"}, {"by hand", "manual"}}},
		rest{name: "token roll add", summary: "Give a token a roll", method: "POST", route: "/tokens/{token_id}/rolls",
			body: rollFields, rawBody: true, before: rollBody,
			examples: []string{`battlemat token roll add <token> --name Scimitar --dice 1d6+2`}},
		rest{name: "token roll update", summary: "Rewrite one of a token's rolls", method: "PUT",
			route: "/tokens/{token_id}/rolls/{roll_id}", body: rollFields, rawBody: true, before: rollBody},
		rest{name: "token roll remove", summary: "Take a roll from a token", method: "DELETE",
			route: "/tokens/{token_id}/rolls/{roll_id}"},
		rest{name: "token roll prepare", summary: "Have the server find the rolls in a token's description again",
			method: "POST", route: "/tokens/{token_id}/roll-preparation"},
		rest{name: "token roll status", summary: "Show how finding a token's rolls is going",
			method: "GET", route: "/tokens/{token_id}/roll-preparation"},
	)
}

func adventureCommands() []*cli.Command {
	publish := []field{
		str("title", "Its title"),
		str("summary", "A line about it"),
		str("description", "What it is, at length"),
		str("slug", "The last part of its address"),
		strAs("license", "license_id", "The license it is shared under"),
		str("license-text", "The license's text, for a license of your own"),
		str("license-url", "Where the license is"),
		str("attribution", "The credit line the license asks for"),
		str("source-url", "Where it came from"),
		list("system", "A game system it is for; may be given more than once").as("game_systems"),
		enum("status", "Where it stands", "draft", "pending", "listed", "unlisted"),
		str("review-note", "A note for the reviewer"),
		boolean("rights-confirmed", "You have the right to share everything in it"),
	}
	return commandsOf(
		rest{name: "adventure list", summary: "List the adventures in the catalog", method: "GET", route: "/adventures",
			query: []field{str("system", "Only this game system"), enum("sort", "Their order", "newest", "popular", "title"),
				num("limit", "How many"), num("offset", "From which")},
			listKey: "adventures", cols: []Col{{"slug", "slug"}, {"title", "title"}, {"summary", "summary"}}},
		rest{name: "adventure show", summary: "Show an adventure", method: "GET", route: "/adventures/{adventure}",
			argUsage: map[string]string{"adventure": "The adventure's slug or id"}},
		rest{name: "adventure clone", summary: "Start a game of your own from an adventure", method: "POST",
			route: "/adventures/{adventure}/clone", query: []field{str("name", "The new game's name")}},
		rest{name: "adventure publish", summary: "Publish a game as an adventure", method: "POST", route: "/adventures",
			help: "The game is --game. A new adventure is a draft until its status says otherwise.",
			body: publish, rawBody: true, extraFlags: []cli.Flag{gameFlag()},
			before: func(c *Ctx, req *api.Request) error {
				body, _ := req.Body.(map[string]any)
				if _, ok := body["game_id"]; !ok || c.Inv.Has("game") {
					gameID, err := c.Game()
					if err != nil {
						return err
					}
					body["game_id"] = gameID
				}
				return nil
			}},
		rest{name: "adventure update", summary: "Change an adventure's listing", method: "PUT", route: "/adventures/{adventure}",
			body: append(append([]field{}, publish...), str("if-revision", "Refuse the change unless this is still its revision")), rawBody: true},
		rest{name: "adventure new-version", summary: "Publish the game as it is now as the adventure's new version",
			method: "POST", route: "/adventures/{adventure}/versions"},
		rest{name: "adventure delete", summary: "Take an adventure down for good", method: "DELETE", route: "/adventures/{adventure}",
			destructive: true, confirm: "Delete the adventure?"},
		rest{name: "adventure check", summary: "Say what stands between a game and publishing it", method: "GET",
			route: "/games/{game_id}/adventure-check"},
		rest{name: "adventure published", summary: "List the adventures published from a game", method: "GET",
			route: "/games/{game_id}/adventures", listKey: "adventures", cols: []Col{{"slug", "slug"}, {"title", "title"}, {"status", "status"}}},
	)
}

func peopleCommands() []*cli.Command {
	commands := commandsOf(
		rest{name: "player list", summary: "List a game's players", method: "GET", route: "/games/{game_id}/players",
			cols: []Col{{"id", "id"}, {"name", "name"}}},
		rest{name: "player add", summary: "Let a user into a game as a player", method: "POST", route: "/games/{game_id}/players",
			args: []cli.Arg{{Name: "player", Usage: "The user's id"}},
			before: func(c *Ctx, req *api.Request) error {
				req.Query.Set("player_id", c.Inv.Arg("player"))
				return nil
			}},
		rest{name: "player remove", summary: "Take a player out of a game", method: "DELETE",
			route: "/games/{game_id}/players/{player_id}", argUsage: map[string]string{"player": "The user's id"}},
		rest{name: "guest remove", summary: "Take a guest out of a game", method: "DELETE",
			route: "/games/{game_id}/guests/{guest_id}"},
		rest{name: "user show", summary: "Show your account", method: "GET", route: "/users/me",
			covers: []string{"GET /users/me", "GET /users/{user_id}"}},
		rest{name: "user usage", summary: "Show how many image generations you have left this month", method: "GET",
			route: "/users/me/image-generation-usage"},
		rest{name: "user subscription", summary: "Show your subscription", method: "GET", route: "/users/me/subscription"},
	)
	return append(commands, &cli.Command{
		Path: words("guest access"), Summary: "Show whether guests may join a game without an account, or change it",
		Help: "Without --on or --off the setting is shown.",
		Flags: []cli.Flag{gameFlag(), {Name: "on", Kind: cli.Bool, Usage: "Let guests in"}, {Name: "off", Kind: cli.Bool, Usage: "Keep guests out"},
			{Name: "code", Value: "<code>", Usage: "The code guests must give, or none for no code"}},
		Routes: []string{"GET /games/{game_id}/guest-access", "PUT /games/{game_id}/guest-access"}, Scope: "write",
		Handler: handler(func(c *Ctx) error {
			client, err := c.Client()
			if err != nil {
				return err
			}
			gameID, err := c.Game()
			if err != nil {
				return err
			}
			path := api.Path("/games/{game_id}/guest-access", "game_id", gameID)
			var answer any
			if !c.Inv.Has("on") && !c.Inv.Has("off") && !c.Inv.Has("code") {
				if err := client.Get(c, path, nil, &answer); err != nil {
					return err
				}
				return c.Print(answer)
			}
			if c.Inv.Bool("on") && c.Inv.Bool("off") {
				return fail.Usagef("--on and --off cannot both be given")
			}
			body := map[string]any{"enabled": !c.Inv.Bool("off")}
			if !c.Inv.Has("on") && !c.Inv.Has("off") {
				var current map[string]any
				if err := client.Get(c, path, nil, &current); err != nil {
					return err
				}
				body["enabled"] = current["enabled"] == true
			}
			if c.Inv.Has("code") {
				body["access_code"] = c.Inv.String("code")
				if code := c.Inv.String("code"); code == "none" || code == "" {
					body["access_code"] = nil
				}
			}
			if err := client.Put(c, path, nil, body, &answer); err != nil {
				return err
			}
			return c.Print(answer)
		}),
	})
}
