package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// These tests hold what an independent review of the first version found.

func TestADefaultMatDoesNotFollowAGameNamedAboveIt(t *testing.T) {
	h := newHarness(t, map[string]answer{
		"GET /games/gB":          ok(map[string]any{"id": "gB", "name": "B", "active_mat_id": "matB"}),
		"GET /mats/matA/history": ok(map[string]any{"id": "matA"}),
		"GET /mats/matB/history": ok(map[string]any{"id": "matB"}),
		"DELETE /mats/matA":      ok(map[string]any{"message": "Mat deleted successfully"}),
		"DELETE /mats/matB":      ok(map[string]any{"message": "Mat deleted successfully"}),
		"DELETE /games/gA":       ok(map[string]any{"message": "Game deleted successfully"}),
		"GET /mats/matA":         ok(map[string]any{"id": "matA", "name": "Yard", "data": map[string]any{"revision": 1}}),
	})
	// The environment's game and mat are a pair.
	h.env["BATTLEMAT_GAME"], h.env["BATTLEMAT_MAT"] = "gA", "matA"
	if out := h.must("mat", "history"); out["id"] != "matA" {
		t.Errorf("the default mat: %v", out)
	}
	// Another game named by flag: its active mat, not the default mat.
	if out := h.must("mat", "history", "-g", "gB"); out["id"] != "matB" {
		t.Errorf("--game with a default mat set read %v", out["id"])
	}
	if out := h.must("mat", "history", "-g", "gB", "-m", "matA"); out["id"] != "matA" {
		t.Errorf("a mat named beside the game: %v", out)
	}

	// Nothing is deleted that was not named on the command line.
	for _, args := range [][]string{{"mat", "delete", "--yes"}, {"mat", "delete", "-g", "gB", "--yes"}, {"game", "delete", "--yes"}, {"mat", "put", "--yes"}} {
		h.asked, h.stdin = nil, `{"gridSize": {"rows": 8, "columns": 8}}`
		code, _, stderr := h.run(args...)
		if code != 2 || !strings.Contains(stderr, "on the command line") {
			t.Errorf("%v: exit %d: %s", args, code, stderr)
		}
		for _, req := range h.asked {
			if req.Method != "GET" {
				t.Errorf("%v sent %s %s", args, req.Method, req.Path)
			}
		}
	}
	// Named, they are, and the receipt says which.
	if out := h.must("mat", "delete", "matA", "--yes"); out["id"] != "matA" {
		t.Errorf("the receipt of a deletion: %v", out)
	}
	if out := h.must("game", "delete", "-g", "gA", "--yes"); out["id"] != "gA" {
		t.Errorf("the receipt of a deletion: %v", out)
	}
	// "active" may be said, and then means the game's active mat.
	if out := h.must("mat", "delete", "-g", "gB", "-m", "active", "--yes"); out["id"] != "matB" {
		t.Errorf("deleting the active mat by saying so: %v", out)
	}
	// A person is asked by name.
	h.tty, h.stdin = true, "n\n"
	if _, _, stderr := h.run("mat", "delete", "matA"); !strings.Contains(stderr, `Delete the mat "Yard" (matA)`) {
		t.Errorf("the question: %s", stderr)
	}
}

func TestAGameThatCannotBeResolvedFailsAsWhatItIs(t *testing.T) {
	h := newHarness(t, map[string]answer{
		"GET /auth/whoami":               ok(me),
		"GET /users/u1/accessible-games": ok([]any{map[string]any{"id": "g1", "name": "The Mill"}}),
	})
	h.env["BATTLEMAT_GAME"] = "name:The Mil" // a typo
	code, _, stderr := h.run("mat", "token", "list")
	if failure := errorOf(t, stderr); code != 5 || !strings.Contains(failure["message"].(string), `"The Mil"`) {
		t.Errorf("a game that is not there: exit %d, %v", code, failure)
	}
	h.env["BATTLEMAT_GAME"] = "name:The Mill"
	h.routes["GET /users/u1/accessible-games"] = func(asked) (int, any) { return 401, map[string]any{"detail": "Invalid or expired token"} }
	if code, _, _ := h.run("mat", "token", "list"); code != 3 {
		t.Errorf("a refused token while finding the game: exit %d", code)
	}
	h.env["BATTLEMAT_URL"] = "http://127.0.0.1:1"
	code, _, stderr = h.run("mat", "token", "list")
	if failure := errorOf(t, stderr); code != 9 || failure["retryable"] != true {
		t.Errorf("a server that is down while finding the game: exit %d, %v", code, failure)
	}
}

