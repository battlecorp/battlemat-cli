package app

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestEditingAMatInAnEditorSendsWhatChanged(t *testing.T) {
	h := newHarness(t, map[string]answer{
		"GET /mats/m1":   ok(boardState(7)),
		"PATCH /mats/m1": ok(map[string]any{"id": "m1", "revision": 8, "changed": true}),
	})
	h.tty = true
	h.edit = func(path string) error {
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if strings.Contains(string(data), `"revision"`) {
			t.Error("the file to edit holds the revision, which is not the editor's to change")
		}
		return os.WriteFile(path, []byte(strings.Replace(string(data), `"hitPoints": 15`, `"hitPoints": 4`, 1)), 0o600)
	}
	code, stdout, stderr := h.run("mat", "edit", "-m", "m1", "--only", "tokens", "--json")
	if code != 0 || !strings.Contains(stdout, `"revision": 8`) {
		t.Fatalf("exit %d: %s%s", code, stdout, stderr)
	}
	sent := h.requests("PATCH /mats/m1")
	if len(sent) != 1 || sent[0].Header.Get("If-Match") != "7" || sent[0].Body != `{"patch":[{"op":"replace","path":"/tokensById/t3/hitPoints","value":4}]}` {
		t.Errorf("the patch: %+v", sent)
	}

	// Nothing changed, nothing sent.
	h.asked = nil
	h.edit = func(string) error { return nil }
	if code, stdout, _ := h.run("mat", "edit", "-m", "m1", "--json"); code != 0 || !strings.Contains(stdout, `"changed": false`) || len(h.requests("PATCH /mats/m1")) != 0 {
		t.Errorf("an edit that changed nothing: exit %d, %s", code, stdout)
	}
	// It is not a command for a program.
	h.tty = false
	if code, _, _ := h.run("mat", "edit", "-m", "m1"); code != 2 {
		t.Errorf("mat edit ran without a terminal: exit %d", code)
	}
}

func TestWaitingForAGeneratedImage(t *testing.T) {
	polls := 0
	h := newHarness(t, map[string]answer{
		"POST /assets/generate": ok(map[string]any{"id": "a1", "generation_status": "pending"}),
		"GET /assets/a1": func(asked) (int, any) {
			polls++
			if polls < 3 {
				return 200, map[string]any{"id": "a1", "generation_status": "generating"}
			}
			return 200, map[string]any{"id": "a1", "generation_status": "completed", "filename": "altar.png"}
		},
	})
	made := h.must("asset", "generate", "a ruined altar", "--size", "1024x1024", "--wait")
	if made["generation_status"] != "completed" || polls != 3 || len(h.slept) != 2 {
		t.Errorf("made %v after %d polls", made, polls)
	}
	if body := h.requests("POST /assets/generate")[0].JSON(t); body["prompt"] != "a ruined altar" || body["size"] != "1024x1024" {
		t.Errorf("the request: %v", body)
	}
	// Without --wait the pending asset is the answer.
	polls = 0
	if made := h.must("asset", "generate", "a ruined altar"); made["generation_status"] != "pending" || polls != 0 {
		t.Errorf("without --wait: %v", made)
	}
	h.routes["GET /assets/a1"] = ok(map[string]any{"id": "a1", "generation_status": "failed", "generation_error": "the prompt was refused"})
	if code, _, stderr := h.run("asset", "generate", "x", "--wait"); code != 1 || !strings.Contains(stderr, "the prompt was refused") {
		t.Errorf("a failed image: exit %d, %s", code, stderr)
	}
	if code, _, _ := h.run("asset", "generate", "x", "--size", "huge"); code != 2 {
		t.Errorf("a size that is not one: exit %d", code)
	}
}

func TestABodyIsDataWithTheFlagsOverIt(t *testing.T) {
	h := newHarness(t, map[string]answer{
		"PUT /games/g1/details": ok(map[string]any{"id": "g1", "version": "v2"}),
		"PUT /tokens/t1":        ok(map[string]any{"id": "t1"}),
	})
	h.must("game", "update", "g1", "--data", `{"name": "Old", "description": "From data"}`, "--name", "New", "--image", "none", "--if-match", "v1")
	sent := h.requests("PUT /games/g1/details")[0]
	body := sent.JSON(t)
	if body["name"] != "New" || body["description"] != "From data" || body["image_asset_id"] != nil || sent.Header.Get("If-Match") != `"v1"` {
		t.Errorf("the request: %s %v", sent.Body, sent.Header)
	}
	if _, has := body["image_asset_id"]; !has {
		t.Error("none did not clear the image")
	}
	h.must("token", "update", "t1", "--hp", "12", "--hidden", "true", "--dm-notes", "")
	if body := h.requests("PUT /tokens/t1")[0].JSON(t); body["hit_points"] != float64(12) || body["hidden"] != true || body["dm_notes"] != "" {
		t.Errorf("a token's metadata: %v", body)
	}
	if code, _, stderr := h.run("game", "update", "g1", "--data", "{not json"); code != 2 || !strings.Contains(stderr, "--data") {
		t.Errorf("bad --data: exit %d, %s", code, stderr)
	}
}

