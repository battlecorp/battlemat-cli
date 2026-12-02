package app

import (
	"io"
	"os"
	"strings"
	"time"

	"github.com/battlecorp/battlemat-cli/internal/api"
	"github.com/battlecorp/battlemat-cli/internal/cli"
	"github.com/battlecorp/battlemat-cli/internal/config"
	"github.com/battlecorp/battlemat-cli/internal/fail"
)

func authCommands() []*cli.Command {
	return []*cli.Command{
		{
			Path: words("auth login"), Summary: "Sign in with an API token, pasted or from a device login",
			Help: `Without flags, paste an API token made in the app: User Settings on the
games page, API Tokens. It is read from a hidden prompt, or from stdin when
stdin is not a terminal, and never from the command line.

With --device there is no token to paste: the command shows a short code,
you approve it in the app, and the CLI is given a token of its own, named
for this machine. A device login's token may read and change, not administer.

Agents and scripts need no login: set BATTLEMAT_TOKEN.`,
			Flags: []cli.Flag{
				{Name: "device", Kind: cli.Bool, Usage: "Sign in by approving a code in the app"},
				{Name: "with-token", Kind: cli.Bool, Usage: "Read the token from stdin"},
				{Name: "name", Value: "<name>", Usage: "Device login: what the token is called in the app (Battlemat CLI on <this machine>)"},
				{Name: "scopes", Kind: cli.List, Value: "<scopes>", Usage: "Device login: read, or read,write (the default)"},
				{Name: "expires-days", Kind: cli.Int, Value: "<days>", Usage: "Device login: the token expires after this many days (1 to 366)"},
				{Name: "agent", Kind: cli.Bool, Usage: "Device login: mark the token as an agent's"},
				{Name: "open", Kind: cli.Bool, Usage: "Device login: open the approval page in a browser"},
			},
			Examples:    []string{"battlemat auth login", "battlemat auth login --device", "battlemat auth login --with-token < token.txt"},
			Routes:      []string{"GET /auth/whoami", "POST /auth/device", "POST /auth/device/token"},
			Interactive: true,
			Handler:     handler(authLogin),
		},
		{
			Path: words("auth status"), Summary: "Show who is signed in, where, and what the token may do",
			Routes: []string{"GET /auth/whoami"}, Scope: "read", Handler: handler(authStatus),
		},
		{
			Path: words("auth logout"), Summary: "Forget the stored token",
			Help:    "The token is forgotten here and keeps working elsewhere until it is revoked in the app: User Settings, API Tokens.",
			Handler: handler(authLogout),
		},
		{
			Path: words("auth token"), Summary: "Print the token in use, for another program",
			Handler: handler(func(c *Ctx) error {
				token, _, err := c.Token()
				if err != nil {
					return err
				}
				if token == "" {
					return fail.New(fail.Auth, "not signed in")
				}
				_, err = io.WriteString(c.Stdout, token+"\n")
				return err
			}),
		},
		{
			Path: words("auth profiles"), Summary: "List the stored profiles",
			Handler: handler(authProfiles),
		},
		{
			Path: words("auth use"), Summary: "Make a stored profile the one commands use",
			Args:    []cli.Arg{{Name: "profile", Usage: "The profile's name"}},
			Handler: handler(authUse),
		},
		{
			Path: words("context show"), Summary: "Show the game and mat commands default to",
			Handler: handler(contextShow),
		},
		{
			Path: words("context set"), Summary: "Set the game and mat commands default to, in the profile",
			Help:    "The environment (BATTLEMAT_GAME, BATTLEMAT_MAT) and the --game and --mat flags still come first.",
			Flags:   []cli.Flag{gameFlag(), matFlag()},
			Handler: handler(contextSet),
		},
		{
			Path: words("context clear"), Summary: "Forget the profile's default game and mat",
			Handler: handler(func(c *Ctx) error {
				profile, name, err := c.storedProfile()
				if err != nil {
					return err
				}
				profile.Game, profile.Mat = "", ""
				if err := c.cfg.Save(); err != nil {
					return fail.New(fail.Other, "%v", err)
				}
				return c.Print(map[string]any{"profile": name, "game": nil, "mat": nil})
			}),
		},
	}
}

