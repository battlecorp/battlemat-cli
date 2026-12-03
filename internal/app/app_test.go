package app

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// These tests run commands against a stand-in for the server, and look at
// what was asked of it and what the command printed.

// asked is one request the stand-in server received.
type asked struct {
	Method, Path, Query string
	Header              http.Header
	Body                string
}

// JSON is the request's body, decoded.
func (a asked) JSON(t *testing.T) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal([]byte(a.Body), &out); err != nil {
		t.Fatalf("%s %s was sent a body that is not a JSON object: %q", a.Method, a.Path, a.Body)
	}
	return out
}

// answer is what the stand-in answers a route.
type answer func(req asked) (status int, body any)

type harness struct {
	t      *testing.T
	server *httptest.Server
	routes map[string]answer
	env    map[string]string
	stdin  string
	tty    bool
	slept  []time.Duration
	rolls  []int
	// edit stands in for the user's editor.
	edit func(path string) error

	mu    sync.Mutex
	asked []asked
}

func ok(body any) answer {
	return func(asked) (int, any) { return 200, body }
}

func newHarness(t *testing.T, routes map[string]answer) *harness {
	t.Helper()
	h := &harness{t: t, routes: routes}
	h.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		req := asked{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Header: r.Header, Body: string(body)}
		h.mu.Lock()
		h.asked = append(h.asked, req)
		route, found := h.routes[r.Method+" "+r.URL.Path]
		h.mu.Unlock()
		if !found {
			w.WriteHeader(404)
			io.WriteString(w, `{"detail": "the test has no such route"}`)
			return
		}
		status, payload := route(req)
		if retry, isRetry := payload.(retryAfter); isRetry {
			w.Header().Set("Retry-After", string(retry))
			payload = map[string]any{"detail": "Too many requests"}
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if text, isText := payload.(string); isText {
			io.WriteString(w, text)
			return
		}
		json.NewEncoder(w).Encode(payload)
	}))
	t.Cleanup(h.server.Close)
	h.env = map[string]string{
		"BATTLEMAT_URL": h.server.URL, "BATTLEMAT_TOKEN": "bmat_pat_test_token",
		"BATTLEMAT_CONFIG": filepath.Join(t.TempDir(), "config.json"),
	}
	return h
}

// retryAfter is a 429's answer: the seconds to wait.
type retryAfter string

// run runs a command line and answers its exit code and what it wrote.
func (h *harness) run(args ...string) (code int, stdout, stderr string) {
	h.t.Helper()
	var out, errOut bytes.Buffer
	next := 0
	app := &App{
		Program: "battlemat", Version: "test", Stdin: strings.NewReader(h.stdin), Stdout: &out, Stderr: &errOut,
		StdinTTY: h.tty, StdoutTTY: h.tty, StderrTTY: h.tty,
		Env:  func(name string) string { return h.env[name] },
		Edit: h.edit,
		Sleep: func(_ context.Context, d time.Duration) error {
			h.slept = append(h.slept, d)
			return nil
		},
		Roll: func(sides int) int {
			if next < len(h.rolls) {
				next++
				return h.rolls[next-1]
			}
			return sides
		},
	}
	code = app.Run(context.Background(), args)
	return code, out.String(), errOut.String()
}

// must runs a command that has to succeed, and decodes what it printed.
func (h *harness) must(args ...string) map[string]any {
	h.t.Helper()
	code, stdout, stderr := h.run(args...)
	if code != 0 {
		h.t.Fatalf("%v failed with %d: %s", args, code, stderr)
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(stdout), &out); err != nil {
		h.t.Fatalf("%v printed what is not a JSON object: %q", args, stdout)
	}
	return out
}

// requests are the requests made to a route, in order.
func (h *harness) requests(route string) []asked {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []asked
	for _, req := range h.asked {
		if req.Method+" "+req.Path == route {
			out = append(out, req)
		}
	}
	return out
}

// errorOf decodes the error a command wrote to stderr.
func errorOf(t *testing.T, stderr string) map[string]any {
	t.Helper()
	var out struct {
		Error map[string]any `json:"error"`
	}
	if err := json.Unmarshal([]byte(stderr), &out); err != nil || out.Error == nil {
		t.Fatalf("stderr is not a JSON error: %q", stderr)
	}
	return out.Error
}

var me = map[string]any{"user_id": "u1", "name": "Dana", "is_admin": false, "credential": "api_token", "scopes": []string{"read", "write"}, "expires_at": nil}