func TestCallingAnyRoute(t *testing.T) {
	h := newHarness(t, map[string]answer{
		"PATCH /mats/m1": func(req asked) (int, any) {
			return 200, map[string]any{"query": req.Query, "prefer": req.Header.Get("Prefer"), "body": req.Body}
		},
		"GET /skill.md":   ok("# The API\n"),
		"GET /games/gone": func(asked) (int, any) { return 404, map[string]any{"detail": "Game not found"} },
	})
	out := h.must("api", "patch", "/mats/m1?fields=a", "-Q", "b=1", "-H", "Prefer: return=minimal", "-d", `[{"op":"test","path":"/x","value":1}]`)
	if out["query"] != "b=1&fields=a" || out["prefer"] != "return=minimal" || out["body"] != `[{"op":"test","path":"/x","value":1}]` {
		t.Errorf("the request as the server saw it: %v", out)
	}
	if code, stdout, _ := h.run("api", "GET", "/skill.md"); code != 0 || stdout != "# The API\n" {
		t.Errorf("an answer that is not JSON: exit %d, %q", code, stdout)
	}
	code, stdout, stderr := h.run("api", "GET", "/games/gone", "-i")
	var included map[string]any
	json.Unmarshal([]byte(stdout), &included)
	if code != 5 || included["status"] != float64(404) || !strings.Contains(stderr, "Game not found") {
		t.Errorf("--include on a refusal: exit %d, %s", code, stdout)
	}
	for _, args := range [][]string{{"api", "FETCH", "/x"}, {"api", "GET", "x"}, {"api", "GET", "/x", "-Q", "novalue"}} {
		if code, _, _ := h.run(args...); code != 2 {
			t.Errorf("%v: exit %d", args, code)
		}
	}
}

func TestTheCatalogAndCompletion(t *testing.T) {
	h := newHarness(t, nil)
	catalog := h.must("commands")
	names := map[string]map[string]any{}
	for _, raw := range catalog["commands"].([]any) {
		entry := raw.(map[string]any)
		names[entry["command"].(string)] = entry
	}
	move := names["mat token move"]
	if move == nil || move["scope"] != "write" || len(move["routes"].([]any)) != 2 || names["game delete"]["destructive"] != true || names["mat watch"]["interactive"] != true {
		t.Errorf("the catalog: %v", move)
	}
	if len(catalog["flags"].([]any)) == 0 || catalog["program"] != "battlemat" {
		t.Errorf("the catalog's head: %v %v", catalog["program"], catalog["flags"])
	}
	if code, stdout, _ := h.run("__complete", "mat", "tok"); code != 0 || stdout != "token\n" {
		t.Errorf("completion: %q", stdout)
	}
	if code, stdout, _ := h.run("skill"); code != 0 || !strings.HasPrefix(stdout, "# Battlemat CLI guide") {
		t.Errorf("the guide: exit %d", code)
	}
	if code, stdout, _ := h.run("schema", "mat-state"); code != 0 || !strings.Contains(stdout, `"tokensById"`) {
		t.Errorf("the schema: exit %d", code)
	}
	if code, _, _ := h.run("schema", "nonsense"); code != 5 {
		t.Errorf("a schema that is not one: exit %d", code)
	}
	// Nothing above asked the server anything.
	if len(h.asked) != 0 {
		t.Errorf("%d requests were made by commands that explain the CLI", len(h.asked))
	}
}

