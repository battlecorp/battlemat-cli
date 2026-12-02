package app

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/battlecorp/battlemat-cli/internal/fail"
	"github.com/battlecorp/battlemat-cli/internal/jsonpatch"
)

// A board operation is one change to a mat's state, named and with
// arguments: {"do": "token.move", "token": "name:Goblin", "to": [5, 7]}.
// The board commands each run one; "mat do" runs many as one patch.

// opArgs are an operation's arguments, as JSON gives them.
type opArgs map[string]any

func (a opArgs) has(key string) bool { _, ok := a[key]; return ok }

func (a opArgs) str(key string) string { return text(a[key]) }

func (a opArgs) flag(key string) bool {
	switch v := a[key].(type) {
	case bool:
		return v
	case string:
		return v == "true" || v == "yes" || v == "on" || v == "1"
	}
	return false
}

// point reads coordinates: [x, y], {"x": x, "y": y} or "x,y".
func (a opArgs) point(key string) (x, y float64, err error) {
	return pointOf(key, a[key])
}

func pointOf(name string, value any) (x, y float64, err error) {
	switch v := value.(type) {
	case []any:
		if len(v) == 2 {
			xv, xok := v[0].(float64)
			yv, yok := v[1].(float64)
			if xok && yok {
				return xv, yv, nil
			}
		}
	case map[string]any:
		xv, xok := v["x"].(float64)
		yv, yok := v["y"].(float64)
		if xok && yok {
			return xv, yv, nil
		}
	case string:
		return parsePoint(v)
	}
	return 0, 0, fail.Usagef("%q must be coordinates, as x,y or [x, y]", name)
}

// parsePoint reads "x,y".
func parsePoint(value string) (x, y float64, err error) {
	left, right, ok := strings.Cut(strings.TrimSpace(value), ",")
	if ok {
		x, errX := strconv.ParseFloat(strings.TrimSpace(left), 64)
		y, errY := strconv.ParseFloat(strings.TrimSpace(right), 64)
		if errX == nil && errY == nil {
			return x, y, nil
		}
	}
	return 0, 0, fail.Usagef("%q is not coordinates: write them as x,y", value)
}

// points reads a path: [[x, y], ...], or "x,y x,y ...".
func (a opArgs) points(key string) ([][2]float64, error) {
	var out [][2]float64
	switch v := a[key].(type) {
	case []any:
		for _, item := range v {
			x, y, err := pointOf(key, item)
			if err != nil {
				return nil, err
			}
			out = append(out, [2]float64{x, y})
		}
	case string:
		for _, part := range strings.Fields(v) {
			x, y, err := parsePoint(part)
			if err != nil {
				return nil, err
			}
			out = append(out, [2]float64{x, y})
		}
	default:
		return nil, fail.Usagef("%q must be a path of points, as [[x, y], ...]", key)
	}
	return out, nil
}

// boardOp is an operation: the fields of the state it works on, and what
// it does to them.
type boardOp struct {
	summary string
	fields  func(args opArgs) []string
	apply   func(env *editEnv, args opArgs) error
}

func fixed(fields ...string) func(opArgs) []string {
	return func(opArgs) []string { return fields }
}

// pieces is a kind of piece on a mat: its tokens, or its objects.
type pieces struct {
	noun  string
	byID  string
	order string
	// keys are the friendly names of a piece's fields, for "set".
	keys map[string]string
}

var tokenPieces = pieces{noun: "token", byID: "tokensById", order: "tokenOrder", keys: map[string]string{
	"hidden": "isHidden", "hp": "hitPoints", "hit_points": "hitPoints", "init_mod": "initiativeModifier",
	"initiative_modifier": "initiativeModifier", "active": "isActive", "asset": "background_asset_id",
	"asset_id": "background_asset_id", "track": "trackOrder",
}}

var objectPieces = pieces{noun: "object", byID: "objectsById", order: "objectOrder", keys: map[string]string{
	"hidden": "isHidden", "asset": "background_asset_id", "asset_id": "background_asset_id",
	"linked_mat": "linkedMatId", "linked_mat_id": "linkedMatId",
}}