func TestAPatchIsSentAsWrittenOrNotAtAll(t *testing.T) {
	h := newHarness(t, map[string]answer{"PATCH /mats/m1": ok(map[string]any{"id": "m1", "revision": 2, "changed": true})})
	for name, patch := range map[string]string{
		"no path":           `[{"op": "replace", "value": {}}]`,
		"a misspelt path":   `[{"op": "replace", "pth": "/a", "value": 1}]`,
		"no op":             `[{"path": "/a", "value": 1}]`,
		"an op that is not": `[{"op": "swap", "path": "/a"}]`,
		"no value":          `[{"op": "add", "path": "/a"}]`,
		"no from":           `[{"op": "move", "path": "/a"}]`,
		"a path not rooted": `[{"op": "remove", "path": "a"}]`,
		"not a list":        `{"op": "remove", "path": "/a"}`,
		"not objects":       `["remove /a"]`,
	} {
		h.asked, h.stdin = nil, patch
		if code, _, stderr := h.run("mat", "patch", "-m", "m1"); code != 7 || len(h.asked) != 0 {
			t.Errorf("%s: exit %d after %d requests: %s", name, code, len(h.asked), stderr)
		}
	}
	// What is sent is what was written: every member, and a null value.
	h.asked = nil
	h.stdin = `{"patch": [{"op": "add", "path": "/a", "value": null}, {"op": "move", "from": "/a", "path": "/b", "note": "kept"}, {"op": "remove", "path": "/c"}]}`
	h.must("mat", "patch", "-m", "m1")
	if got := h.requests("PATCH /mats/m1")[0].Body; got != `{"patch":[{"op":"add","path":"/a","value":null},{"from":"/a","note":"kept","op":"move","path":"/b"},{"op":"remove","path":"/c"}]}` {
		t.Errorf("sent %s", got)
	}
}

func TestValuesSetOnAPieceAreOfTheirFieldsKind(t *testing.T) {
	h := newHarness(t, map[string]answer{
		"GET /mats/m1":   ok(boardState(7)),
		"PATCH /mats/m1": ok(map[string]any{"id": "m1", "revision": 8, "changed": true}),
	})
	h.must("mat", "token", "set", "t3", "hidden=yes", "name=7", "conditions=poisoned", "hp=4", "-m", "m1")
	body := h.requests("PATCH /mats/m1")[0].Body
	for _, want := range []string{`"/tokensById/t3/isHidden","value":true`, `"/tokensById/t3/name","value":"7"`, `"/tokensById/t3/conditions","value":["poisoned"]`, `"/tokensById/t3/hitPoints","value":4`} {
		if !strings.Contains(body, want) {
			t.Errorf("the patch lacks %s: %s", want, body)
		}
	}
	for _, bad := range []string{"hidden=maybe", "hp=lots", "conditions=5", "active=1", "x=left", `name={"a":1}`} {
		h.asked = nil
		if code, _, stderr := h.run("mat", "token", "set", "t3", bad, "-m", "m1"); code != 2 || len(h.requests("PATCH /mats/m1")) != 0 {
			t.Errorf("%s was stored: exit %d: %s", bad, code, stderr)
		}
	}
	// A field the CLI does not know is written as given.
	h.asked = nil
	h.must("mat", "token", "set", "t3", "aura=3", "-m", "m1")
	if body := h.requests("PATCH /mats/m1")[0].Body; !strings.Contains(body, `"/tokensById/t3/aura","value":3`) {
		t.Errorf("a field of the app's own: %s", body)
	}
}