func authLogin(c *Ctx) error {
	base, err := c.BaseURL()
	if err != nil {
		return err
	}
	var token string
	if c.Inv.Bool("device") {
		if token, err = deviceLogin(c); err != nil {
			return err
		}
	} else {
		for _, flag := range []string{"name", "scopes", "expires-days", "agent", "open"} {
			if c.Inv.Has(flag) {
				return fail.Usagef("--%s goes with --device", flag)
			}
		}
		if token, err = pastedToken(c); err != nil {
			return err
		}
	}

	// Whoever the token is, it is checked before it is kept.
	client := c.newClient(base, token)
	var me whoami
	if err := client.Get(c, "/auth/whoami", nil, &me); err != nil {
		if failure := fail.From(err); failure.Kind == fail.Auth {
			failure.Message = "the server does not accept that token"
			failure.Hint = "make one in the app: User Settings on the games page, API Tokens"
		}
		return err
	}

	file, err := c.Config()
	if err != nil {
		return err
	}
	name, err := c.ProfileName()
	if err != nil {
		return err
	}
	profile := file.Profile(name)
	if profileURL(profile) != base || profile.UserID != me.UserID {
		// Another server or another account: its defaults do not carry over.
		profile.Game, profile.Mat = "", ""
	}
	profile.Token, profile.UserID, profile.UserName = token, me.UserID, me.Name
	profile.URL = ""
	if base != config.DefaultURL {
		profile.URL = base
	}
	if file.Current == "" {
		file.Current = name
	}
	if err := file.Save(); err != nil {
		return fail.New(fail.Other, "%v", err)
	}
	c.me, c.client = &me, client
	if c.Env("BATTLEMAT_TOKEN") != "" {
		c.Notef("note: BATTLEMAT_TOKEN is set and is used instead of the stored token")
	}
	return c.Print(statusOf(&me, base, "profile "+name))
}

// pastedToken reads a token a person made in the app.
func pastedToken(c *Ctx) (string, error) {
	var token string
	if c.Inv.Bool("with-token") || !c.StdinTTY {
		data, err := io.ReadAll(io.LimitReader(c.Stdin, 4096))
		if err != nil {
			return "", fail.New(fail.Other, "cannot read stdin: %v", err)
		}
		token = strings.TrimSpace(string(data))
	} else {
		if c.ReadSecret == nil {
			return "", fail.Usagef("this terminal cannot hide what is typed: give the token on stdin with --with-token")
		}
		c.Notef("Make an API token in the app: User Settings on the games page, API Tokens.")
		secret, err := c.ReadSecret("Paste the token: ")
		if err != nil {
			return "", fail.New(fail.Other, "cannot read the token: %v", err)
		}
		token = strings.TrimSpace(secret)
	}
	if token == "" {
		return "", fail.Usagef("no token was given")
	}
	if strings.ContainsAny(token, " \t\r\n") {
		return "", fail.Usagef("that is not a token: it has spaces in it")
	}
	return token, nil
}