// find is the ids of the pieces a selector names: an id, or name:<name>.
// More than one piece of a name is an error unless all are wanted.
func (p pieces) find(state map[string]any, selector string, all bool) ([]string, error) {
	byID, _ := state[p.byID].(map[string]any)
	if selector == "" {
		return nil, fail.Usagef("which %s? Give its id, or name:<its name>", p.noun)
	}
	name, byName := strings.CutPrefix(selector, namePrefix)
	if !byName {
		if selector == "all" && all {
			return sortedKeys(byID), nil
		}
		if _, ok := byID[selector]; !ok {
			return nil, fail.NotFoundf("there is no %s %q on the mat", p.noun, selector).WithHint("name:<name> finds one by its name")
		}
		return []string{selector}, nil
	}
	var candidates []candidate
	for _, id := range sortedKeys(byID) {
		piece, _ := byID[id].(map[string]any)
		candidates = append(candidates, candidate{ID: id, Name: text(piece["name"]),
			Note: "at " + text(piece["x"]) + "," + text(piece["y"])})
	}
	if all {
		var ids []string
		for _, c := range candidates {
			if strings.EqualFold(strings.TrimSpace(c.Name), strings.TrimSpace(name)) {
				ids = append(ids, c.ID)
			}
		}
		if len(ids) == 0 {
			return nil, fail.NotFoundf("no %s on the mat is named %q", p.noun, name)
		}
		return ids, nil
	}
	id, err := pick(p.noun, name, candidates)
	if err != nil {
		if failure := fail.From(err); failure.Kind == fail.Usage {
			failure.Hint = "name one by id, or give --all for every one of them"
		}
		return nil, err
	}
	return []string{id}, nil
}

// selected is the pieces an operation's arguments name.
func (p pieces) selected(env *editEnv, args opArgs) ([]string, error) {
	return p.find(env.state, args.str(p.noun), args.flag("all"))
}

// piece is the piece of an id, to change in place.
func (p pieces) piece(env *editEnv, id string) (map[string]any, error) {
	piece, ok := object(env.state, p.byID)[id].(map[string]any)
	if !ok {
		return nil, fail.Invalidf("the %s %q is not an object in the mat's state", p.noun, id)
	}
	return piece, nil
}

// fieldKinds are the kinds of value the fields of a piece hold. A value
// given as text on a command line is read as its field's kind: "yes" for
// hidden is true, and is refused where it means nothing.
var fieldKinds = map[string]string{
	"isHidden": "bool", "isActive": "bool", "trackOrder": "bool",
	"hitPoints": "number", "initiative": "number", "initiativeModifier": "number", "altitude": "number", "x": "number", "y": "number",
	"name": "text", "color": "text", "size": "text", "icon": "text", "emoji": "text", "owner": "text",
	"background_asset_id": "text", "linkedMatId": "text",
	"conditions": "list",
}

// fieldValue is a value as a piece's field holds it, or an error saying
// what the field takes.
func fieldValue(key string, value any) (any, error) {
	switch fieldKinds[key] {
	case "bool":
		switch v := value.(type) {
		case bool:
			return v, nil
		case string:
			switch strings.ToLower(v) {
			case "true", "yes", "on":
				return true, nil
			case "false", "no", "off":
				return false, nil
			}
		}
		return nil, fail.Usagef("%s is true or false, not %s", key, describeValue(value))
	case "number":
		if _, ok := value.(float64); ok {
			return value, nil
		}
		return nil, fail.Usagef("%s is a number, not %s", key, describeValue(value))
	case "text":
		switch v := value.(type) {
		case string:
			return v, nil
		case float64, bool:
			return text(v), nil // a name that happens to read as a number
		}
		return nil, fail.Usagef("%s is text, not %s", key, describeValue(value))
	case "list":
		switch v := value.(type) {
		case []any:
			for _, item := range v {
				if _, ok := item.(string); !ok {
					return nil, fail.Usagef("%s is a list of names, such as [\"poisoned\"]", key)
				}
			}
			return v, nil
		case string:
			if v == "" {
				return []any{}, nil
			}
			return []any{v}, nil // one name is a list of one
		}
		return nil, fail.Usagef("%s is a list of names, such as [\"poisoned\"]", key)
	}
	return value, nil
}