func TestATokenIsOnlySentToTheServerItIsFor(t *testing.T) {
	h := newHarness(t, map[string]answer{"GET /auth/whoami": ok(me), "GET /games/g1": ok(map[string]any{"id": "g1"})})
	other := newHarness(t, map[string]answer{"GET /games/g1": ok(map[string]any{"id": "g1"}), "GET /auth/whoami": ok(me)})

	// A stored token, signed in to the first server.
	h.env["BATTLEMAT_TOKEN"], h.stdin = "", "bmat_pat_stored"
	h.must("auth", "login")
	h.stdin = ""
	// Asked to go elsewhere, it does not.
	for _, how := range []func(){
		func() { h.env["BATTLEMAT_URL"] = other.server.URL },
	} {
		how()
		code, _, stderr := h.run("game", "show", "g1")
		if code != 3 || !strings.Contains(stderr, "is not sent to") || len(other.asked) != 0 {
			t.Errorf("exit %d, %d requests at the other server: %s", code, len(other.asked), stderr)
		}
	}
	h.env["BATTLEMAT_URL"] = h.server.URL
	if code, _, stderr := h.run("game", "show", "g1", "--url", other.server.URL); code != 3 || len(other.asked) != 0 {
		t.Errorf("--url took the stored token elsewhere: exit %d: %s", code, stderr)
	}

	// The environment's token goes to the named or the default server, not to the profile's.
	delete(h.env, "BATTLEMAT_URL")
	h.env["BATTLEMAT_TOKEN"] = "bmat_pat_env"
	h.asked = nil
	if code, _, _ := h.run("--timeout", "1", "game", "show", "g1"); code == 0 || len(h.asked) != 0 {
		t.Errorf("the environment's token went to the profile's server: exit %d, %d requests there", code, len(h.asked))
	}
	// --profile is a flag, and comes before the environment's token.
	h.asked = nil
	h.must("game", "show", "g1", "--profile", "default")
	if got := h.requests("GET /games/g1")[0].Header.Get("Authorization"); got != "Bearer bmat_pat_stored" {
		t.Errorf("--profile with BATTLEMAT_TOKEN set sent %q", got)
	}
	// A profile that is not there is said, not papered over.
	if code, _, stderr := h.run("game", "show", "g1", "--profile", "work"); code != 5 || !strings.Contains(errorOf(t, stderr)["message"].(string), `no profile "work"`) {
		t.Errorf("exit %d: %s", code, stderr)
	}
	// A new profile can still be signed in to.
	h.env["BATTLEMAT_TOKEN"], h.env["BATTLEMAT_URL"], h.stdin = "", other.server.URL, "bmat_pat_work"
	if status := h.must("auth", "login", "--profile", "work"); status["source"] != "profile work" {
		t.Errorf("signing a second profile in: %v", status)
	}
	// Signing in again keeps the profile's defaults; another server would not.
	delete(h.env, "BATTLEMAT_URL")
	h.stdin = ""
	h.must("context", "set", "--game", "g1", "--profile", "work")
	h.stdin = "bmat_pat_work"
	h.env["BATTLEMAT_URL"] = other.server.URL
	h.must("auth", "login", "--profile", "work")
	delete(h.env, "BATTLEMAT_URL")
	h.stdin = ""
	if shown := h.must("context", "show", "--profile", "work"); shown["game"] != "g1" {
		t.Errorf("signing in again forgot the profile's game: %v", shown)
	}
}

func TestTheConfigFileIsNotReadAsInput(t *testing.T) {
	h := newHarness(t, map[string]answer{
		"GET /auth/whoami":     ok(me),
		"POST /mats/m1/tokens": func(req asked) (int, any) { return 422, map[string]any{"detail": req.Body} },
		"POST /echo":           func(req asked) (int, any) { return 200, map[string]any{"echo": req.Body} },
	})
	h.env["BATTLEMAT_TOKEN"], h.stdin = "", "bmat_pat_secret"
	h.must("auth", "login")
	config := h.env["BATTLEMAT_CONFIG"]
	for _, args := range [][]string{
		{"mat", "token", "add", "-m", "m1", "--file", config},
		{"api", "POST", "/echo", "--data", "@" + config},
		{"game", "import", config},
	} {
		code, stdout, stderr := h.run(args...)
		if code != 4 || strings.Contains(stdout+stderr, "bmat_pat_secret") || !strings.Contains(stderr, "config file") {
			t.Errorf("%v: exit %d: %s%s", args[:3], code, stdout, stderr)
		}
	}
}