// deviceLogin signs in without a token to paste: the server gives a code,
// the user approves it in the app, and the CLI is given a token.
func deviceLogin(c *Ctx) (string, error) {
	client, err := c.AnonymousClient()
	if err != nil {
		return "", err
	}
	request := map[string]any{"client_name": c.Inv.String("name")}
	if !c.Inv.Has("name") {
		host, _ := os.Hostname()
		if host == "" {
			host = "this machine"
		}
		request["client_name"] = "Battlemat CLI on " + host
	}
	if c.Inv.Bool("agent") {
		request["kind"] = "agent"
	}
	if c.Inv.Has("scopes") {
		request["scopes"] = c.Inv.List("scopes")
	}
	if c.Inv.Has("expires-days") {
		request["expires_in_days"] = c.Inv.Int("expires-days")
	}
	var started struct {
		DeviceCode              string  `json:"device_code"`
		UserCode                string  `json:"user_code"`
		VerificationURI         string  `json:"verification_uri"`
		VerificationURIComplete string  `json:"verification_uri_complete"`
		ExpiresIn               float64 `json:"expires_in"`
		Interval                float64 `json:"interval"`
	}
	if _, err := doInto(c, client, api.Request{Method: "POST", Path: "/auth/device", Body: request, NoAuth: true}, &started); err != nil {
		return "", err
	}

	// The code goes to stderr for a person, and to stdout as a first line
	// of JSON for a program that has to show it to one.
	if c.JSONMode() {
		if err := c.Print(map[string]any{
			"user_code": started.UserCode, "verification_uri": started.VerificationURI,
			"verification_uri_complete": started.VerificationURIComplete, "expires_in": started.ExpiresIn,
		}); err != nil {
			return "", err
		}
	}
	c.Notef("Open %s and enter the code %s", started.VerificationURI, started.UserCode)
	c.Notef("(or open %s). Waiting for you to approve it...", started.VerificationURIComplete)
	if c.Inv.Bool("open") && c.OpenBrowser != nil {
		if err := c.OpenBrowser(started.VerificationURIComplete); err != nil {
			c.Notef("could not open a browser: %v", err)
		}
	}

	interval := time.Duration(started.Interval * float64(time.Second))
	if interval < time.Second {
		interval = 5 * time.Second
	}
	deadline := c.now().Add(time.Duration(started.ExpiresIn * float64(time.Second)))
	for {
		if err := c.sleep(interval); err != nil {
			return "", fail.New(fail.Other, "interrupted")
		}
		var answer struct {
			Token string `json:"token"`
		}
		_, err := doInto(c, client, api.Request{Method: "POST", Path: "/auth/device/token",
			Body: map[string]any{"device_code": started.DeviceCode}, NoAuth: true}, &answer)
		if err == nil {
			if answer.Token == "" {
				return "", fail.New(fail.Network, "the server approved the login and answered no token")
			}
			return answer.Token, nil
		}
		failure := fail.From(err)
		switch failure.Message {
		case "authorization_pending":
		case "slow_down":
			interval += time.Second
		case "access_denied":
			return "", fail.New(fail.Auth, "the login was refused in the app")
		case "expired_token":
			return "", fail.New(fail.Auth, "the code expired before it was approved").WithHint("start again")
		default:
			return "", err
		}
		if c.now().After(deadline) {
			return "", fail.New(fail.Auth, "the code expired before it was approved").WithHint("start again")
		}
	}
}

func doInto(c *Ctx, client *api.Client, req api.Request, out any) (*api.Response, error) {
	resp, err := client.Do(c, req)
	if err != nil {
		return resp, err
	}
	return resp, resp.JSON(out)
}

func (c *Ctx) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func (c *Ctx) sleep(d time.Duration) error {
	if c.Sleep != nil {
		return c.Sleep(c, d)
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-c.Done():
		return c.Err()
	case <-timer.C:
		return nil
	}
}

// statusOf is what `auth status` and a login print.
func statusOf(me *whoami, base, source string) map[string]any {
	status := map[string]any{
		"user_id": me.UserID, "name": me.Name, "is_admin": me.IsAdmin, "credential": me.Credential,
		"scopes": me.Scopes, "expires_at": me.ExpiresAt, "url": base, "source": source,
	}
	if me.APIToken != nil {
		status["token_name"] = me.APIToken["name"]
		status["token_id"] = me.APIToken["id"]
	}
	return status
}

func authStatus(c *Ctx) error {
	base, err := c.BaseURL()
	if err != nil {
		return err
	}
	_, source, err := c.Token()
	if err != nil {
		return err
	}
	me, err := c.Whoami()
	if err != nil {
		return err
	}
	return c.Print(statusOf(me, base, source))
}