func describeValue(value any) string {
	encoded, err := jsonText(value)
	if err != nil {
		return "that"
	}
	return encoded
}

func (p pieces) move(env *editEnv, args opArgs) error {
	ids, err := p.selected(env, args)
	if err != nil {
		return err
	}
	switch {
	case args.has("to") && args.has("by"):
		return fail.Usagef("give where to move it to, or how far to move it by, not both")
	case args.has("to"):
		if len(ids) > 1 {
			return fail.Usagef("%d %ss cannot all move to one place: move them by an amount instead", len(ids), p.noun)
		}
		x, y, err := args.point("to")
		if err != nil {
			return err
		}
		piece, err := p.piece(env, ids[0])
		if err != nil {
			return err
		}
		piece["x"], piece["y"] = x, y
	case args.has("by"):
		dx, dy, err := args.point("by")
		if err != nil {
			return err
		}
		for _, id := range ids {
			piece, err := p.piece(env, id)
			if err != nil {
				return err
			}
			piece["x"], piece["y"] = number(piece["x"])+dx, number(piece["y"])+dy
		}
	default:
		return fail.Usagef("where to? Give the place to move to, or how far to move by")
	}
	for _, id := range ids {
		env.note(p.noun+"s", id)
	}
	return nil
}

func (p pieces) set(env *editEnv, args opArgs) error {
	ids, err := p.selected(env, args)
	if err != nil {
		return err
	}
	values, _ := args["set"].(map[string]any)
	if len(values) == 0 {
		return fail.Usagef("what to set? Give fields as name=value")
	}
	// Every value is read as its field's kind before anything is changed.
	typed := map[string]any{}
	for key, value := range values {
		if key == "id" {
			return fail.Usagef("a %s's id cannot be changed", p.noun)
		}
		if mapped, ok := p.keys[key]; ok {
			key = mapped
		}
		if value != nil {
			if value, err = fieldValue(key, value); err != nil {
				return err
			}
		}
		typed[key] = value
	}
	for _, id := range ids {
		piece, err := p.piece(env, id)
		if err != nil {
			return err
		}
		for key, value := range typed {
			if value == nil && key != "owner" && key != "initiativeOrder" && key != "background_asset_id" {
				delete(piece, key)
				continue
			}
			piece[key] = value
		}
		env.note(p.noun+"s", id)
	}
	return nil
}

func (p pieces) remove(env *editEnv, args opArgs) error {
	ids, err := p.selected(env, args)
	if err != nil {
		return err
	}
	byID := object(env.state, p.byID)
	for _, id := range ids {
		delete(byID, id)
		env.state[p.order] = withoutID(order(env.state, p.order), id)
		env.note("removed", id)
	}
	return nil
}

