package test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The live suite runs the built binary against a real server, as a user
// would. It is the test that the CLI and the server agree, and it is opt-in:
// it needs BATTLEMAT_TEST_URL and BATTLEMAT_TEST_TOKEN, the API token (with
// read and write) of an account it may make games in. It makes games of its
// own, named "CLI live test ...", and deletes them when it is done.

type liveCLI struct {
	t      *testing.T
	binary string
	env    []string
	dir    string
}

// sub runs a part of the suite as a subtest. The helpers fail the part
// they are called in, not the whole suite.
func (c *liveCLI) sub(name string, part func(t *testing.T)) {
	whole := c.t
	whole.Run(name, func(t *testing.T) {
		c.t = t
		defer func() { c.t = whole }()
		part(t)
	})
}

// run runs a command line and answers its exit code and what it wrote.
func (c *liveCLI) run(stdin string, args ...string) (code int, stdout, stderr string) {
	c.t.Helper()
	cmd := exec.Command(c.binary, args...)
	cmd.Env = c.env
	cmd.Dir = c.dir
	cmd.Stdin = strings.NewReader(stdin)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	if exit, ok := err.(*exec.ExitError); ok {
		return exit.ExitCode(), out.String(), errOut.String()
	} else if err != nil {
		c.t.Fatalf("cannot run %v: %v", args, err)
	}
	return 0, out.String(), errOut.String()
}

// ok runs a command that must succeed and decodes the object it printed.
func (c *liveCLI) ok(args ...string) map[string]any {
	c.t.Helper()
	return c.okWith("", args...)
}

func (c *liveCLI) okWith(stdin string, args ...string) map[string]any {
	c.t.Helper()
	code, stdout, stderr := c.run(stdin, args...)
	if code != 0 {
		c.t.Fatalf("battlemat %s failed with %d: %s", strings.Join(args, " "), code, stderr)
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(stdout), &out); err != nil {
		c.t.Fatalf("battlemat %s printed what is not a JSON object: %q", strings.Join(args, " "), stdout)
	}
	return out
}

// list runs a command that must succeed and decodes the list it printed.
func (c *liveCLI) list(args ...string) []map[string]any {
	c.t.Helper()
	code, stdout, stderr := c.run("", args...)
	if code != 0 {
		c.t.Fatalf("battlemat %s failed with %d: %s", strings.Join(args, " "), code, stderr)
	}
	var out []map[string]any
	if err := json.Unmarshal([]byte(stdout), &out); err != nil {
		c.t.Fatalf("battlemat %s printed what is not a JSON list: %q", strings.Join(args, " "), stdout)
	}
	return out
}

// fails runs a command that must fail with this exit code, and answers its
// error's message.
func (c *liveCLI) fails(want int, args ...string) string {
	c.t.Helper()
	code, stdout, stderr := c.run("", args...)
	if code != want {
		c.t.Fatalf("battlemat %s exited %d, want %d: %s%s", strings.Join(args, " "), code, want, stdout, stderr)
	}
	var out struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(stderr), &out); err != nil || out.Error.Message == "" {
		c.t.Fatalf("battlemat %s wrote no JSON error: %q", strings.Join(args, " "), stderr)
	}
	return out.Error.Message
}

func num(value any) int {
	n, _ := value.(float64)
	return int(n)
}

// png is a small valid image.
var png = []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x06\x00\x00\x00\x1f\x15\xc4\x89" +
	"\x00\x00\x00\rIDATx\x9cc\xf8\xcf\xc0\xf0\x1f\x00\x05\x00\x01\xff\x89\x99=\x1d\x00\x00\x00\x00IEND\xaeB`\x82")