func TestACrashIsAnErrorNotAStackTrace(t *testing.T) {
	h := newHarness(t, map[string]answer{
		"GET /mats/m1": ok(map[string]any{"id": "m1", "data": map[string]any{"revision": 1, "tokensById": map[string]any{"zz": 5}, "tokenOrder": []any{"zz"}}}),
	})
	// A token that is not an object in the state: refused, not crashed on.
	code, _, stderr := h.run("mat", "token", "move", "zz", "1,1", "-m", "m1")
	if failure := errorOf(t, stderr); code != 7 || !strings.Contains(failure["message"].(string), "not an object") {
		t.Errorf("exit %d: %v", code, failure)
	}
	// And a bug, should there be one, is reported as an error.
	app := &App{Program: "battlemat", Stdout: os.Stdout, Stderr: os.Stderr, Env: func(string) string { return "" }}
	parsed, _ := app.Table().Parse([]string{"version"})
	crash := *parsed.Invocation.Command
	crash.Handler = handler(func(*Ctx) error { panic("boom") })
	parsed.Invocation.Command = &crash
	err := (&Ctx{App: app, Inv: parsed.Invocation, Global: parsed.Global}).run()
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Errorf("a crash was not turned into an error: %v", err)
	}
}

func TestAPlayersEditsDoNotRelyOnWhatTheyCannotSee(t *testing.T) {
	h := newHarness(t, map[string]answer{
		"GET /auth/whoami": ok(me),
		"GET /mats/m1": ok(map[string]any{"id": "m1", "data": map[string]any{
			"revision": 3, "objectsById": map[string]any{}, "objectOrder": []any{},
			"tokensById": map[string]any{"mine": map[string]any{"id": "mine", "name": "Hero", "x": 1, "y": 1}}, "tokenOrder": []any{"mine"},
		}}),
		"PATCH /mats/m1": ok(map[string]any{"id": "m1", "revision": 4, "changed": true}),
	})
	// Removing replaces the order: an index in a player's view of it is
	// not the index in the mat, which holds pieces hidden from them.
	h.must("mat", "token", "remove", "mine", "-m", "m1")
	if body := h.requests("PATCH /mats/m1")[0].Body; body != `{"patch":[{"op":"replace","path":"/tokenOrder","value":[]},{"op":"remove","path":"/tokensById/mine"}]}` {
		t.Errorf("removing a token: %s", body)
	}
	// Adding an object does not write the mat's counter, which is the DM's.
	h.asked = nil
	added := h.must("mat", "object", "add", "--at", "2,2", "--emoji", "🌲", "-m", "m1")
	body := h.requests("PATCH /mats/m1")[0].Body
	id := added["objects"].([]any)[0].(string)
	if strings.Contains(body, "nextObjectId") || !strings.HasPrefix(id, "object-") || !strings.Contains(body, `"/objectOrder/-","value":"`+id+`"`) {
		t.Errorf("adding an object: %s", body)
	}
	if query := h.requests("GET /mats/m1")[0].Query; strings.Contains(query, "nextObjectId") {
		t.Errorf("read %s", query)
	}
}

func TestExportAndImportKeepToTheirFolder(t *testing.T) {
	h := newHarness(t, map[string]answer{
		"GET /games/g1/export":   ok(map[string]any{"game": map[string]any{"name": "The Mill"}, "mats": []any{}, "assets": []any{}}),
		"GET /assets/by-content": ok(nil),
		"POST /assets":           ok(map[string]any{"id": "a1"}),
		"POST /games/import":     ok(map[string]any{"dry_run": true}),
	})
	dir := t.TempDir()
	// A folder with anything in it is not written into unasked.
	target := filepath.Join(dir, "proj")
	os.MkdirAll(filepath.Join(target, "assets"), 0o755)
	os.WriteFile(filepath.Join(target, "assets", "shrine.png"), []byte("mine"), 0o644)
	if code, _, stderr := h.run("game", "export", "g1", "-o", target); code != 6 || !strings.Contains(stderr, "not empty") {
		t.Errorf("exported into a folder with files in it: exit %d: %s", code, stderr)
	}
	if data, _ := os.ReadFile(filepath.Join(target, "assets", "shrine.png")); string(data) != "mine" {
		t.Error("a file that was there was written over")
	}
	h.must("game", "export", "g1", "-o", target, "--force")
	h.must("game", "export", "g1", "-o", filepath.Join(dir, "fresh"))

	// A document's images are in its folder: not above it, not anywhere
	// by a path from the root, not through a link that leads out.
	secret := filepath.Join(dir, "private.png")
	os.WriteFile(secret, []byte("\x89PNG private"), 0o644)
	doc := filepath.Join(dir, "doc")
	os.MkdirAll(doc, 0o755)
	os.Symlink(secret, filepath.Join(doc, "link.png"))
	os.WriteFile(filepath.Join(doc, "ok.png"), []byte("\x89PNG fine"), 0o644)
	for name, file := range map[string]string{"above": "../private.png", "from the root": secret, "a link out": "link.png"} {
		h.asked = nil
		encoded, _ := json.Marshal(map[string]any{"assets": []any{map[string]any{"id": "x", "file": file}}, "mats": []any{}})
		os.WriteFile(filepath.Join(doc, "game.json"), encoded, 0o644)
		code, _, stderr := h.run("validate", filepath.Join(doc, "game.json"))
		if code != 7 || !strings.Contains(stderr, "outside the document's folder") || len(h.requests("POST /assets")) != 0 {
			t.Errorf("%s: exit %d, %d uploads: %s", name, code, len(h.requests("POST /assets")), stderr)
		}
	}
	os.WriteFile(filepath.Join(doc, "game.json"), []byte(`{"assets": [{"id": "x", "file": "ok.png"}], "mats": []}`), 0o644)
	h.must("validate", filepath.Join(doc, "game.json"))
}