func TestPaintAndFogAreSentAsTheShapeGiven(t *testing.T) {
	h := newHarness(t, map[string]answer{"POST /mats/m1/overlay": ok(map[string]any{"id": "m1", "revision": 2, "changed": true})})
	cases := []struct {
		args string
		want string
	}{
		{"mat paint --color #33aaff --rect 2,3,4,2", `{"color":"#33aaff","operation":"paint","overlay":"color","rect":{"height":2,"width":4,"x":2,"y":3}}`},
		{"mat paint --erase --cells 5,5|5,6", `{"cells":[[5,5],[5,6]],"operation":"erase","overlay":"color"}`},
		{"mat paint --clear", `{"operation":"clear","overlay":"color"}`},
		{"mat paint --color red --polygon 1,1|4,1|4,4", `{"color":"red","operation":"paint","overlay":"color","polygon":[[[1,1],[4,1],[4,4],[1,1]]]}`},
		{"mat paint --color red --stroke 1,6|6,6 --diameter 2", `{"color":"red","diameter":2,"operation":"paint","overlay":"color","points":[[1,6],[6,6]]}`},
		{"mat fog --fill", `{"operation":"fill","overlay":"fog"}`},
		{"mat fog --cover --rect 0,0,3,3", `{"operation":"paint","overlay":"fog","rect":{"height":3,"width":3,"x":0,"y":0}}`},
		{"mat fog --reveal --cells 3,4", `{"cells":[[3,4]],"operation":"erase","overlay":"fog"}`},
	}
	for _, c := range cases {
		h.asked = nil
		args := strings.Fields(c.args)
		for i := range args {
			args[i] = strings.ReplaceAll(args[i], "|", " ")
		}
		h.must(append(args, "-m", "m1")...)
		if got := h.requests("POST /mats/m1/overlay")[0].Body; got != c.want {
			t.Errorf("%s sent %s, want %s", c.args, got, c.want)
		}
	}
	h.asked = nil
	h.must("mat", "paint", "--color", "red", "--rect", "0,0,1,1", "--if-match", "9", "-m", "m1")
	if got := h.requests("POST /mats/m1/overlay")[0].Header.Get("If-Match"); got != "9" {
		t.Errorf("If-Match: %q", got)
	}
	for _, bad := range []string{
		"mat paint --rect 0,0,1,1", "mat paint --color red", "mat paint --color red --rect 0,0,1", "mat paint --clear --color red",
		"mat paint --color red --rect 0,0,1,1 --cells 1,1", "mat fog --rect 0,0,1,1", "mat fog --fill --rect 0,0,1,1", "mat fog --cover",
		"mat fog --cover --reveal --rect 0,0,1,1", "mat paint --color red --rect 0,0,1,1 --diameter 2",
	} {
		h.asked = nil
		if code, _, _ := h.run(append(strings.Fields(bad), "-m", "m1")...); code != 2 || len(h.asked) != 0 {
			t.Errorf("%s: exit %d after %d requests", bad, code, len(h.asked))
		}
	}
}

func TestInitiativeFollowsTheAppsOrder(t *testing.T) {
	state := map[string]any{"tokensById": map[string]any{
		"a": map[string]any{"id": "a", "name": "Zed", "initiative": 10.0, "initiativeModifier": 2.0},
		"b": map[string]any{"id": "b", "name": "Amy", "initiative": 12.0},
		"c": map[string]any{"id": "c", "name": "Bob", "initiative": 15.0, "trackOrder": false},
		"d": map[string]any{"id": "d", "name": "Cat", "initiative": 3.0, "trackOrder": true},
	}}
	names := func() string {
		var out []string
		for _, token := range turnOrder(state) {
			out = append(out, token["name"].(string))
		}
		return strings.Join(out, " ")
	}
	// By initiative with its modifier, a tie by name; a token not tracked is out.
	if got := names(); got != "Amy Zed Cat" {
		t.Errorf("the order is %q", got)
	}
	// An order set by hand comes first.
	state["tokensById"].(map[string]any)["d"].(map[string]any)["initiativeOrder"] = 0.0
	if got := names(); got != "Cat Amy Zed" {
		t.Errorf("with a place set by hand the order is %q", got)
	}
}

func TestAnOlderServerIsExplained(t *testing.T) {
	h := newHarness(t, map[string]answer{
		"GET /mats/m1/history": func(asked) (int, any) { return 404, map[string]any{"detail": "Not Found"} },
		"GET /health":          ok(map[string]any{"status": "ok", "app_version": "0.59.0"}),
		"GET /games/g1":        func(asked) (int, any) { return 404, map[string]any{"detail": "Game not found"} },
	})
	code, _, stderr := h.run("mat", "history", "-m", "m1")
	if failure := errorOf(t, stderr); code != 5 || !strings.Contains(failure["hint"].(string), "the server is Battlemat 0.59.0: this command needs 0.60.0 or later") {
		t.Errorf("exit %d: %v", code, failure)
	}
	// A thing that is not there is not a route that is not there: the
	// server is not asked its version for it.
	h.asked = nil
	code, _, stderr = h.run("game", "show", "g1")
	if failure := errorOf(t, stderr); code != 5 || failure["hint"] != nil || len(h.requests("GET /health")) != 0 {
		t.Errorf("exit %d: %v, %d health checks", code, failure, len(h.requests("GET /health")))
	}
	// A server new enough simply has no such route: nothing is added.
	h.routes["GET /health"] = ok(map[string]any{"status": "ok", "app_version": "0.61.2"})
	_, _, stderr = h.run("mat", "history", "-m", "m1")
	if failure := errorOf(t, stderr); failure["hint"] != nil {
		t.Errorf("a hint about a server that is new enough: %v", failure)
	}
	for version, older := range map[string]bool{"0.59.9": true, "0.60.0": false, "0.60": false, "1.0.0": false, "0.9.12": true, "dev": false} {
		if olderThan(version, MinServerVersion) != older {
			t.Errorf("olderThan(%q) is %v", version, !older)
		}
	}
}