func TestRequestsCarryTheTokenAndResultsAreOneLineOfJSON(t *testing.T) {
	h := newHarness(t, map[string]answer{"GET /games/g1": ok(map[string]any{"id": "g1", "name": "A <b> & c"})})
	code, stdout, stderr := h.run("game", "show", "g1")
	if code != 0 || stderr != "" {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if stdout != `{"id":"g1","name":"A <b> & c"}`+"\n" {
		t.Errorf("printed %q", stdout)
	}
	req := h.requests("GET /games/g1")[0]
	if req.Header.Get("Authorization") != "Bearer bmat_pat_test_token" || req.Header.Get("User-Agent") != "battlemat-cli/test" {
		t.Errorf("headers: %v", req.Header)
	}

	// A person at a terminal gets it indented, and lists as tables.
	h.tty = true
	h.routes["GET /users/u1/accessible-games"] = ok([]any{map[string]any{"id": "g1", "name": "The Mill", "user_name": "Dana", "active_mat_id": nil}})
	h.routes["GET /auth/whoami"] = ok(me)
	if _, stdout, _ = h.run("game", "show", "g1"); !strings.Contains(stdout, "{\n  \"id\": \"g1\"") {
		t.Errorf("not indented for a terminal: %q", stdout)
	}
	if _, stdout, _ = h.run("game", "list"); !strings.HasPrefix(stdout, "ID  NAME      DM") || !strings.Contains(stdout, "g1  The Mill  Dana") {
		t.Errorf("not a table: %q", stdout)
	}
	if _, stdout, _ = h.run("game", "list", "--json"); !strings.HasPrefix(stdout, "[") {
		t.Errorf("--json at a terminal is not JSON: %q", stdout)
	}
}

func TestRefusalsHaveTheirKindAndExitCode(t *testing.T) {
	for name, c := range map[string]struct {
		status int
		body   any
		code   int
		kind   string
		says   string
	}{
		"not signed in":   {401, map[string]any{"detail": "Invalid or expired token"}, 3, "auth", "Invalid or expired token"},
		"not allowed":     {403, map[string]any{"detail": "API token requires 'write' scope"}, 4, "forbidden", "requires 'write' scope"},
		"not there":       {404, map[string]any{"detail": "Game not found"}, 5, "not_found", "Game not found"},
		"a conflict":      {409, map[string]any{"detail": "There is no change to undo"}, 6, "conflict", "no change to undo"},
		"bad content":     {400, map[string]any{"detail": "Cells must be inside the board"}, 7, "invalid", "inside the board"},
		"a field's fault": {422, map[string]any{"detail": []any{map[string]any{"loc": []any{"body", "name"}, "msg": "Field required", "type": "missing"}}}, 7, "invalid", "name: Field required"},
		"the server's":    {500, "boom", 9, "network", "500"},
	} {
		h := newHarness(t, map[string]answer{"GET /games/g1": func(asked) (int, any) { return c.status, c.body }})
		code, stdout, stderr := h.run("game", "show", "g1")
		failure := errorOf(t, stderr)
		if code != c.code || failure["kind"] != c.kind || !strings.Contains(failure["message"].(string), c.says) || stdout != "" {
			t.Errorf("%s: exit %d, %v, stdout %q", name, code, failure, stdout)
		}
		if c.status != 500 && failure["status"] != float64(c.status) {
			t.Errorf("%s: the error does not carry the status: %v", name, failure)
		}
	}

	// A person gets a line, not JSON.
	h := newHarness(t, map[string]answer{})
	h.tty = true
	if code, _, stderr := h.run("game", "show", "g1"); code != 5 || !strings.HasPrefix(stderr, "battlemat: the test has no such route") {
		t.Errorf("exit %d, %q", code, stderr)
	}
	// A server that cannot be reached at all.
	h.tty = false
	h.env["BATTLEMAT_URL"] = "http://127.0.0.1:1"
	if code, _, stderr := h.run("game", "show", "g1"); code != 9 || errorOf(t, stderr)["retryable"] != true {
		t.Errorf("exit %d, %q", code, stderr)
	}
	// No token at all is said before anything is sent.
	h.env["BATTLEMAT_TOKEN"] = ""
	if code, _, stderr := h.run("game", "show", "g1"); code != 3 || !strings.Contains(stderr, "not signed in") {
		t.Errorf("exit %d, %q", code, stderr)
	}
}

func TestARateLimitIsWaitedOut(t *testing.T) {
	calls := 0
	h := newHarness(t, map[string]answer{"GET /games/g1": func(asked) (int, any) {
		calls++
		if calls <= 2 {
			return 429, retryAfter("7")
		}
		return 200, map[string]any{"id": "g1"}
	}})
	if out := h.must("game", "show", "g1"); out["id"] != "g1" || calls != 3 {
		t.Errorf("answered %v after %d calls", out, calls)
	}
	if len(h.slept) != 2 || h.slept[0] != 7*time.Second {
		t.Errorf("waited %v", h.slept)
	}

	// It is not waited out for ever, nor when the wait is long.
	calls = -100
	code, _, stderr := h.run("game", "show", "g1")
	if failure := errorOf(t, stderr); code != 8 || failure["kind"] != "rate_limited" || failure["retryable"] != true {
		t.Errorf("exit %d, %v", code, failure)
	}
	h.slept = nil
	h.routes["GET /games/g1"] = func(asked) (int, any) { return 429, retryAfter("600") }
	if code, _, _ := h.run("game", "show", "g1"); code != 8 || len(h.slept) != 0 {
		t.Errorf("exit %d after waiting %v", code, h.slept)
	}
}

func TestGamesAndMatsAreNamedByIDNameOrActive(t *testing.T) {
	h := newHarness(t, map[string]answer{
		"GET /auth/whoami": ok(me),
		"GET /users/u1/accessible-games": ok([]any{
			map[string]any{"id": "g1", "name": "The Mill", "user_name": "Dana"},
			map[string]any{"id": "g2", "name": "Twins", "user_name": "Dana"},
			map[string]any{"id": "g3", "name": "twins", "user_name": "Pat"},
		}),
		"GET /games/g1":        ok(map[string]any{"id": "g1", "name": "The Mill", "active_mat_id": "m2"}),
		"GET /games/g2":        ok(map[string]any{"id": "g2", "name": "Twins", "active_mat_id": nil}),
		"GET /games/g1/mats":   ok([]any{map[string]any{"id": "m1", "name": "Yard"}, map[string]any{"id": "m2", "name": "Cellar"}}),
		"GET /mats/m1/history": ok(map[string]any{"id": "m1"}),
		"GET /mats/m2/history": ok(map[string]any{"id": "m2"}),
	})
	if out := h.must("mat", "history", "-g", "name:the mill", "-m", "name:Yard"); out["id"] != "m1" {
		t.Errorf("a mat by name: %v", out)
	}
	if out := h.must("mat", "history", "-g", "g1"); out["id"] != "m2" {
		t.Errorf("no mat named is the active mat: %v", out)
	}
	h.env["BATTLEMAT_GAME"], h.env["BATTLEMAT_MAT"] = "g1", "m1"
	if out := h.must("mat", "history"); out["id"] != "m1" {
		t.Errorf("the environment's mat: %v", out)
	}
	if out := h.must("mat", "history", "--mat", "active"); out["id"] != "m2" {
		t.Errorf("a flag comes before the environment: %v", out)
	}
	delete(h.env, "BATTLEMAT_GAME")
	delete(h.env, "BATTLEMAT_MAT")

	code, _, stderr := h.run("game", "show", "-g", "name:Twins")
	failure := errorOf(t, stderr)
	if code != 2 || !strings.Contains(failure["message"].(string), "2 games are named") || len(failure["detail"].([]any)) != 2 {
		t.Errorf("an ambiguous name: exit %d, %v", code, failure)
	}
	for args, want := range map[string]int{
		"game show -g name:Nowhere":       5, // no such game
		"mat history -g g1 -m name:Attic": 5, // no such mat
		"mat history -g g2":               5, // no active mat
		"mat history":                     2, // which mat?
		"mat history -m name:Yard":        2, // a named mat needs its game
		"game show":                       2, // which game?
	} {
		if code, _, stderr := h.run(strings.Fields(args)...); code != want {
			t.Errorf("%s: exit %d, want %d (%s)", args, code, want, stderr)
		}
	}
}

// boardState is a mat's state for the board tests.
func boardState(revision int) map[string]any {
	return map[string]any{"id": "m1", "name": "Yard", "data": map[string]any{
		"revision": revision,
		"tokensById": map[string]any{
			"t1": map[string]any{"id": "t1", "name": "Goblin", "x": 3, "y": 4, "hitPoints": 7},
			"t2": map[string]any{"id": "t2", "name": "Goblin", "x": 5, "y": 4, "hitPoints": 7},
			"t3": map[string]any{"id": "t3", "name": "Orc", "x": 1, "y": 1, "hitPoints": 15, "initiative": 12, "trackOrder": true},
		},
		"tokenOrder": []any{"t1", "t2", "t3"},
		"wallsById":  map[string]any{}, "wallOrder": []any{},
	}}
}

func TestABoardVerbSendsOnePatchAtTheRevisionItRead(t *testing.T) {
	h := newHarness(t, map[string]answer{
		"GET /mats/m1":   ok(boardState(7)),
		"PATCH /mats/m1": ok(map[string]any{"id": "m1", "revision": 8, "changed": true}),
	})
	receipt := h.must("mat", "token", "move", "name:Orc", "6,2", "-m", "m1")
	if receipt["revision"] != float64(8) || receipt["changed"] != true || receipt["tokens"].([]any)[0] != "t3" {
		t.Errorf("the receipt: %v", receipt)
	}
	if got := h.requests("GET /mats/m1")[0].Query; got != "fields=tokenOrder%2CtokensById" {
		t.Errorf("read more of the mat than the move needs: %s", got)
	}
	patch := h.requests("PATCH /mats/m1")[0]
	if patch.Header.Get("If-Match") != "7" || patch.Header.Get("Prefer") != "return=minimal" {
		t.Errorf("headers: %v", patch.Header)
	}
	if patch.Body != `{"patch":[{"op":"replace","path":"/tokensById/t3/x","value":6},{"op":"replace","path":"/tokensById/t3/y","value":2}]}` {
		t.Errorf("the patch: %s", patch.Body)
	}

	// A change that changes nothing sends nothing.
	h.asked = nil
	if receipt := h.must("mat", "token", "move", "t3", "1,1", "-m", "m1"); receipt["changed"] != false || len(h.requests("PATCH /mats/m1")) != 0 {
		t.Errorf("a move to where it is: %v", receipt)
	}
	// --dry-run shows the patch and sends nothing.
	receipt = h.must("mat", "token", "set", "t3", "hp=9", "hidden=true", "name=Orc chief", "-m", "m1", "--dry-run")
	ops, _ := json.Marshal(receipt["patch"])
	if len(h.requests("PATCH /mats/m1")) != 0 || receipt["base_revision"] != float64(7) ||
		string(ops) != `[{"op":"replace","path":"/tokensById/t3/hitPoints","value":9},{"op":"add","path":"/tokensById/t3/isHidden","value":true},{"op":"replace","path":"/tokensById/t3/name","value":"Orc chief"}]` {
		t.Errorf("a dry run: %v", receipt)
	}

	// A name two pieces have is refused, unless all of them are meant.
	if code, _, stderr := h.run("mat", "token", "move", "name:Goblin", "--by", "1,0", "-m", "m1"); code != 2 || !strings.Contains(stderr, "2 tokens are named") {
		t.Errorf("an ambiguous piece: exit %d, %s", code, stderr)
	}
	h.must("mat", "token", "move", "name:Goblin", "--by", "1,0", "--all", "-m", "m1")
	if body := h.requests("PATCH /mats/m1")[0].Body; !strings.Contains(body, `"/tokensById/t1/x","value":4`) || !strings.Contains(body, `"/tokensById/t2/x","value":6`) {
		t.Errorf("moving every piece of a name: %s", body)
	}
	if code, _, _ := h.run("mat", "token", "move", "t9", "1,1", "-m", "m1"); code != 5 {
		t.Errorf("a piece that is not there: exit %d", code)
	}
}

func TestAChangeIsMadeAgainWhenTheMatChangedMeanwhile(t *testing.T) {
	revision, patches, always := 7, 0, false
	h := newHarness(t, map[string]answer{
		"GET /mats/m1": func(asked) (int, any) { return 200, boardState(revision) },
		"PATCH /mats/m1": func(req asked) (int, any) {
			patches++
			if patches == 1 || always {
				revision = 9 // someone else got there first
				return 409, map[string]any{"detail": "Mat revision does not match If-Match"}
			}
			return 200, map[string]any{"id": "m1", "revision": 10, "changed": true}
		},
	})
	receipt := h.must("mat", "token", "remove", "t3", "-m", "m1")
	sent := h.requests("PATCH /mats/m1")
	if receipt["revision"] != float64(10) || len(sent) != 2 || sent[0].Header.Get("If-Match") != "7" || sent[1].Header.Get("If-Match") != "9" {
		t.Errorf("the receipt %v after %d patches", receipt, len(sent))
	}
	// The order is replaced, never patched by index: a player's view of
	// it leaves out the pieces hidden from them.
	if sent[1].Body != `{"patch":[{"op":"replace","path":"/tokenOrder","value":["t1","t2"]},{"op":"remove","path":"/tokensById/t3"}]}` {
		t.Errorf("removing a token: %s", sent[1].Body)
	}

	// It is not made again for ever.
	always = true
	if code, _, stderr := h.run("mat", "token", "remove", "t3", "-m", "m1"); code != 6 || len(h.requests("PATCH /mats/m1")) != 2+maxEditAttempts {
		t.Errorf("exit %d after %d patches: %s", code, len(h.requests("PATCH /mats/m1")), stderr)
	}
}

func TestManyOperationsAreOnePatch(t *testing.T) {
	h := newHarness(t, map[string]answer{
		"GET /auth/whoami": ok(me),
		"GET /mats/m1":     ok(boardState(3)),
		"PATCH /mats/m1":   ok(map[string]any{"id": "m1", "revision": 4, "changed": true}),
	})
	h.stdin = `{"do": "token.move", "token": "name:Orc", "to": [2, 2]}
{"do": "token.set", "token": "t1", "set": {"hp": 1, "conditions": ["prone"]}}
{"do": "wall.add", "points": [[0, 0], [4, 0], [4, 3]]}
{"do": "initiative.next"}
`
	receipt := h.must("mat", "do", "-m", "m1")
	if receipt["done"] != float64(4) || len(h.requests("PATCH /mats/m1")) != 1 || len(receipt["walls"].([]any)) != 2 {
		t.Fatalf("the receipt: %v", receipt)
	}
	if got := h.requests("GET /mats/m1")[0].Query; got != "fields=tokenOrder%2CtokensById%2CwallOrder%2CwallsById" {
		t.Errorf("read %s", got)
	}
	body := h.requests("PATCH /mats/m1")[0].Body
	for _, want := range []string{`"/tokensById/t3/x","value":2`, `"/tokensById/t1/hitPoints","value":1`, `"/tokensById/t1/conditions","value":["prone"]`,
		`"/wallOrder/-"`, `"start":{"x":0,"y":0}`, `"/tokensById/t3/isActive","value":true`} {
		if !strings.Contains(body, want) {
			t.Errorf("the patch lacks %s: %s", want, body)
		}
	}

	// One that cannot be made stops them all, and says which.
	h.asked = nil
	h.stdin = `[{"do": "token.move", "token": "t1", "to": [1, 1]}, {"do": "token.move", "token": "t9", "to": [1, 1]}]`
	code, _, stderr := h.run("mat", "do", "-m", "m1")
	if code != 5 || !strings.Contains(stderr, "operation 2 (token.move)") || len(h.requests("PATCH /mats/m1")) != 0 {
		t.Errorf("exit %d: %s", code, stderr)
	}
	h.stdin = `{"do": "token.dance"}`
	if code, _, stderr := h.run("mat", "do", "-m", "m1"); code != 2 || !strings.Contains(stderr, "no operation") {
		t.Errorf("an unknown operation: exit %d: %s", code, stderr)
	}
}

func TestSigningInWithAPastedToken(t *testing.T) {
	h := newHarness(t, map[string]answer{"GET /auth/whoami": func(req asked) (int, any) {
		if req.Header.Get("Authorization") != "Bearer bmat_pat_pasted" {
			return 401, map[string]any{"detail": "Invalid or expired token"}
		}
		return 200, me
	}})
	h.env["BATTLEMAT_TOKEN"] = ""
	h.stdin = "  bmat_pat_pasted\n"
	status := h.must("auth", "login")
	if status["name"] != "Dana" || status["source"] != "profile default" {
		t.Errorf("the login printed %v", status)
	}
	config := h.env["BATTLEMAT_CONFIG"]
	data, err := os.ReadFile(config)
	if err != nil || !strings.Contains(string(data), `"token": "bmat_pat_pasted"`) || !strings.Contains(string(data), `"user_id": "u1"`) {
		t.Fatalf("the config file: %s %v", data, err)
	}
	if info, _ := os.Stat(config); info.Mode().Perm() != 0o600 {
		t.Errorf("the config file can be read by others: %v", info.Mode().Perm())
	}
	// The stored token is used from then on, and the environment's comes first.
	h.stdin = ""
	if status := h.must("auth", "status"); status["source"] != "profile default" {
		t.Errorf("status: %v", status)
	}
	h.env["BATTLEMAT_TOKEN"] = "bmat_pat_other"
	if code, _, _ := h.run("auth", "status"); code != 3 {
		t.Errorf("the environment's token was not the one used: exit %d", code)
	}
	h.env["BATTLEMAT_TOKEN"] = ""

	// A token the server does not know is not kept.
	h.stdin = "bmat_pat_wrong"
	if code, _, stderr := h.run("auth", "login", "--profile", "work"); code != 3 || !strings.Contains(stderr, "does not accept that token") {
		t.Errorf("exit %d: %s", code, stderr)
	}
	if data, _ := os.ReadFile(config); strings.Contains(string(data), "bmat_pat_wrong") {
		t.Error("a refused token was stored")
	}
	// Nor is one ever taken from the command line.
	if code, _, _ := h.run("auth", "login", "bmat_pat_pasted"); code != 2 {
		t.Errorf("a token as an argument: exit %d", code)
	}

	h.stdin = ""
	if out := h.must("auth", "logout"); out["signed_out"] != true {
		t.Errorf("logout: %v", out)
	}
	if code, _, _ := h.run("auth", "status"); code != 3 {
		t.Errorf("still signed in after logout: exit %d", code)
	}
}

func TestSigningInByDeviceLogin(t *testing.T) {
	polls := 0
	h := newHarness(t, map[string]answer{
		"POST /auth/device": ok(map[string]any{"device_code": "secret-device-code", "user_code": "WDJB-MJHT",
			"verification_uri": "https://battlemat.app/device", "verification_uri_complete": "https://battlemat.app/device?code=WDJB-MJHT",
			"expires_in": 900, "interval": 5}),
		"POST /auth/device/token": func(req asked) (int, any) {
			polls++
			switch polls {
			case 1:
				return 400, map[string]any{"detail": "authorization_pending"}
			case 2:
				return 400, map[string]any{"detail": "slow_down"}
			}
			return 200, map[string]any{"token": "bmat_pat_device", "name": "CLI"}
		},
		"GET /auth/whoami": ok(me),
	})
	h.env["BATTLEMAT_TOKEN"] = ""
	code, stdout, stderr := h.run("auth", "login", "--device", "--name", "CLI on test-box", "--scopes", "read")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	lines := strings.Split(strings.TrimSpace(stdout), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], `"user_code":"WDJB-MJHT"`) || strings.Contains(stdout, "secret-device-code") {
		t.Errorf("a program is not told the code first, or is told the device code: %q", stdout)
	}
	if stderr != "" {
		t.Errorf("a program's stderr is not left for errors: %q", stderr)
	}
	start := h.requests("POST /auth/device")[0]
	if start.Header.Get("Authorization") != "" || start.JSON(t)["client_name"] != "CLI on test-box" || start.JSON(t)["scopes"].([]any)[0] != "read" {
		t.Errorf("the login was started with %s %v", start.Body, start.Header)
	}
	if polls != 3 || len(h.slept) != 3 || h.slept[0] != 5*time.Second || h.slept[2] != 6*time.Second {
		t.Errorf("%d polls, waiting %v", polls, h.slept)
	}
	if data, _ := os.ReadFile(h.env["BATTLEMAT_CONFIG"]); !strings.Contains(string(data), "bmat_pat_device") {
		t.Errorf("the token was not stored: %s", data)
	}

	h.routes["POST /auth/device/token"] = func(asked) (int, any) { return 400, map[string]any{"detail": "access_denied"} }
	if code, _, stderr := h.run("auth", "login", "--device", "--profile", "other"); code != 3 || !strings.Contains(stderr, "refused in the app") {
		t.Errorf("a refused login: exit %d: %s", code, stderr)
	}
	// A person at a terminal is told the code on stderr, and is not shown it as JSON.
	h.tty = true
	if _, stdout, stderr := h.run("auth", "login", "--device", "--profile", "other"); !strings.Contains(stderr, "enter the code WDJB-MJHT") || strings.Contains(stdout, "user_code") {
		t.Errorf("at a terminal: stdout %q, stderr %q", stdout, stderr)
	}
}