func authLogout(c *Ctx) error {
	profile, name, err := c.storedProfile()
	if err != nil {
		return err
	}
	had := profile.Token != ""
	profile.Token, profile.UserID, profile.UserName = "", "", ""
	if err := c.cfg.Save(); err != nil {
		return fail.New(fail.Other, "%v", err)
	}
	if had {
		c.Notef("The token is forgotten here. It still works until it is revoked in the app: User Settings, API Tokens.")
	}
	if c.Env("BATTLEMAT_TOKEN") != "" {
		c.Notef("note: BATTLEMAT_TOKEN is still set, and commands will use it")
	}
	return c.Print(map[string]any{"profile": name, "signed_out": had})
}

// storedProfile is the profile in use, to change and save.
func (c *Ctx) storedProfile() (*config.Profile, string, error) {
	file, err := c.Config()
	if err != nil {
		return nil, "", err
	}
	name, err := c.ProfileName()
	if err != nil {
		return nil, "", err
	}
	return file.Profile(name), name, nil
}

func authProfiles(c *Ctx) error {
	file, err := c.Config()
	if err != nil {
		return err
	}
	current, err := c.ProfileName()
	if err != nil {
		return err
	}
	rows := []any{}
	for _, name := range file.Names() {
		profile := file.Lookup(name)
		base := profile.URL
		if base == "" {
			base = config.DefaultURL
		}
		rows = append(rows, map[string]any{
			"profile": name, "current": name == current, "url": base, "user": profile.UserName,
			"signed_in": profile.Token != "", "game": profile.Game, "mat": profile.Mat,
		})
	}
	return c.Table(rows, Col{"profile", "profile"}, Col{"current", "current"}, Col{"user", "user"}, Col{"url", "url"}, Col{"signed in", "signed_in"})
}

func authUse(c *Ctx) error {
	file, err := c.Config()
	if err != nil {
		return err
	}
	name := c.Inv.Arg("profile")
	if file.Lookup(name) == nil {
		return fail.NotFoundf("there is no profile %q", name).WithHint("sign one in with `%s auth login --profile %s`", c.Program, name)
	}
	file.Current = name
	if err := file.Save(); err != nil {
		return fail.New(fail.Other, "%v", err)
	}
	return c.Print(map[string]any{"profile": name, "current": true})
}

func contextShow(c *Ctx) error {
	name, err := c.ProfileName()
	if err != nil {
		return err
	}
	base, err := c.BaseURL()
	if err != nil {
		return err
	}
	show := func(value string) any {
		if value == "" {
			return nil
		}
		return value
	}
	return c.Print(map[string]any{"profile": name, "url": base, "game": show(c.gameSelector()), "mat": show(c.matSelector())})
}

func contextSet(c *Ctx) error {
	if !c.Inv.Has("game") && !c.Inv.Has("mat") {
		return fail.Usagef("give --game, --mat or both")
	}
	profile, name, err := c.storedProfile()
	if err != nil {
		return err
	}
	// Names are resolved now, so that the profile holds ids: a default
	// should not start meaning another game when one is renamed.
	if c.Inv.Has("game") {
		id, err := c.resolveGame(c.Inv.String("game"))
		if err != nil {
			return err
		}
		if id != profile.Game {
			profile.Mat = ""
		}
		profile.Game = id
	}
	if c.Inv.Has("mat") {
		selector := c.Inv.String("mat")
		if selector != "active" {
			id, err := c.resolveMat(selector)
			if err != nil {
				return err
			}
			selector = id
		}
		profile.Mat = selector
	}
	if err := c.cfg.Save(); err != nil {
		return fail.New(fail.Other, "%v", err)
	}
	show := func(value string) any {
		if value == "" {
			return nil
		}
		return value
	}
	return c.Print(map[string]any{"profile": name, "game": show(profile.Game), "mat": show(profile.Mat)})
}
