package app

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/battlecorp/battlemat-cli/internal/fail"
)

// MinServerVersion is the oldest server the CLI is written for: the first
// with API tokens on the websocket and the routes for paint, undo, placing
// tokens, device logins and whole-game documents.
const MinServerVersion = "0.60.0"

// explainOldServer adds a hint to a failure that an older server would
// explain: a route it does not have. The server is asked its version only
// then, never before a command runs.
func (c *Ctx) explainOldServer(failure *fail.Error) {
	missing := (failure.Status == 404 && failure.Message == "Not Found") || failure.Status == 405
	if !missing || failure.Hint != "" || c.client == nil || (c.Inv != nil && c.Inv.Command.Name() == "api") {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(c.Context), 5*time.Second)
	defer cancel()
	var health map[string]any
	if err := c.client.Get(ctx, "/health", nil, &health); err != nil {
		failure.Hint = "the server has no such route: it may be older than " + MinServerVersion + ", which this command needs"
		return
	}
	version := text(health["app_version"])
	if olderThan(version, MinServerVersion) {
		failure.Hint = "the server is Battlemat " + version + ": this command needs " + MinServerVersion + " or later"
	}
}

// olderThan compares two versions written as numbers joined by dots.
func olderThan(version, than string) bool {
	a, b := strings.Split(version, "."), strings.Split(than, ".")
	for i := 0; i < len(a) || i < len(b); i++ {
		var x, y int
		if i < len(a) {
			n, err := strconv.Atoi(a[i])
			if err != nil {
				return false // not a version this can read: say nothing
			}
			x = n
		}
		if i < len(b) {
			y, _ = strconv.Atoi(b[i])
		}
		if x != y {
			return x < y
		}
	}
	return false
}