func TestDestructiveCommandsNeedYesWhenNobodyCanBeAsked(t *testing.T) {
	h := newHarness(t, map[string]answer{"DELETE /games/g1": ok(map[string]any{"message": "Game deleted successfully"})})
	if code, _, stderr := h.run("game", "delete", "g1"); code != 2 || !strings.Contains(stderr, "needs --yes") || len(h.requests("DELETE /games/g1")) != 0 {
		t.Errorf("deleted without being told to: exit %d: %s", code, stderr)
	}
	if code, _, _ := h.run("game", "delete", "g1", "--yes"); code != 0 || len(h.requests("DELETE /games/g1")) != 1 {
		t.Errorf("--yes did not delete: exit %d", code)
	}
	// A person is asked, and "no" is the default.
	h.tty, h.stdin = true, "\n"
	if code, _, stderr := h.run("game", "delete", "g1"); code != 1 || !strings.Contains(stderr, "[y/N]") || len(h.requests("DELETE /games/g1")) != 1 {
		t.Errorf("an unanswered question deleted: exit %d: %s", code, stderr)
	}
	h.stdin = "y\n"
	if code, _, _ := h.run("game", "delete", "g1"); code != 0 || len(h.requests("DELETE /games/g1")) != 2 {
		t.Errorf("yes did not delete: exit %d", code)
	}
}