func TestLive(t *testing.T) {
	url, token := os.Getenv("BATTLEMAT_TEST_URL"), os.Getenv("BATTLEMAT_TEST_TOKEN")
	if url == "" || token == "" {
		t.Skip("set BATTLEMAT_TEST_URL and BATTLEMAT_TEST_TOKEN to run the CLI against a real server")
	}
	work := t.TempDir()
	c := &liveCLI{t: t, binary: buildBinary(t, work), dir: work, env: []string{
		"BATTLEMAT_URL=" + url, "BATTLEMAT_TOKEN=" + token, "BATTLEMAT_CONFIG=" + filepath.Join(work, "config.json"),
		"PATH=" + os.Getenv("PATH"), "HOME=" + work,
	}}
	stamp := fmt.Sprintf("%d", time.Now().UnixNano())
	gameName := "CLI live test " + stamp

	status := c.ok("auth", "status")
	if !strings.Contains(fmt.Sprint(status["scopes"]), "write") {
		t.Fatalf("the token cannot write: %v", status["scopes"])
	}

	game := c.ok("game", "create", gameName)
	gameID := game["id"].(string)
	t.Cleanup(func() { c.run("", "game", "delete", gameID, "--yes") })
	// From here on the game and its active mat are the defaults, as an
	// agent would set them.
	c.env = append(c.env, "BATTLEMAT_GAME="+gameID)

	mat := c.ok("mat", "create", "Yard", "--rows", "12", "--columns", "16", "--activate")
	matID := mat["id"].(string)
	revision := func() int {
		return num(c.ok("mat", "show", "--only", "revision", "--state")["revision"])
	}

	c.sub("games and mats are found by name", func(t *testing.T) {
		if shown := c.ok("game", "show", "-g", "name:"+gameName); shown["id"] != gameID || shown["active_mat_id"] != matID {
			t.Errorf("game show by name: %v", shown)
		}
		if summary := c.ok("mat", "show", "-m", "name:Yard", "--summary"); summary["id"] != matID || num(summary["grid"].(map[string]any)["columns"]) != 16 {
			t.Errorf("the summary: %v", summary)
		}
		if mats := c.list("mat", "list"); len(mats) != 1 || mats[0]["name"] != "Yard" {
			t.Errorf("mat list: %v", mats)
		}
	})

	var boss string
	c.sub("tokens", func(t *testing.T) {
		placed := c.ok("mat", "token", "add", "--at", "10,8", "--name", "Goblin Boss", "--size", "large", "--hp", "21", "--hidden",
			"--dm-notes", "Flees at half hit points.", "--roll", "Scimitar:1d6+2")
		boss = placed["tokens"].([]any)[0].(map[string]any)["id"].(string)
		os.WriteFile(filepath.Join(work, "goblins.json"), []byte(`{"tokens": [
			{"x": 2, "y": 2, "name": "Goblin", "hit_points": 7},
			{"at": [3, 2], "name": "Goblin", "hit_points": 7},
			{"x": 4, "y": 2, "name": "Rogue", "hit_points": 14}]}`), 0o644)
		before := revision()
		if many := c.ok("mat", "token", "add", "-f", "goblins.json"); len(many["tokens"].([]any)) != 3 || revision() != before+1 {
			t.Errorf("three tokens were not one change: %v", many)
		}
		if tokens := c.list("mat", "token", "list"); len(tokens) != 4 {
			t.Errorf("%d tokens on the mat", len(tokens))
		}

		if message := c.fails(2, "mat", "token", "move", "name:Goblin", "5,5"); !strings.Contains(message, "2 tokens are named") {
			t.Errorf("an ambiguous name: %s", message)
		}
		if moved := c.ok("mat", "token", "move", "name:Goblin", "--by", "0,1", "--all"); len(moved["tokens"].([]any)) != 2 {
			t.Errorf("moving every goblin: %v", moved)
		}
		c.ok("mat", "token", "move", "name:Rogue", "6,6")
		if x := c.ok("mat", "get", "/tokensById/"+boss); x["isHidden"] != true || num(x["hitPoints"]) != 21 || x["size"] != "large" {
			t.Errorf("the boss on the board: %v", x)
		}

		c.ok("mat", "token", "set", boss, "hp=9", `conditions=["prone"]`, "hidden=false", "name=Goblin King", "--metadata")
		onBoard := c.ok("mat", "get", "/tokensById/"+boss)
		if num(onBoard["hitPoints"]) != 9 || onBoard["isHidden"] != false || onBoard["name"] != "Goblin King" || fmt.Sprint(onBoard["conditions"]) != "[prone]" {
			t.Errorf("after set: %v", onBoard)
		}
		if metadata := c.ok("token", "show", boss); metadata["name"] != "Goblin King" || num(metadata["hit_points"]) != 9 || metadata["dm_notes"] != "Flees at half hit points." {
			t.Errorf("the metadata after --metadata: %v", metadata)
		}

		if dry := c.ok("mat", "token", "set", "name:Rogue", "hp=1", "--dry-run"); dry["dry_run"] != true || len(dry["patch"].([]any)) != 1 {
			t.Errorf("a dry run: %v", dry)
		}
	})

	c.sub("a dry run changes nothing", func(t *testing.T) {
		for _, token := range c.list("mat", "token", "list") {
			if token["name"] == "Rogue" && num(token["hitPoints"]) != 14 {
				t.Errorf("the dry run changed the rogue: %v", token)
			}
		}
	})

	c.sub("pins, objects and handouts", func(t *testing.T) {
		c.ok("mat", "create", "Cellar")
		pin := c.ok("pin", "add", "-m", matID, "--at", "12,7", "--name", "Pit trap", "--hidden", "--trigger", "--trigger-crossing",
			"--dm-notes", "DC 12 Dexterity save or fall 20 ft.", "--roll", "Falling damage:2d6", "--link", "name:Cellar")
		pinID := pin["pin"].(map[string]any)["id"].(string)
		placed := c.ok("mat", "get", "/objectsById/"+pinID)
		if placed["isHidden"] != true || placed["trigger"].(map[string]any)["crossing"] != true || placed["linkedMatId"] == nil {
			t.Errorf("the pin on the board: %v", placed)
		}
		if rolls := c.list("token", "roll", "list", pinID); len(rolls) != 1 || rolls[0]["name"] != "Falling damage" {
			t.Errorf("the pin's rolls: %v", rolls)
		}

		c.ok("mat", "object", "add", "--at", "8,8", "--emoji", "🌲", "--size", "large", "--name", "Oak")
		c.ok("mat", "object", "move", "name:Oak", "9,9")
		if objects := c.list("mat", "object", "list"); len(objects) != 2 {
			t.Errorf("%d objects", len(objects))
		}
		if message := c.fails(7, "mat", "handout", "name:Pit trap"); !strings.Contains(message, "visible") {
			t.Errorf("a handout of a hidden pin: %s", message)
		}
		c.ok("mat", "object", "set", "name:Pit trap", "hidden=false")
		if shown := c.ok("mat", "handout", "name:Pit trap"); shown["entityId"] != pinID {
			t.Errorf("the handout: %v", shown)
		}
		c.ok("mat", "object", "remove", "name:Oak")
	})

	c.sub("walls, lines, the grid, permissions and initiative", func(t *testing.T) {
		if walls := c.ok("mat", "wall", "add", "2,2", "8,2", "8,6"); len(walls["walls"].([]any)) != 2 {
			t.Errorf("a run of walls: %v", walls)
		}
		line := c.ok("mat", "line", "add", "3,3", "6,3", "6,7", "--color", "#33aaff", "--wall")
		c.ok("mat", "line", "remove", line["lines"].([]any)[0].(string))
		c.ok("mat", "wall", "remove", "--all")
		if walls := c.list("mat", "wall", "list"); len(walls) != 0 {
			t.Errorf("walls left: %v", walls)
		}
		c.ok("mat", "grid", "--rows", "14", "--type", "hexPointy")
		if grid := c.ok("mat", "grid"); num(grid["rows"]) != 14 || grid["type"] != "hexPointy" {
			t.Errorf("the grid: %v", grid)
		}
		c.ok("mat", "grid", "--type", "square")
		c.ok("mat", "permissions", "paint=false", "cross-walls=true")
		if permissions := c.ok("mat", "permissions"); permissions["playersCanUsePaintbrush"] != false || permissions["playersCanCrossWalls"] != true {
			t.Errorf("the permissions: %v", permissions)
		}
		c.fails(2, "mat", "permissions", "dancing=true")

		c.ok("mat", "initiative", "roll", "--all")
		first := c.ok("mat", "initiative", "next")["active"].(map[string]any)["id"]
		order := c.list("mat", "initiative", "list")
		if len(order) != 4 || order[0]["id"] != first || order[0]["active"] != true {
			t.Errorf("the turn order: %v", order)
		}
		if second := c.ok("mat", "initiative", "next")["active"].(map[string]any)["id"]; second != order[1]["id"] {
			t.Errorf("the turn passed to %v, not the second in the order", second)
		}
		c.ok("mat", "initiative", "clear")
	})

	c.sub("paint, fog and undo", func(t *testing.T) {
		c.ok("mat", "paint", "--color", "#33aaff", "--rect", "0,9,16,3")
		c.ok("mat", "paint", "--color", "#aa3300", "--polygon", "1,1 4,1 4,4")
		c.ok("mat", "paint", "--color", "#00aa33", "--stroke", "1,6 6,6", "--diameter", "2")
		c.ok("mat", "paint", "--erase", "--cells", "0,9 1,9")
		c.ok("mat", "fog", "--fill")
		c.ok("mat", "fog", "--reveal", "--cells", "3,4 4,4 5,4")
		state := c.ok("mat", "show", "--only", "paint,fog", "--state")
		if len(state["paintRegionsByColor"].(map[string]any)) != 3 || len(state["fogRegions"].([]any)) == 0 {
			t.Errorf("paint and fog: %d colors", len(state["paintRegionsByColor"].(map[string]any)))
		}
		if message := c.fails(7, "mat", "paint", "--color", "#fff", "--cells", "99,99"); !strings.Contains(message, "inside the board") {
			t.Errorf("painting off the board: %s", message)
		}
		c.fails(2, "mat", "fog", "--reveal")

		before := revision()
		undone := c.ok("mat", "undo")
		if undone["direction"] != "undo" || num(undone["revision"]) != before+1 {
			t.Errorf("undo: %v", undone)
		}
		if history := c.ok("mat", "history"); history["history"].(map[string]any)["canRedo"] != true {
			t.Errorf("history after an undo: %v", history)
		}
		c.ok("mat", "redo")
		c.ok("mat", "fog", "--clear")
		c.ok("mat", "paint", "--clear")
	})

	c.sub("exact edits", func(t *testing.T) {
		pointer := "/tokensById/" + boss + "/altitude"
		c.ok("mat", "set", pointer, "6")
		var altitude float64
		if code, stdout, _ := c.run("", "mat", "get", pointer); code != 0 || json.Unmarshal([]byte(stdout), &altitude) != nil || altitude != 6 {
			t.Errorf("mat get printed %q", stdout)
		}
		c.ok("mat", "unset", pointer)
		c.fails(5, "mat", "get", pointer)
		c.fails(7, "mat", "set", "/gridSize/rows", "2") // the server refuses a malformed state

		at := revision()
		patch := `[{"op": "replace", "path": "/tokensById/` + boss + `/x", "value": 1}]`
		if sent := c.okWith(patch, "mat", "patch", "--if-match", fmt.Sprint(at)); num(sent["revision"]) != at+1 {
			t.Errorf("a patch: %v", sent)
		}
		c.fails(6, "mat", "patch", "--if-match", fmt.Sprint(at), "-f", writeFile(t, work, "p.json", patch))
		if again := c.ok("mat", "patch", "--if-match", fmt.Sprint(at), "--retry", "-f", "p.json"); again["changed"] != false {
			t.Errorf("a patch sent again: %v", again)
		}

		tokens := c.ok("mat", "show", "--only", "tokens", "--state")
		for _, raw := range tokens["tokensById"].(map[string]any) {
			raw.(map[string]any)["hitPoints"] = 1
		}
		encoded, _ := json.Marshal(tokens)
		writeFile(t, work, "wanted.json", string(encoded))
		if diff := c.ok("mat", "diff", "-f", "wanted.json"); len(diff["patch"].([]any)) != 4 || diff["dry_run"] != true {
			t.Errorf("the diff: %v", diff)
		}
		if applied := c.ok("mat", "diff", "-f", "wanted.json", "--apply"); applied["changed"] != true {
			t.Errorf("the diff applied: %v", applied)
		}
		if diff := c.ok("mat", "diff", "-f", "wanted.json"); len(diff["patch"].([]any)) != 0 {
			t.Errorf("the mat still differs from the file: %v", diff)
		}
	})

	c.sub("many changes are one", func(t *testing.T) {
		before := revision()
		ops := `{"do": "token.move", "token": "name:Rogue", "to": [14, 9]}
{"do": "token.set", "token": "name:Rogue", "set": {"hp": 11}}
{"do": "object.set", "object": "name:Pit trap", "set": {"hidden": true}}
{"do": "wall.add", "points": [[0, 0], [4, 0]]}
`
		done := c.okWith(ops, "mat", "do")
		if num(done["done"]) != 4 || revision() != before+1 {
			t.Errorf("four operations were not one change: %v", done)
		}
		// One undo takes all four back.
		c.ok("mat", "undo")
		for _, token := range c.list("mat", "token", "list") {
			if token["name"] == "Rogue" && (num(token["x"]) == 14 || num(token["hitPoints"]) == 11) {
				t.Errorf("an undo left part of the batch: %v", token)
			}
		}
		// One that cannot be made stops them all.
		before = revision()
		code, _, stderr := c.run(`[{"do": "token.move", "token": "name:Rogue", "to": [1, 1]}, {"do": "token.move", "token": "name:Nobody", "to": [1, 1]}]`, "mat", "do")
		if code != 5 || !strings.Contains(stderr, "operation 2") || revision() != before {
			t.Errorf("half a batch was made: exit %d, %s", code, stderr)
		}
	})

	c.sub("details, with their version", func(t *testing.T) {
		details := c.ok("game", "update", "--description", "A mill by a stream.", "--dm-notes", "The miller is a smuggler.")
		version := details["version"].(string)
		c.ok("game", "update", "--dm-notes", "The miller is a smuggler. He hides salt.", "--if-match", version)
		if message := c.fails(6, "game", "update", "--dm-notes", "stale", "--if-match", version); !strings.Contains(message, "If-Match") {
			t.Errorf("a stale version: %s", message)
		}
		c.ok("mat", "update", "--description", "Mud, and a wheel turning.")
		if shown := c.ok("mat", "details"); shown["description"] != "Mud, and a wheel turning." {
			t.Errorf("mat details: %v", shown)
		}
		if settings := c.ok("game", "settings", "--snap-to-grid", "on"); settings["snapToGrid"] != true {
			t.Errorf("settings: %v", settings)
		}
	})

	c.sub("rolls", func(t *testing.T) {
		rolled := c.ok("roll", "2d6+3", "--show")
		if rolled["logged"] != true || num(rolled["result"]) < 5 || num(rolled["result"]) > 15 || rolled["shown_at"] != matID {
			t.Errorf("the roll: %v", rolled)
		}
		if log := c.list("roll", "list", "--limit", "5"); len(log) == 0 || log[0]["roll_expression"] != "2d6+3" || num(log[0]["result"]) != num(rolled["result"]) {
			t.Errorf("the log: %v", log)
		}
		if token := c.ok("roll", "token", boss, "scim"); token["roll"] != "Scimitar" || num(token["result"]) < 3 || num(token["result"]) > 8 {
			t.Errorf("a token's roll: %v", token)
		}
		c.fails(5, "roll", "token", boss, "Fireball")
	})

	c.sub("images", func(t *testing.T) {
		// A different image each run, so that the first upload is new.
		image := append(append([]byte{}, png...), []byte(stamp)...)
		os.WriteFile(filepath.Join(work, "map.png"), image, 0o644)
		uploaded := c.ok("asset", "upload", "map.png")
		assetID := uploaded["id"].(string)
		t.Cleanup(func() { c.run("", "asset", "delete", assetID, "--yes") })
		if again := c.ok("asset", "upload", "map.png"); again["id"] != assetID || again["duplicate"] != true {
			t.Errorf("the same image again: %v", again)
		}
		if found := c.ok("asset", "find", "map.png"); found["id"] != assetID {
			t.Errorf("asset find: %v", found)
		}
		c.ok("asset", "download", assetID, "-o", "back.png")
		if back, _ := os.ReadFile(filepath.Join(work, "back.png")); !bytes.Equal(back, image) {
			t.Error("the image downloaded is not the one uploaded")
		}
		if set := c.ok("mat", "background", "set", "map.png"); set["background_asset_id"] != assetID {
			t.Errorf("a background from a file: %v", set)
		}
		c.ok("mat", "background", "place", "--x", "0", "--y", "0", "--width", "16", "--height", "12")
		c.fails(7, "asset", "upload", writeFile(t, work, "notes.txt", "not an image"))
	})

	c.sub("a game written out and made again", func(t *testing.T) {
		exported := c.ok("game", "export", "-o", "mill")
		if num(exported["mats"]) != 2 || num(exported["images"]) != 1 {
			t.Errorf("the export: %v", exported)
		}
		if _, err := os.Stat(filepath.Join(work, "mill", "assets", "map.png")); err != nil {
			t.Errorf("the image is not beside the document: %v", err)
		}
		c.fails(6, "game", "export", "-o", "mill") // not written over without --force

		checked := c.ok("validate", "mill/game.json")
		if checked["dry_run"] != true || num(checked["mats"]) != 2 {
			t.Errorf("the check: %v", checked)
		}
		copyName := gameName + " (copy)"
		made := c.ok("game", "import", "mill/game.json", "--name", copyName)
		copyID := made["game"].(map[string]any)["id"].(string)
		t.Cleanup(func() { c.run("", "game", "delete", copyID, "--yes") })
		original, copied := c.ok("mat", "show", "--summary"), c.ok("mat", "show", "--summary", "-g", copyID)
		if num(copied["tokens"]) != num(original["tokens"]) || num(copied["objects"]) != num(original["objects"]) || copied["background_asset_id"] != original["background_asset_id"] {
			t.Errorf("the copy's mat %v is not the original's %v", copied, original)
		}
		if shown := c.ok("game", "show", "-g", copyID); shown["description"] != "A mill by a stream." || shown["name"] != copyName {
			t.Errorf("the copy: %v", shown)
		}
	})

	c.sub("the guide's example game imports, with its image and shapes", func(t *testing.T) {
		os.MkdirAll(filepath.Join(work, "example", "assets"), 0o755)
		os.WriteFile(filepath.Join(work, "example", "assets", "yard.png"), append(append([]byte{}, png...), []byte("yard"+stamp)...), 0o644)
		writeFile(t, filepath.Join(work, "example"), "game.yaml", `
game:
  name: `+gameName+` (example)
  description: A mill by a stream.
  dm_notes: The miller is a smuggler.
  active_mat: yard
assets:
  - id: map
    file: assets/yard.png
mats:
  - id: yard
    name: Yard
    background: map
    state:
      gridSize: {rows: 12, columns: 16}
      tokensById:
        miller: {id: miller, name: Miller, icon: M, color: "#8a6d3b", x: 3, y: 4, size: medium}
      tokenOrder: [miller]
    paint:
      - {color: "#33aaff", rect: [0, 9, 16, 3]}
    fog:
      - {operation: fill}
      - {operation: reveal, cells: [[3, 4], [4, 4]]}
  - {id: cellar, name: Cellar}
tokens:
  - id: miller
    mat: yard
    name: The miller
    description: Floury and nervous.
    hit_points: 9
    rolls: [{name: Rolling pin, num_dice: 1, dice_type: 4, modifier: 1}]
`)
		// The check needs the image on the server, so it is the check
		// that uploads it; the import then finds it there.
		checked := c.ok("validate", "example/game.yaml")
		if checked["dry_run"] != true || num(checked["shapes"].(map[string]any)["would_apply"]) != 3 || num(checked["images"].(map[string]any)["uploaded"]) != 1 {
			t.Errorf("the check: %v", checked)
		}
		made := c.ok("game", "import", "example/game.yaml")
		exampleID := made["game"].(map[string]any)["id"].(string)
		t.Cleanup(func() {
			assets := c.list("asset", "list")
			c.run("", "game", "delete", exampleID, "--yes")
			for _, asset := range assets {
				if asset["filename"] == "yard.png" {
					c.run("", "asset", "delete", asset["id"].(string), "--yes")
				}
			}
		})
		yard := made["ids"].(map[string]any)["mats"].(map[string]any)["yard"].(string)
		if num(made["shapes"].(map[string]any)["applied"]) != 3 || num(made["images"].(map[string]any)["already_there"]) != 1 {
			t.Errorf("the import: %v", made)
		}
		state := c.ok("mat", "show", "-m", yard, "--only", "paint,fog,tokens", "--state")
		if len(state["paintRegionsByColor"].(map[string]any)) != 1 || len(state["fogRegions"].([]any)) == 0 || len(state["tokensById"].(map[string]any)) != 1 {
			t.Errorf("the yard as imported: %v", state)
		}
		if shown := c.ok("mat", "show", "-m", yard, "--summary"); shown["background_asset_id"] == nil {
			t.Errorf("the yard has no background: %v", shown)
		}
		// More mats into the game that is there.
		writeFile(t, work, "more.json", `{"mats": [{"id": "loft", "name": "Loft", "fog": [{"operation": "fill"}]}]}`)
		if more := c.ok("mat", "import", "more.json", "-g", exampleID); num(more["shapes"].(map[string]any)["applied"]) != 1 {
			t.Errorf("mats into a game: %v", more)
		}
		if mats := c.list("mat", "list", "-g", exampleID); len(mats) != 3 {
			t.Errorf("%d mats after adding one", len(mats))
		}
	})

	c.sub("watching a mat", func(t *testing.T) {
		type result struct {
			code   int
			stdout string
		}
		done := make(chan result, 1)
		go func() {
			code, stdout, _ := c.run("", "mat", "watch", "--until", "matPatch", "--for", "30")
			done <- result{code, stdout}
		}()
		// Give the watcher time to subscribe, then change the mat.
		time.Sleep(2 * time.Second)
		c.ok("mat", "token", "move", "name:Rogue", "--by", "1,0")
		select {
		case got := <-done:
			lines := strings.Split(strings.TrimSpace(got.stdout), "\n")
			if got.code != 0 || !strings.Contains(lines[len(lines)-1], `"type":"matPatch"`) || !strings.Contains(got.stdout, `"type":"matState"`) {
				t.Errorf("the watch ended with %d: %s", got.code, got.stdout)
			}
			if strings.Contains(got.stdout, "tokensById\":{") {
				t.Error("the watch printed the mat's whole state without being asked")
			}
		case <-time.After(40 * time.Second):
			t.Error("the watch never saw the change")
		}
		// Nothing to wait for arrives: it stops when its time is up.
		if code, _, _ := c.run("", "mat", "watch", "--until", "pinTriggered", "--for", "1"); code != 1 {
			t.Errorf("a watch that saw nothing exited %d", code)
		}
	})

	c.sub("the commands as tools", func(t *testing.T) {
		session := strings.Join([]string{
			`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`,
			`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"mat_token_move","arguments":{"token":"name:Rogue","by":"-1,0"}}}`,
			`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"mat_show","arguments":{"summary":true}}}`,
		}, "\n")
		code, stdout, stderr := c.run(session, "mcp", "--groups", "mat")
		if code != 0 || strings.Count(stdout, `"isError":false`) != 2 {
			t.Errorf("the session ended with %d: %s%s", code, stdout, stderr)
		}
	})

	c.sub("refusals", func(t *testing.T) {
		c.fails(5, "game", "show", "-g", "00000000-0000-0000-0000-000000000000")
		c.fails(5, "mat", "token", "move", "no-such-token", "1,1")
		c.fails(2, "game", "delete", gameID) // nobody to ask, and no --yes
		bad := &liveCLI{t: t, binary: c.binary, dir: work, env: append([]string{"BATTLEMAT_TOKEN=bmat_pat_not_a_token"}, c.env[:1]...)}
		bad.env = append(bad.env, "BATTLEMAT_CONFIG="+filepath.Join(work, "none.json"))
		if message := bad.fails(3, "game", "list"); message == "" {
			t.Error("a bad token was accepted")
		}
	})
}

func writeFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}
