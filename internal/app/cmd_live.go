package app

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/coder/websocket"

	"github.com/battlecorp/battlemat-cli/internal/api"
	"github.com/battlecorp/battlemat-cli/internal/cli"
	"github.com/battlecorp/battlemat-cli/internal/fail"
)

// The live commands hold a websocket open and print what happens at a mat,
// or to the list of games, as it happens: one JSON object to a line.

func liveCommands() []*cli.Command {
	watchFlags := []cli.Flag{
		{Name: "until", Kind: cli.List, Value: "<type>", Usage: "Stop, successfully, when a message of this type arrives; may be given more than once"},
		{Name: "types", Kind: cli.List, Value: "<types>", Usage: "Print only messages of these types"},
		{Name: "for", Kind: cli.Float, Value: "<seconds>", Usage: "Stop after this long"},
		{Name: "reconnect", Kind: cli.Bool, Usage: "Connect again when the connection drops"},
	}
	return []*cli.Command{
		{
			Path: words("mat watch"), Summary: "Print what happens at a mat as it happens, one JSON object to a line",
			Help: `Changes other people make (matPatch), who comes and goes (userConnected,
userDisconnected), rolls, handouts, pin triggers (pinTriggered, the DM only),
the active mat changing (activeMatChanged) and more. A token that may only
read is enough.

The mat's whole state arrives first; it is printed as its revision alone
unless --state is given. With --until the command waits for something and
then stops: "mat watch --until pinTriggered --for 600" answers when a player
springs a trap, or fails with exit code 1 after ten minutes.`,
			Flags: append([]cli.Flag{gameFlag(), matFlag(),
				{Name: "state", Kind: cli.Bool, Usage: "Print the mat's whole state when it arrives, not only its revision"}}, watchFlags...),
			Examples: []string{"battlemat mat watch", "battlemat mat watch --until pinTriggered --for 600"},
			Routes:   []string{"WEBSOCKET /ws"}, Scope: "read", Interactive: true,
			Handler: handler(func(c *Ctx) error {
				matID, err := c.Mat()
				if err != nil {
					return err
				}
				return watch(c, map[string]any{"type": "subscribe", "mat_id": matID})
			}),
		},
		{
			Path: words("game watch"), Summary: "Print changes to the games you are in as they happen, one JSON object to a line",
			Flags:  watchFlags,
			Routes: []string{"WEBSOCKET /ws"}, Scope: "read", Interactive: true,
			Handler: handler(func(c *Ctx) error { return watch(c, map[string]any{"type": "subscribeGames"}) }),
		},
		{
			Path: words("ws"), Summary: "Talk to the websocket directly: JSON lines in, JSON lines out",
			Help: `Each line of stdin is sent as a message, and each message received is
printed as a line. With --mat the mat is subscribed to first, with your
token, and a message without "mat_id" is given the mat's. When stdin ends
the command waits --linger seconds for answers and stops.`,
			Flags: []cli.Flag{gameFlag(), {Name: "mat", Short: "m", Value: "<mat>", Usage: "Subscribe to this mat first"},
				{Name: "linger", Kind: cli.Float, Value: "<seconds>", Usage: "How long to wait for answers after stdin ends (2)"}},
			Routes: []string{"WEBSOCKET /ws"}, Scope: "write", Interactive: true,
			Handler: handler(rawSocket),
		},
	}
}

// socketURL is the websocket's address for a server's.
func socketURL(base string) string {
	if rest, ok := strings.CutPrefix(base, "https://"); ok {
		return "wss://" + rest + "/ws"
	}
	return "ws://" + strings.TrimPrefix(base, "http://") + "/ws"
}