func TestRollingDice(t *testing.T) {
	h := newHarness(t, map[string]answer{
		"GET /auth/whoami":     ok(me),
		"POST /games/g1/rolls": ok(map[string]any{"id": 41}),
	})
	h.rolls = []int{4, 2, 1}
	out := h.must("roll", "2d6+1d4+3", "-g", "g1", "-m", "m1", "--show")
	if out["result"] != float64(10) || out["logged"] != true || out["shown_at"] != "m1" {
		t.Errorf("the roll: %v", out)
	}
	entry := h.requests("POST /games/g1/rolls")[0].JSON(t)
	if entry["roll_expression"] != "2d6+1d4+3" || entry["result"] != float64(10) || entry["user_id"] != "u1" || entry["username"] != "Dana" || entry["mat_id"] != "m1" {
		t.Errorf("the log entry: %v", entry)
	}
	// Without a game the dice are only rolled.
	h.asked, h.rolls = nil, nil
	if out := h.must("roll", "d20-1"); out["result"] != float64(19) || out["logged"] != false || len(h.asked) != 0 {
		t.Errorf("a roll with no game: %v, %d requests", out, len(h.asked))
	}
	for _, bad := range []string{"", "2d", "d1", "101d6", "2x6", "3+", "seven"} {
		if code, _, _ := h.run("roll", bad); code != 2 {
			t.Errorf("%q was rolled", bad)
		}
	}
}

