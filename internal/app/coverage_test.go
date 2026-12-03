package app

import (
	"encoding/json"
	"os"
	"sort"
	"strings"
	"testing"

	"github.com/battlecorp/battlemat-cli/internal/cli"
)

// excluded are the published routes no command uses, each with why. A
// route added to the API must be given a command or a reason here.
var excluded = map[string]string{
	"POST /users":                                   "signing up is the app's: it needs an emailed link",
	"DELETE /users/{user_id}":                       "deleting an account is done in the app, where it is confirmed",
	"POST /auth/email":                              "signing in by emailed link is the app's; the CLI holds an API token",
	"POST /auth/login":                              "signing in by emailed link is the app's; the CLI holds an API token",
	"POST /auth/refresh":                            "access tokens are the app's; an API token is not refreshed",
	"GET /games/{game_id}/invite":                   "the public invite page's route",
	"POST /games/{game_id}/join":                    "joining by invite is done in the app, by the player",
	"GET /guests/me":                                "a guest's own session; the CLI acts as a user",
	"DELETE /guests/me":                             "a guest's own session; the CLI acts as a user",
	"GET /mats/{mat_id}/guest-join":                 "a guest joining without an account, in the app",
	"POST /mats/{mat_id}/guest-join":                "a guest joining without an account, in the app",
	"GET /assets/{asset_id}/data":                   "redirects to the CDN; asset download reads /content, which always answers the bytes",
	"GET /adventures/{adventure}/images/{image_id}": "an adventure page's images, for a browser",
}

func publishedRoutes(t *testing.T) []string {
	t.Helper()
	data, err := os.ReadFile("../../contract/openapi.json")
	if err != nil {
		t.Fatalf("the copy of the server's API document is missing: %v", err)
	}
	var doc struct {
		Paths map[string]map[string]json.RawMessage `json:"paths"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("contract/openapi.json is not valid: %v", err)
	}
	var routes []string
	for path, methods := range doc.Paths {
		for method := range methods {
			switch method {
			case "get", "post", "put", "patch", "delete":
				routes = append(routes, strings.ToUpper(method)+" "+path)
			}
		}
	}
	sort.Strings(routes)
	return routes
}

// TestEveryPublishedRouteHasACommandOrAReason holds the CLI to the API:
// every operation in the server's published document is used by a command
// or excluded on purpose.
func TestEveryPublishedRouteHasACommandOrAReason(t *testing.T) {
	used := map[string][]string{}
	for _, cmd := range (&App{Program: "battlemat"}).Table().Commands {
		for _, route := range cmd.Routes {
			used[route] = append(used[route], cmd.Name())
		}
	}
	published := map[string]bool{}
	for _, route := range publishedRoutes(t) {
		published[route] = true
		_, isUsed := used[route]
		reason, isExcluded := excluded[route]
		switch {
		case isUsed && isExcluded:
			t.Errorf("%s is used by %q and also excluded (%s): take it off the list", route, used[route][0], reason)
		case !isUsed && !isExcluded:
			t.Errorf("%s has no command: give it one, or a reason in the excluded list", route)
		}
	}
	for route := range excluded {
		if !published[route] {
			t.Errorf("%s is excluded and is not a published route any more: take it off the list", route)
		}
	}
	// Routes a command names must be written as the server writes them.
	// Those that are not in the published document are the ones the
	// server leaves out of it on purpose.
	unpublished := map[string]bool{
		"GET /health": true, "WEBSOCKET /ws": true, "POST /mats/{mat_id}/ai-command": true,
		"POST /mats/{mat_id}/ai-command-jobs": true, "GET /mats/{mat_id}/ai-command-jobs": true,
	}
	for route, commands := range used {
		if !published[route] && !unpublished[route] {
			t.Errorf("%q names the route %s, which the server's document does not have", commands[0], route)
		}
	}
}

// TestCommandTableIsSound checks what the table promises its readers.
func TestCommandTableIsSound(t *testing.T) {
	table := (&App{Program: "battlemat"}).Table()
	seen := map[string]bool{}
	for _, cmd := range table.Commands {
		name := cmd.Name()
		if seen[name] {
			t.Errorf("%q is in the table twice", name)
		}
		seen[name] = true
		if cmd.Handler == nil {
			t.Errorf("%q cannot be run", name)
		}
		if cmd.Summary == "" || strings.HasSuffix(cmd.Summary, ".") {
			t.Errorf("%q needs a summary, without a full stop: %q", name, cmd.Summary)
		}
		flags := map[string]bool{}
		shorts := map[string]bool{}
		for _, flag := range cmd.Flags {
			if flags[flag.Name] {
				t.Errorf("%q has the flag --%s twice", name, flag.Name)
			}
			flags[flag.Name] = true
			if flag.Usage == "" {
				t.Errorf("%q: --%s has no usage", name, flag.Name)
			}
			if flag.Short != "" {
				if shorts[flag.Short] {
					t.Errorf("%q has the short flag -%s twice", name, flag.Short)
				}
				shorts[flag.Short] = true
			}
			for _, global := range table.Global {
				if global.Name == flag.Name || (flag.Short != "" && global.Short == flag.Short) {
					t.Errorf("%q: --%s clashes with a flag every command takes", name, flag.Name)
				}
			}
		}
		for i, arg := range cmd.Args {
			if (arg.Variadic || arg.Optional) && i != len(cmd.Args)-1 && !(arg.Optional && allOptional(cmd.Args[i:])) {
				t.Errorf("%q: <%s> is optional or takes the rest, so it must come last", name, arg.Name)
			}
		}
	}
}

func allOptional(args []cli.Arg) bool {
	for _, arg := range args {
		if !arg.Optional {
			return false
		}
	}
	return true
}
