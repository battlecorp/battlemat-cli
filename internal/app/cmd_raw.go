package app

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"

	"github.com/battlecorp/battlemat-cli/internal/api"
	"github.com/battlecorp/battlemat-cli/internal/cli"
	"github.com/battlecorp/battlemat-cli/internal/fail"
)

func rawCommands() []*cli.Command {
	return []*cli.Command{{
		Path: words("api"), Summary: "Call any route of the API, with your token",
		Help: `Every route the server has, and any it gains, can be called this way; the
other commands are this with the conventions built in. The answer's body is
printed. A refusal is an error, with the exit code of its kind.`,
		Args: []cli.Arg{{Name: "method", Usage: "GET, POST, PUT, PATCH or DELETE"}, {Name: "path", Usage: "The route, such as /games/abc/mats"}},
		Flags: []cli.Flag{
			{Name: "data", Short: "d", Value: "<json>", Usage: "The body: the text itself, @file, or - for stdin"},
			{Name: "query", Short: "Q", Kind: cli.List, Value: "<name=value>", Usage: "A query parameter; may be given more than once"},
			{Name: "header", Short: "H", Kind: cli.List, Value: "<name: value>", Usage: "A header; may be given more than once"},
			{Name: "include", Short: "i", Kind: cli.Bool, Usage: "Print the status and headers with the body, as one JSON object"},
			{Name: "no-auth", Kind: cli.Bool, Usage: "Send no token"},
		},
		Examples: []string{"battlemat api GET /auth/whoami", `battlemat api PATCH /mats/abc -d '[{"op":"replace","path":"/tokensById/t1/x","value":3}]' -H 'Prefer: return=minimal'`},
		Handler: handler(func(c *Ctx) error {
			method := strings.ToUpper(c.Inv.Arg("method"))
			switch method {
			case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodHead:
			default:
				return fail.Usagef("%q is not a method: GET, POST, PUT, PATCH, DELETE", c.Inv.Arg("method"))
			}
			path := c.Inv.Arg("path")
			if !strings.HasPrefix(path, "/") {
				return fail.Usagef("the path must start with /")
			}
			req := api.Request{Method: method, Header: http.Header{}, Query: url.Values{}, NoAuth: c.Inv.Bool("no-auth")}
			if route, query, ok := strings.Cut(path, "?"); ok {
				parsed, err := url.ParseQuery(query)
				if err != nil {
					return fail.Usagef("the path's query cannot be read: %v", err)
				}
				path, req.Query = route, parsed
			}
			req.Path = path
			for _, pair := range c.Inv.RawList("query") {
				name, value, ok := strings.Cut(pair, "=")
				if !ok {
					return fail.Usagef("--query %q is not name=value", pair)
				}
				req.Query.Add(name, value)
			}
			for _, line := range c.Inv.RawList("header") {
				name, value, ok := strings.Cut(line, ":")
				if !ok {
					return fail.Usagef("--header %q is not \"name: value\"", line)
				}
				req.Header.Set(strings.TrimSpace(name), strings.TrimSpace(value))
			}
			if c.Inv.Has("data") {
				data, err := c.ReadInput(c.Inv.String("data"))
				if err != nil {
					return err
				}
				req.Raw, req.ContentType = data, "application/json"
				if req.Header.Get("Content-Type") != "" {
					req.ContentType = req.Header.Get("Content-Type")
				}
			}
			var client *api.Client
			var err error
			if req.NoAuth {
				client, err = c.AnonymousClient()
			} else {
				client, err = c.Client()
			}
			if err != nil {
				return err
			}
			resp, err := client.Do(c, req)
			if err != nil && resp == nil {
				return err
			}
			var body any
			isJSON := json.Unmarshal(resp.Body, &body) == nil && len(bytes.TrimSpace(resp.Body)) > 0
			if c.Inv.Bool("include") {
				headers := map[string]any{}
				for name, values := range resp.Header {
					headers[strings.ToLower(name)] = strings.Join(values, ", ")
				}
				if !isJSON {
					body = string(resp.Body)
				}
				if printErr := c.Print(map[string]any{"status": resp.Status, "headers": headers, "body": body}); printErr != nil {
					return printErr
				}
				return err
			}
			if err != nil {
				return err
			}
			if isJSON {
				return c.Print(body)
			}
			_, writeErr := c.Stdout.Write(resp.Body)
			return writeErr
		}),
	}}
}