func TestParsingDice(t *testing.T) {
	for expression, want := range map[string]string{"d20": "1d20", "2D6 + 3": "2d6+3", "1d20-1": "1d20-1", "2d6+1d4-1d8+2-1": "2d6+1d4-1d8+1", "3+1d4": "1d4+3"} {
		terms, modifier, err := parseDice(expression)
		if err != nil || formatDice(terms, modifier) != want {
			t.Errorf("%q is read as %q, %v; want %q", expression, formatDice(terms, modifier), err, want)
		}
	}
}

func TestImportingAGameUploadsItsImagesAndPaintsItsShapes(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "assets"), 0o755)
	os.WriteFile(filepath.Join(dir, "assets", "yard.png"), []byte("\x89PNG not really"), 0o644)
	os.WriteFile(filepath.Join(dir, "game.yaml"), []byte(`
game: {name: The Mill, active_mat: yard}
assets:
  - {id: map, file: assets/yard.png}
mats:
  - id: yard
    name: Yard
    background: map
    state: {gridSize: {rows: 12, columns: 16}}
    paint:
      - {color: "#33aaff", rect: [0, 9, 16, 3]}
    fog:
      - {operation: fill}
      - {operation: reveal, cells: [[3, 4], [4, 4]]}
  - {id: cellar, name: Cellar}
tokens:
  - {id: miller, mat: yard, name: The miller, hit_points: 9}
`), 0o644)

	var imported map[string]any
	h := newHarness(t, map[string]answer{
		"GET /assets/by-content": ok(nil),
		"POST /assets":           ok(map[string]any{"id": "asset-9", "duplicate": false}),
		"POST /games/import": func(req asked) (int, any) {
			json.Unmarshal([]byte(req.Body), &imported)
			if req.Query == "dry_run=true" {
				return 200, map[string]any{"dry_run": true, "name": "The Mill", "mats": 2}
			}
			return 200, map[string]any{"game": map[string]any{"id": "g9"}, "ids": map[string]any{"mats": map[string]any{"yard": "mat-1", "cellar": "mat-2"}}}
		},
		"POST /mats/mat-1/overlay": ok(map[string]any{"id": "mat-1", "revision": 1, "changed": true}),
	})
	out := h.must("game", "import", filepath.Join(dir, "game.yaml"))
	if out["shapes"].(map[string]any)["applied"] != float64(3) || out["images"].(map[string]any)["uploaded"] != float64(1) {
		t.Errorf("the receipt: %v", out)
	}
	// The document the server was sent is its own format: the image by its
	// asset, and no shapes.
	asset := imported["assets"].([]any)[0].(map[string]any)
	yard := imported["mats"].([]any)[0].(map[string]any)
	if asset["asset_id"] != "asset-9" || asset["file"] != nil || yard["paint"] != nil || yard["fog"] != nil {
		t.Errorf("the document sent: %v", imported)
	}
	if rows := yard["state"].(map[string]any)["gridSize"].(map[string]any)["rows"]; rows != float64(12) {
		t.Errorf("a YAML number was not sent as a number: %#v", rows)
	}
	upload := h.requests("POST /assets")[0]
	if !strings.HasPrefix(upload.Header.Get("Content-Type"), "multipart/form-data") || !strings.Contains(upload.Body, `filename="yard.png"`) || !strings.Contains(upload.Body, "image/png") {
		t.Errorf("the upload: %v %q", upload.Header, upload.Body)
	}
	overlays := h.requests("POST /mats/mat-1/overlay")
	if len(overlays) != 3 || overlays[0].Body != `{"color":"#33aaff","operation":"paint","overlay":"color","rect":{"height":3,"width":16,"x":0,"y":9}}` ||
		overlays[1].Body != `{"operation":"fill","overlay":"fog"}` || overlays[2].Body != `{"cells":[[3,4],[4,4]],"operation":"erase","overlay":"fog"}` {
		t.Errorf("the shapes: %v", overlays)
	}

	// A dry run checks the document and paints nothing.
	h.asked = nil
	out = h.must("validate", filepath.Join(dir, "game.yaml"))
	if out["dry_run"] != true || out["shapes"].(map[string]any)["would_apply"] != float64(3) || len(h.requests("POST /mats/mat-1/overlay")) != 0 {
		t.Errorf("a dry run: %v", out)
	}
	if h.requests("POST /games/import")[0].Query != "dry_run=true" {
		t.Errorf("a dry run was not asked for")
	}

	// A shape that makes no sense is refused before anything is sent.
	h.asked = nil
	os.WriteFile(filepath.Join(dir, "bad.json"), []byte(`{"mats": [{"id": "a", "paint": [{"rect": [0, 0, 1, 1]}]}]}`), 0o644)
	if code, _, stderr := h.run("game", "import", filepath.Join(dir, "bad.json")); code != 7 || !strings.Contains(stderr, "needs a color") || len(h.asked) != 0 {
		t.Errorf("exit %d after %d requests: %s", code, len(h.asked), stderr)
	}
}