func TestADateInYAMLIsTheTextItWasWritten(t *testing.T) {
	doc, err := loadDocument([]byte("name: 2024-01-02\nwhen: 2024-01-02T10:00:00Z\nrows: 12\nquoted: \"2024-01-02\"\n"), "x.yaml")
	if err != nil {
		t.Fatal(err)
	}
	m := doc.(map[string]any)
	if m["name"] != "2024-01-02" || m["when"] != "2024-01-02T10:00:00Z" || m["rows"] != float64(12) || m["quoted"] != "2024-01-02" {
		t.Errorf("read as %#v", m)
	}
}

func TestRemovingAllOrOneNotBoth(t *testing.T) {
	h := newHarness(t, map[string]answer{"GET /mats/m1": ok(map[string]any{"id": "m1", "data": map[string]any{"revision": 1, "wallsById": map[string]any{"w1": map[string]any{"id": "w1"}}, "wallOrder": []any{"w1"}}})})
	// "--all false" is not "not all": the word is refused, not taken for a wall and dropped.
	if code, _, stderr := h.run("mat", "wall", "remove", "--all", "false", "-m", "m1"); code != 2 || !strings.Contains(stderr, "not both") {
		t.Errorf("exit %d: %s", code, stderr)
	}
	if code, _, _ := h.run("mat", "wall", "remove", "-m", "m1"); code != 2 {
		t.Errorf("neither a wall nor all: exit %d", code)
	}
}

func TestToolInputsAreCheckedAsTheCommandLineIs(t *testing.T) {
	h := newHarness(t, map[string]answer{"POST /mats/m1/tokens": ok(map[string]any{"tokens": []any{}, "revision": 1})})
	h.stdin = strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"mat_token_add","arguments":{"mat":"m1","at":"1,1","hp":7.5}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"mat_token_add","arguments":{"mat":"m1","at":"1,1","initiative":"high"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"mat_token_add","arguments":{"mat":"m1","at":"1,1","size":"vast"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"mat_token_add","arguments":{"mat":"m1","at":"1,1","hp":7,"size":"large"}}}`,
	}, "\n")
	_, stdout, _ := h.run("mcp")
	lines := strings.Split(strings.TrimSpace(stdout), "\n")
	for i, line := range lines[:3] {
		if !strings.Contains(line, `"isError":true`) {
			t.Errorf("call %d was made with an input the command line refuses: %s", i+1, line)
		}
	}
	if !strings.Contains(lines[3], `"isError":false`) || len(h.requests("POST /mats/m1/tokens")) != 1 {
		t.Errorf("a good call: %s (%d requests)", lines[3], len(h.requests("POST /mats/m1/tokens")))
	}
}

func TestAPinsTriggerIsOnlyMadeWhenAsked(t *testing.T) {
	h := newHarness(t, map[string]answer{"POST /mats/m1/pins": ok(map[string]any{"object": map[string]any{"id": "p1"}, "revision": 1})})
	h.must("pin", "add", "-m", "m1", "--at", "1,1", "--trigger=false", "--trigger-repeat=false")
	if body := h.requests("POST /mats/m1/pins")[0].JSON(t); body["trigger"] != nil {
		t.Errorf("a trigger was made: %v", body)
	}
	h.asked = nil
	h.must("pin", "add", "-m", "m1", "--at", "1,1", "--trigger-crossing")
	if body := h.requests("POST /mats/m1/pins")[0].JSON(t); body["trigger"] == nil {
		t.Errorf("no trigger was made: %v", body)
	}
}