// dial opens the websocket.
func dial(c *Ctx) (*websocket.Conn, string, error) {
	base, err := c.BaseURL()
	if err != nil {
		return nil, "", err
	}
	token, _, err := c.Token()
	if err != nil {
		return nil, "", err
	}
	if token == "" {
		return nil, "", fail.New(fail.Auth, "not signed in").WithHint("run `%s auth login`, or set BATTLEMAT_TOKEN", c.Program)
	}
	dialCtx, cancel := context.WithTimeout(c, 30*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(dialCtx, socketURL(base), &websocket.DialOptions{
		HTTPHeader: http.Header{"User-Agent": {"battlemat-cli/" + c.Version}},
	})
	if err != nil {
		return nil, "", &fail.Error{Kind: fail.Network, Message: "cannot open the websocket at " + socketURL(base) + ": " + err.Error(), Retryable: true}
	}
	// A mat's state is one message, and can be large.
	conn.SetReadLimit(64 << 20)
	return conn, token, nil
}

func sendJSON(ctx context.Context, conn *websocket.Conn, message any) error {
	data, err := api.Marshal(message)
	if err != nil {
		return err
	}
	return conn.Write(ctx, websocket.MessageText, data)
}

// refusal is the error a websocket "error" message is.
func refusal(message string) *fail.Error {
	lower := strings.ToLower(message)
	kind := fail.Other
	switch {
	case strings.Contains(lower, "not found"):
		kind = fail.NotFound
	case strings.Contains(lower, "scope") || strings.Contains(lower, "denied") || strings.Contains(lower, "only the"):
		kind = fail.Forbidden
	case strings.Contains(lower, "token") || strings.Contains(lower, "auth") || strings.Contains(lower, "credential"):
		kind = fail.Auth
	}
	return fail.New(kind, "%s", message)
}

// watch subscribes and prints what arrives until it is told to stop.
func watch(c *Ctx, subscribe map[string]any) error {
	until := map[string]bool{}
	for _, name := range c.Inv.List("until") {
		until[name] = true
	}
	only := map[string]bool{}
	for _, name := range c.Inv.List("types") {
		only[name] = true
	}
	ctx := context.Context(c)
	if c.Inv.Has("for") {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(c, time.Duration(c.Inv.Float("for")*float64(time.Second)))
		defer cancel()
	}

	// down is the failure of the connection, while there is none.
	var down error
	for attempt := 0; ; attempt++ {
		stopped, err := watchOnce(c, ctx, subscribe, until, only, func() { down, attempt = nil, 0 })
		if stopped {
			return nil
		}
		switch {
		case c.Err() != nil:
			// Stopped by its user. That is how a watch ends, unless it was
			// waiting for something, which has then not arrived.
			if len(until) > 0 {
				return fail.New(fail.Other, "stopped before what it was waiting for arrived")
			}
			return nil
		case errors.Is(ctx.Err(), context.DeadlineExceeded):
			if down != nil {
				return down // the time ran out with the connection down
			}
			if len(until) > 0 {
				return fail.New(fail.Other, "nothing it was waiting for arrived in time")
			}
			return nil
		}
		if failure := fail.From(err); !c.Inv.Bool("reconnect") || failure.Kind != fail.Network {
			return err
		}
		down = err
		wait := time.Duration(min(attempt+1, 15)) * time.Second
		c.Notef("the connection dropped (%s): connecting again in %s", fail.From(err).Message, wait)
		select {
		case <-ctx.Done():
		case <-time.After(wait):
		}
	}
}

// watchOnce is one connection's worth of watching. It answers true when
// the message it was waiting for arrived, and calls connected once the
// subscription is answered.
func watchOnce(c *Ctx, ctx context.Context, subscribe map[string]any, until, only map[string]bool, connected func()) (bool, error) {
	conn, token, err := dial(c)
	if err != nil {
		return false, err
	}
	defer conn.CloseNow()
	message := map[string]any{"auth_token": token}
	for key, value := range subscribe {
		message[key] = value
	}
	if err := sendJSON(ctx, conn, message); err != nil {
		return false, &fail.Error{Kind: fail.Network, Message: "cannot subscribe: " + err.Error(), Retryable: true}
	}
	subscribed := false
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return false, ctx.Err()
			}
			return false, &fail.Error{Kind: fail.Network, Message: "the connection closed: " + closeReason(err), Retryable: true}
		}
		var received map[string]any
		if err := json.Unmarshal(data, &received); err != nil {
			continue
		}
		kind := text(received["type"])
		if kind == "error" && !subscribed {
			return false, refusal(text(received["message"]))
		}
		if (kind == "matState" || kind == "gamesSubscribed") && !subscribed {
			subscribed = true
			connected()
		}
		if kind == "matState" && !c.Inv.Bool("state") {
			state, _ := received["data"].(map[string]any)
			received = map[string]any{"type": "matState", "mat_id": received["mat_id"], "revision": state["revision"]}
		}
		if len(only) == 0 || only[kind] || until[kind] {
			line, err := api.Marshal(received)
			if err != nil {
				return false, err
			}
			if _, err := c.Stdout.Write(append(line, '\n')); err != nil {
				return true, nil // nobody is reading any more
			}
		}
		if until[kind] {
			conn.Close(websocket.StatusNormalClosure, "")
			return true, nil
		}
	}
}

func closeReason(err error) string {
	var closed websocket.CloseError
	if errors.As(err, &closed) {
		if closed.Reason != "" {
			return closed.Reason
		}
		return closed.Code.String()
	}
	return err.Error()
}

func rawSocket(c *Ctx) error {
	conn, token, err := dial(c)
	if err != nil {
		return err
	}
	defer conn.CloseNow()
	matID := ""
	if c.Inv.Has("mat") {
		if matID, err = c.Mat(); err != nil {
			return err
		}
		if err := sendJSON(c, conn, map[string]any{"type": "subscribe", "mat_id": matID, "auth_token": token}); err != nil {
			return &fail.Error{Kind: fail.Network, Message: "cannot subscribe: " + err.Error(), Retryable: true}
		}
	}

	ctx, cancel := context.WithCancel(c)
	defer cancel()
	received := make(chan error, 1)
	go func() {
		for {
			_, data, err := conn.Read(ctx)
			if err != nil {
				received <- err
				return
			}
			c.Stdout.Write(append(data, '\n'))
		}
	}()

	sent := make(chan error, 1)
	go func() {
		scanner := bufio.NewScanner(c.Stdin)
		scanner.Buffer(make([]byte, 0, 1<<20), 32<<20)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" {
				continue
			}
			var message map[string]any
			if err := json.Unmarshal([]byte(line), &message); err != nil {
				sent <- fail.Invalidf("a line of stdin is not a JSON object: %v", err)
				return
			}
			if _, ok := message["mat_id"]; !ok && matID != "" {
				message["mat_id"] = matID
			}
			if err := sendJSON(ctx, conn, message); err != nil {
				sent <- &fail.Error{Kind: fail.Network, Message: "cannot send: " + err.Error(), Retryable: true}
				return
			}
		}
		sent <- scanner.Err()
	}()

	linger := 2 * time.Second
	if c.Inv.Has("linger") {
		linger = time.Duration(c.Inv.Float("linger") * float64(time.Second))
	}
	select {
	case err := <-received:
		if c.Err() != nil {
			return nil
		}
		return &fail.Error{Kind: fail.Network, Message: "the connection closed: " + closeReason(err), Retryable: true}
	case err := <-sent:
		if err != nil {
			return err
		}
		select {
		case <-time.After(linger):
		case <-received:
		case <-c.Done():
		}
		conn.Close(websocket.StatusNormalClosure, "")
		return nil
	case <-c.Done():
		return nil
	}
}