func TestTheMCPModeOffersCommandsAsTools(t *testing.T) {
	h := newHarness(t, map[string]answer{
		"GET /mats/m1":     ok(boardState(7)),
		"PATCH /mats/m1":   ok(map[string]any{"id": "m1", "revision": 8, "changed": true}),
		"DELETE /games/g1": ok(map[string]any{"message": "deleted"}),
	})
	h.stdin = strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"mat_token_move","arguments":{"token":"t3","to":"6,2","mat":"m1"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"mat_token_move","arguments":{"token":"t9","to":"6,2","mat":"m1"}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"game_delete","arguments":{"game":"g1"}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"game_delete","arguments":{"game":"g1","yes":true}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"auth_token","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"mat_token_move","arguments":{"token":"t3","colour":"red"}}}`,
		`not json`,
	}, "\n")
	code, stdout, stderr := h.run("mcp")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	replies := map[float64]map[string]any{}
	count := 0
	for _, line := range strings.Split(strings.TrimSpace(stdout), "\n") {
		var reply map[string]any
		if err := json.Unmarshal([]byte(line), &reply); err != nil {
			t.Fatalf("a reply is not JSON: %q", line)
		}
		count++
		if id, ok := reply["id"].(float64); ok {
			replies[id] = reply
		}
	}
	if count != 9 { // every request with an id, and the line that was not JSON
		t.Errorf("%d replies", count)
	}
	result := func(id float64) map[string]any { r, _ := replies[id]["result"].(map[string]any); return r }
	text := func(id float64) string {
		return result(id)["content"].([]any)[0].(map[string]any)["text"].(string)
	}
	if result(1)["protocolVersion"] != "2025-06-18" || result(1)["serverInfo"].(map[string]any)["name"] != "battlemat" {
		t.Errorf("initialize: %v", replies[1])
	}
	tools := map[string]map[string]any{}
	for _, raw := range result(2)["tools"].([]any) {
		tool := raw.(map[string]any)
		tools[tool["name"].(string)] = tool
	}
	move := tools["mat_token_move"]["inputSchema"].(map[string]any)
	if move == nil || move["required"].([]any)[0] != "token" || move["properties"].(map[string]any)["dry_run"].(map[string]any)["type"] != "boolean" {
		t.Errorf("the tool for a command: %v", tools["mat_token_move"])
	}
	for _, name := range []string{"auth_token", "mat_watch", "mcp", "mat_edit", "auth_login"} {
		if _, offered := tools[name]; offered {
			t.Errorf("%s is offered as a tool", name)
		}
	}
	if result(3)["isError"] != false || !strings.Contains(text(3), `"revision":8`) {
		t.Errorf("a call: %v", replies[3])
	}
	if result(4)["isError"] != true || !strings.Contains(text(4), `"kind":"not_found"`) {
		t.Errorf("a call that fails: %v", replies[4])
	}
	if result(5)["isError"] != true || len(h.requests("DELETE /games/g1")) != 1 || result(6)["isError"] != false {
		t.Errorf("a destructive tool without yes: %v, then with: %v", replies[5], replies[6])
	}
	if replies[7]["error"] == nil || result(8)["isError"] != true {
		t.Errorf("a tool that is not one: %v; an input that is not one: %v", replies[7], replies[8])
	}
}

func TestDocumentsAreReadAsJSONWouldBe(t *testing.T) {
	doc, err := loadDocument([]byte("rows: 12\nwidth: 0.5\nnames: [a, b]\nnested: {on: true, n: 3}\n"), "x.yaml")
	if err != nil {
		t.Fatal(err)
	}
	m := doc.(map[string]any)
	if m["rows"] != float64(12) || m["width"] != 0.5 || m["nested"].(map[string]any)["n"] != float64(3) || m["names"].([]any)[1] != "b" {
		t.Errorf("YAML was read as %#v", doc)
	}
	list, err := loadList([]byte("{\"do\": \"a\"}\n{\"do\": \"b\"}\n"), "-", "operations")
	if err != nil || len(list) != 2 || list[1]["do"] != "b" {
		t.Errorf("one object to a line: %v, %v", list, err)
	}
	if list, err = loadList([]byte(`{"tokens": [{"x": 1}, {"x": 2}]}`), "t.json", "tokens"); err != nil || len(list) != 2 {
		t.Errorf("a list under a key: %v, %v", list, err)
	}
	if _, err := loadDocument([]byte("{not json"), "x.json"); err == nil {
		t.Error("bad JSON was read")
	}
}
