package app

import (
	"fmt"
	"sort"
	"strings"

	"github.com/battlecorp/battlemat-cli/internal/api"
	"github.com/battlecorp/battlemat-cli/internal/fail"
)

// A selector names a game, a mat or a piece: by its id, or by its name
// with "name:" before it. A name that more than one thing has is refused,
// with the things it could be.
const namePrefix = "name:"

// candidate is one thing a name could mean.
type candidate struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Note string `json:"note,omitempty"`
}

// pick chooses the one candidate a name means.
func pick(kind, name string, candidates []candidate) (string, error) {
	var matched []candidate
	for _, c := range candidates {
		if strings.EqualFold(strings.TrimSpace(c.Name), strings.TrimSpace(name)) {
			matched = append(matched, c)
		}
	}
	switch len(matched) {
	case 0:
		return "", fail.NotFoundf("no %s is named %q", kind, name)
	case 1:
		return matched[0].ID, nil
	}
	sort.Slice(matched, func(i, j int) bool { return matched[i].ID < matched[j].ID })
	parts := make([]string, len(matched))
	for i, c := range matched {
		parts[i] = c.ID
		if c.Note != "" {
			parts[i] += " (" + c.Note + ")"
		}
	}
	e := fail.Usagef("%d %ss are named %q: %s", len(matched), kind, name, strings.Join(parts, ", "))
	e.Hint = "name it by id"
	e.Detail = matched
	return "", e
}

// Where a game or a mat was named, from the weakest to the strongest: flags
// come before the environment, and the environment before the profile.
const (
	namedNowhere = iota
	namedInProfile
	namedInEnvironment
	namedOnCommandLine
)

// gameSource is the game as it is named, and where.
func (c *Ctx) gameSource() (string, int) {
	if value := c.Inv.Arg("game"); value != "" {
		return value, namedOnCommandLine
	}
	if value := c.Inv.String("game"); value != "" {
		return value, namedOnCommandLine
	}
	if value := c.Env("BATTLEMAT_GAME"); value != "" {
		return value, namedInEnvironment
	}
	if profile, err := c.profile(); err == nil && profile.Game != "" {
		return profile.Game, namedInProfile
	}
	return "", namedNowhere
}

// gameSelector is the game as the command line, the environment or the
// profile names it; "" when none does.
func (c *Ctx) gameSelector() string {
	selector, _ := c.gameSource()
	return selector
}

// Game is the id of the game the command is about.
func (c *Ctx) Game() (string, error) {
	selector := c.gameSelector()
	if selector == "" {
		return "", fail.Usagef("which game? Give --game, or set BATTLEMAT_GAME")
	}
	return c.resolveGame(selector)
}

func (c *Ctx) resolveGame(selector string) (string, error) {
	name, byName := strings.CutPrefix(selector, namePrefix)
	if !byName {
		return selector, nil
	}
	client, err := c.Client()
	if err != nil {
		return "", err
	}
	userID, err := c.UserID()
	if err != nil {
		return "", err
	}
	var games []map[string]any
	if err := client.Get(c, api.Path("/users/{user_id}/accessible-games", "user_id", userID), nil, &games); err != nil {
		return "", err
	}
	candidates := make([]candidate, 0, len(games))
	for _, game := range games {
		candidates = append(candidates, candidate{ID: text(game["id"]), Name: text(game["name"]), Note: "DM " + text(game["user_name"])})
	}
	return pick("game", name, candidates)
}

// matSource is the mat as it is named, and where.
func (c *Ctx) matSource() (string, int) {
	if value := c.Inv.Arg("mat"); value != "" {
		return value, namedOnCommandLine
	}
	if value := c.Inv.String("mat"); value != "" {
		return value, namedOnCommandLine
	}
	if value := c.Env("BATTLEMAT_MAT"); value != "" {
		return value, namedInEnvironment
	}
	if profile, err := c.profile(); err == nil && profile.Mat != "" {
		return profile.Mat, namedInProfile
	}
	return "", namedNowhere
}

// matSelector is the mat the command is about, as it is named; "" when it
// is not.
//
// A default mat goes with the default game it was set beside. A game named
// above it (--game over BATTLEMAT_MAT, or BATTLEMAT_GAME over the profile's
// mat) is another game, and that mat is not one of its mats: it is not
// used, and the game's active mat is.
func (c *Ctx) matSelector() string {
	mat, matNamed := c.matSource()
	if _, gameNamed := c.gameSource(); matNamed < gameNamed {
		return ""
	}
	return mat
}

// Mat is the id of the mat the command is about. With no mat named it is
// the active mat of the game, when a game is named.
func (c *Ctx) Mat() (string, error) {
	selector := c.matSelector()
	if selector == "" {
		if c.gameSelector() == "" {
			return "", fail.Usagef("which mat? Give --mat, or --game for its active mat (or set BATTLEMAT_MAT or BATTLEMAT_GAME)")
		}
		selector = "active"
	}
	return c.resolveMat(selector)
}

func (c *Ctx) resolveMat(selector string) (string, error) {
	name, byName := strings.CutPrefix(selector, namePrefix)
	if !byName && selector != "active" {
		return selector, nil
	}
	if c.gameSelector() == "" {
		if byName {
			return "", fail.Usagef("a mat named by name needs its game: give --game")
		}
		return "", fail.Usagef("the active mat needs its game: give --game")
	}
	gameID, err := c.Game()
	if err != nil {
		return "", err
	}
	client, err := c.Client()
	if err != nil {
		return "", err
	}
	if !byName {
		var game map[string]any
		if err := client.Get(c, api.Path("/games/{game_id}", "game_id", gameID), nil, &game); err != nil {
			return "", err
		}
		if id := text(game["active_mat_id"]); id != "" {
			return id, nil
		}
		return "", fail.NotFoundf("the game %q has no active mat", text(game["name"])).
			WithHint("name a mat with --mat, or make one active with `%s mat activate`", c.Program)
	}
	var mats []map[string]any
	if err := client.Get(c, api.Path("/games/{game_id}/mats", "game_id", gameID), nil, &mats); err != nil {
		return "", err
	}
	candidates := make([]candidate, 0, len(mats))
	for _, mat := range mats {
		candidates = append(candidates, candidate{ID: text(mat["id"]), Name: text(mat["name"])})
	}
	return pick("mat", name, candidates)
}

// text is a decoded JSON value as text: a string as it is, a number
// without a trailing ".0", and nothing for null.
func text(value any) string {
	switch v := value.(type) {
	case nil:
		return ""
	case string:
		return v
	case float64:
		return formatNumber(v)
	case bool:
		if v {
			return "true"
		}
		return "false"
	}
	return fmt.Sprint(value)
}