func sortedKeys(object map[string]any) []string {
	keys := make([]string, 0, len(object))
	for key := range object {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// newID is an id for something the CLI adds to a mat.
func newID(prefix string) string {
	var raw [6]byte
	rand.Read(raw[:])
	return prefix + "-" + hex.EncodeToString(raw[:])
}

// sizes are the sizes a piece may be.
var sizes = []string{"medium", "large", "giant", "gargantuan"}

// boardOps are the operations, by name.
var boardOps = map[string]boardOp{}

func init() {
	tokenFields := fixed("tokensById", "tokenOrder")
	objectFields := fixed("objectsById", "objectOrder")

	boardOps["token.move"] = boardOp{"Move a token: {token, to: [x, y]} or {token, by: [dx, dy]}", tokenFields, tokenPieces.move}
	boardOps["token.set"] = boardOp{"Set fields of a token: {token, set: {hp: 5, hidden: true}}", tokenFields, tokenPieces.set}
	boardOps["token.remove"] = boardOp{"Take a token off the mat: {token}", tokenFields, tokenPieces.remove}
	boardOps["object.move"] = boardOp{"Move an object: {object, to: [x, y]} or {object, by: [dx, dy]}", objectFields, objectPieces.move}
	boardOps["object.set"] = boardOp{"Set fields of an object: {object, set: {emoji: \"🚪\"}}", objectFields, objectPieces.set}
	boardOps["object.remove"] = boardOp{"Take an object off the mat: {object}", objectFields, objectPieces.remove}

	boardOps["object.add"] = boardOp{"Put a plain object on the mat: {at: [x, y], emoji, size, name, hidden}", objectFields,
		func(env *editEnv, args opArgs) error {
			x, y, err := args.point("at")
			if err != nil {
				return err
			}
			owner, err := env.c.UserID()
			if err != nil {
				return err
			}
			// An id of the CLI's own making, as a pin's is the server's: the
			// mat's counter of object ids is the DM's alone to write, and a
			// player's view of the objects may not show every id in use.
			byID := object(env.state, "objectsById")
			id := newID("object")
			piece := map[string]any{"id": id, "x": x, "y": y, "emoji": "📍", "size": "medium", "owner": owner}
			if args.has("emoji") {
				piece["emoji"] = args.str("emoji")
			}
			if args.has("size") {
				piece["size"] = args.str("size")
			}
			if args.has("name") {
				piece["name"] = args.str("name")
			}
			if args.flag("hidden") {
				piece["isHidden"] = true
			}
			byID[id] = piece
			env.state["objectOrder"] = append(order(env.state, "objectOrder"), id)
			env.note("objects", id)
			return nil
		}}

	boardOps["wall.add"] = boardOp{"Add walls along a path: {points: [[x, y], [x, y], ...]}", fixed("wallsById", "wallOrder"),
		func(env *editEnv, args opArgs) error {
			points, err := args.points("points")
			if err != nil {
				return err
			}
			if len(points) < 2 {
				return fail.Usagef("a wall needs two points at least")
			}
			byID := object(env.state, "wallsById")
			for i := 1; i < len(points); i++ {
				id := newID("wall")
				byID[id] = map[string]any{"id": id,
					"start": map[string]any{"x": points[i-1][0], "y": points[i-1][1]},
					"end":   map[string]any{"x": points[i][0], "y": points[i][1]}}
				env.state["wallOrder"] = append(order(env.state, "wallOrder"), id)
				env.note("walls", id)
			}
			return nil
		}}
	boardOps["wall.remove"] = boardOp{"Remove a wall, or all of them: {wall} or {all: true}", fixed("wallsById", "wallOrder"),
		removeByID("wall", "wallsById", "wallOrder")}

	boardOps["line.add"] = boardOp{"Draw a marker line: {points: [[x, y], ...], color, width, wall}", fixed("markersById", "markerOrder"),
		func(env *editEnv, args opArgs) error {
			points, err := args.points("points")
			if err != nil {
				return err
			}
			if len(points) == 0 {
				return fail.Usagef("a line needs a point at least")
			}
			owner, err := env.c.UserID()
			if err != nil {
				return err
			}
			path := make([]any, len(points))
			for i, point := range points {
				path[i] = []any{point[0], point[1]}
			}
			line := map[string]any{"owner": owner, "color": "#e53935", "width": 0.12, "points": path, "wall": args.flag("wall")}
			if args.has("color") {
				line["color"] = args.str("color")
			}
			if args.has("width") {
				width, ok := args["width"].(float64)
				if !ok {
					if width, err = strconv.ParseFloat(args.str("width"), 64); err != nil {
						return fail.Usagef("a line's width is a number of cells, above 0 and at most 1")
					}
				}
				line["width"] = width
			}
			id := newID("line")
			line["id"] = id
			object(env.state, "markersById")[id] = line
			env.state["markerOrder"] = append(order(env.state, "markerOrder"), id)
			env.note("lines", id)
			return nil
		}}
	boardOps["line.remove"] = boardOp{"Remove a marker line, or all of them: {line} or {all: true}", fixed("markersById", "markerOrder"),
		removeByID("line", "markersById", "markerOrder")}

	boardOps["grid.set"] = boardOp{"Resize the grid or change its kind: {rows, columns, type}", fixed("gridSize", "gridType"),
		func(env *editEnv, args opArgs) error {
			grid := object(env.state, "gridSize")
			for _, key := range []string{"rows", "columns"} {
				if !args.has(key) {
					continue
				}
				n, ok := wholeNumber(args[key])
				if !ok || n < 4 || n > 128 {
					return fail.Usagef("a grid has 4 to 128 %s", key)
				}
				grid[key] = float64(n)
			}
			if args.has("type") {
				kind := args.str("type")
				if kind != "square" && kind != "hexPointy" && kind != "hexFlat" {
					return fail.Usagef("a grid is square, hexPointy or hexFlat")
				}
				// A grid of squares is the state without the field.
				if current := text(env.state["gridType"]); kind != current && !(kind == "square" && current == "") {
					env.state["gridType"] = kind
				}
			}
			return nil
		}}

	boardOps["permissions.set"] = boardOp{"Say what players may do: {set: {playersCanPlaceTokens: false}}", fixed("matPermissions"),
		func(env *editEnv, args opArgs) error {
			values, _ := args["set"].(map[string]any)
			if len(values) == 0 {
				return fail.Usagef("which permission? Give them as name=true or name=false")
			}
			permissions := object(env.state, "matPermissions")
			for key, value := range values {
				name, ok := permissionNames[key]
				if !ok {
					return fail.Usagef("there is no permission %q: they are %s", key, strings.Join(sortedKeys(permissionKeys()), ", "))
				}
				enabled, ok := value.(bool)
				if !ok {
					return fail.Usagef("the permission %s is true or false", key)
				}
				permissions[name] = enabled
			}
			return nil
		}}

	boardOps["initiative.set"] = boardOp{"Give a token its initiative roll: {token, value}", tokenFields,
		func(env *editEnv, args opArgs) error {
			ids, err := tokenPieces.selected(env, args)
			if err != nil {
				return err
			}
			value, ok := wholeNumber(args["value"])
			if !ok {
				return fail.Usagef("an initiative is a whole number")
			}
			for _, id := range ids {
				token, err := tokenPieces.piece(env, id)
				if err != nil {
					return err
				}
				token["initiative"], token["trackOrder"] = float64(value), true
				env.note("tokens", id)
			}
			return nil
		}}
	boardOps["initiative.roll"] = boardOp{"Roll initiative (a d20) for tokens: {token} or {all: true}", tokenFields,
		func(env *editEnv, args opArgs) error {
			selector := args.str("token")
			if selector == "" && args.flag("all") {
				selector = "all"
			}
			ids, err := tokenPieces.find(env.state, selector, args.flag("all"))
			if err != nil {
				return err
			}
			rolled := map[string]any{}
			for _, id := range ids {
				token, err := tokenPieces.piece(env, id)
				if err != nil {
					return err
				}
				total, _ := env.c.rollDice([]diceTerm{{count: 1, sides: 20}}, 0)
				token["initiative"], token["trackOrder"] = float64(total), true
				rolled[id] = total + int(number(token["initiativeModifier"]))
				env.note("tokens", id)
			}
			env.summary["initiative"] = rolled
			return nil
		}}
	boardOps["initiative.next"] = boardOp{"Pass the turn to the next token in the order", tokenFields, func(env *editEnv, args opArgs) error {
		return passTurn(env, 1)
	}}
	boardOps["initiative.previous"] = boardOp{"Pass the turn back to the token before", tokenFields, func(env *editEnv, args opArgs) error {
		return passTurn(env, -1)
	}}
	boardOps["initiative.clear"] = boardOp{"End the turn order: no token is active. {reset: true} also forgets the rolls", tokenFields,
		func(env *editEnv, args opArgs) error {
			for _, raw := range object(env.state, "tokensById") {
				token, ok := raw.(map[string]any)
				if !ok {
					continue
				}
				if token["isActive"] == true {
					token["isActive"] = false
				}
				if args.flag("reset") {
					if number(token["initiative"]) != 0 {
						token["initiative"] = float64(0)
					}
					if token["initiativeOrder"] != nil {
						token["initiativeOrder"] = nil
					}
					if token["trackOrder"] == true {
						token["trackOrder"] = false
					}
				}
			}
			return nil
		}}

	boardOps["set"] = boardOp{"Write a value at a JSON Pointer in the state: {path, value}", pointerField,
		func(env *editEnv, args opArgs) error {
			path := args.str("path")
			if path == "" || !args.has("value") {
				return fail.Usagef("set needs a path and a value")
			}
			parts, err := jsonpatch.Split(path)
			if err != nil || len(parts) == 0 {
				return fail.Usagef("%q is not a pointer into the state: write it like /tokensById/abc/x", path)
			}
			if parts[0] == "revision" || parts[0] == "schemaVersion" {
				return fail.Usagef("/%s is the server's to write", parts[0])
			}
			op := jsonpatch.Add(path, args["value"])
			if jsonpatch.Has(env.state, path) {
				// In a list, "add" would insert before; this is a write.
				op = jsonpatch.Replace(path, args["value"])
			}
			updated, err := jsonpatch.Apply(env.state, []jsonpatch.Op{op})
			if err != nil {
				return fail.Invalidf("cannot set %s: %v", path, err)
			}
			replaceState(env.state, updated.(map[string]any))
			return nil
		}}
	boardOps["unset"] = boardOp{"Remove what is at a JSON Pointer in the state: {path}", pointerField,
		func(env *editEnv, args opArgs) error {
			path := args.str("path")
			if !jsonpatch.Has(env.state, path) || path == "" {
				return fail.NotFoundf("there is nothing at %q in the mat's state", path)
			}
			updated, err := jsonpatch.Apply(env.state, []jsonpatch.Op{jsonpatch.Remove(path)})
			if err != nil {
				return fail.Invalidf("cannot remove %s: %v", path, err)
			}
			replaceState(env.state, updated.(map[string]any))
			return nil
		}}

	boardOps["background.place"] = boardOp{"Place the background image on the grid: {x, y, width, height}, in cells", fixed("backgroundPlacement"),
		func(env *editEnv, args opArgs) error {
			asset := text(env.mat["background_asset_id"])
			if asset == "" {
				return fail.Invalidf("the mat has no background to place").WithHint("set one with `%s mat background set`", env.c.Program)
			}
			placement := map[string]any{"assetId": asset}
			for _, key := range []string{"x", "y", "width", "height"} {
				value, ok := args[key].(float64)
				if !ok {
					return fail.Usagef("a placement needs x, y, width and height, in cells")
				}
				placement[key] = value
			}
			env.state["backgroundPlacement"] = placement
			return nil
		}}
	boardOps["background.fill"] = boardOp{"Stretch the background image over the whole grid again", fixed("backgroundPlacement"),
		func(env *editEnv, args opArgs) error {
			delete(env.state, "backgroundPlacement")
			return nil
		}}
}

// pointerField is the field of the state a pointer is in.
func pointerField(args opArgs) []string {
	parts, err := jsonpatch.Split(args.str("path"))
	if err != nil || len(parts) == 0 {
		return []string{"revision"}
	}
	return parts[:1]
}

// replaceState makes a state hold what another does, in place.
func replaceState(state, with map[string]any) {
	for key := range state {
		delete(state, key)
	}
	for key, value := range with {
		state[key] = value
	}
}

var permissionNames = map[string]string{
	"tokens": "playersCanPlaceTokens", "objects": "playersCanPlaceObjects", "paint": "playersCanUsePaintbrush",
	"cross-walls": "playersCanCrossWalls", "hobo": "hoboMode",
	"playersCanPlaceTokens": "playersCanPlaceTokens", "playersCanPlaceObjects": "playersCanPlaceObjects",
	"playersCanUsePaintbrush": "playersCanUsePaintbrush", "playersCanCrossWalls": "playersCanCrossWalls", "hoboMode": "hoboMode",
}

func permissionKeys() map[string]any {
	return map[string]any{"tokens": nil, "objects": nil, "paint": nil, "cross-walls": nil, "hobo": nil}
}

func wholeNumber(value any) (int, bool) {
	switch v := value.(type) {
	case float64:
		if v == float64(int(v)) {
			return int(v), true
		}
	case string:
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
			return n, true
		}
	}
	return 0, false
}

// removeByID removes walls or lines: the one named, or all.
func removeByID(noun, byIDKey, orderKey string) func(*editEnv, opArgs) error {
	return func(env *editEnv, args opArgs) error {
		byID := object(env.state, byIDKey)
		var ids []string
		switch {
		case args.flag("all") && args.str(noun) != "":
			return fail.Usagef("give the %s to remove, or all of them, not both (%q was given with all)", noun, args.str(noun))
		case args.flag("all"):
			ids = sortedKeys(byID)
		case args.str(noun) != "":
			id := args.str(noun)
			if _, ok := byID[id]; !ok {
				return fail.NotFoundf("there is no %s %q on the mat", noun, id)
			}
			ids = []string{id}
		default:
			return fail.Usagef("which %s? Give its id, or all of them", noun)
		}
		for _, id := range ids {
			delete(byID, id)
			env.state[orderKey] = withoutID(order(env.state, orderKey), id)
			env.note("removed", id)
		}
		return nil
	}
}

// turnOrder is the mat's tokens in initiative order, as the app orders
// them: the tracked ones, by hand-set order when any has one, then by
// initiative with its modifier, highest first, then by name.
func turnOrder(state map[string]any) []map[string]any {
	byID, _ := state["tokensById"].(map[string]any)
	var tracked []map[string]any
	manual := false
	for _, id := range sortedKeys(byID) {
		token, _ := byID[id].(map[string]any)
		if token == nil || token["trackOrder"] == false {
			continue
		}
		if token["initiativeOrder"] != nil {
			manual = true
		}
		tracked = append(tracked, token)
	}
	effective := func(token map[string]any) float64 {
		return number(token["initiative"]) + number(token["initiativeModifier"])
	}
	place := func(token map[string]any) float64 {
		if n, ok := token["initiativeOrder"].(float64); ok {
			return n
		}
		return 1e18
	}
	sort.SliceStable(tracked, func(i, j int) bool {
		a, b := tracked[i], tracked[j]
		if manual && place(a) != place(b) {
			return place(a) < place(b)
		}
		if effective(a) != effective(b) {
			return effective(a) > effective(b)
		}
		return strings.ToLower(text(a["name"])) < strings.ToLower(text(b["name"]))
	})
	return tracked
}

// passTurn makes the token after (or before) the active one the active
// one; with none active, the first (or last) in the order.
func passTurn(env *editEnv, step int) error {
	turn := turnOrder(env.state)
	if len(turn) == 0 {
		return fail.Invalidf("no token on the mat is in the initiative order").
			WithHint("roll it with `%s mat initiative roll --all`", env.c.Program)
	}
	current := -1
	for i, token := range turn {
		if token["isActive"] == true {
			current = i
			break
		}
	}
	next := 0
	switch {
	case current >= 0:
		next = (current + step + len(turn)) % len(turn)
	case step < 0:
		next = len(turn) - 1
	}
	for _, raw := range object(env.state, "tokensById") {
		if token, ok := raw.(map[string]any); ok && token["isActive"] == true {
			token["isActive"] = false
		}
	}
	turn[next]["isActive"] = true
	env.summary["active"] = map[string]any{"id": text(turn[next]["id"]), "name": turn[next]["name"]}
	return nil
}

// opCall is an operation with its arguments.
type opCall struct {
	name string
	args opArgs
}

// runOps makes operations as one change to a mat: one patch, one revision,
// one step to undo.
func (c *Ctx) runOps(matID string, calls []opCall) (map[string]any, error) {
	var fields []string
	for i, call := range calls {
		op, ok := boardOps[call.name]
		if !ok {
			return nil, fail.Usagef("operation %d: there is no operation %q", i+1, call.name).
				WithHint("`%s mat do --list` lists them", c.Program)
		}
		fields = append(fields, op.fields(call.args)...)
	}
	return c.applyEdit(matID, edit{fields: fields, apply: func(env *editEnv) error {
		for i, call := range calls {
			if err := boardOps[call.name].apply(env, call.args); err != nil {
				if len(calls) > 1 {
					failure := fail.From(err)
					failure.Message = fmt.Sprintf("operation %d (%s): %s", i+1, call.name, failure.Message)
					return failure
				}
				return err
			}
		}
		return nil
	}})
}
