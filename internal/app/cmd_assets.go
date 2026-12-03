package app

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/battlecorp/battlemat-cli/internal/api"
	"github.com/battlecorp/battlemat-cli/internal/cli"
	"github.com/battlecorp/battlemat-cli/internal/fail"
)

var assetCols = []Col{{"id", "id"}, {"filename", "filename"}, {"type", "file_type"}, {"bytes", "size_bytes"}, {"game", "game_id"}}

// imageTypes are the images the server stores, by extension.
var imageTypes = map[string]string{".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".webp": "image/webp"}

// maxImageBytes is the server's limit on an upload.
const maxImageBytes = 10 << 20

func assetCommands() []*cli.Command {
	generation := []field{
		enum("size", "The image's size", "1024x1024", "1024x1536", "1536x1024"),
		enum("quality", "How much is spent on it", "low", "medium", "high"),
	}
	waitFlags := []cli.Flag{
		{Name: "wait", Kind: cli.Bool, Usage: "Wait until the image is made, or has failed"},
		{Name: "wait-seconds", Kind: cli.Int, Value: "<seconds>", Usage: "How long --wait waits (300)"},
	}
	// awaitImage waits for a generated image when --wait is given.
	awaitImage := func(c *Ctx, answer any) (any, error) {
		asset, _ := answer.(map[string]any)
		if !c.Inv.Bool("wait") || asset == nil {
			return answer, nil
		}
		return waitForAsset(c, text(asset["id"]))
	}
	promptArg := func(c *Ctx, req *api.Request) error {
		body, _ := req.Body.(map[string]any)
		body["prompt"] = c.Inv.Arg("prompt")
		return nil
	}

	commands := []*cli.Command{
		{
			Path: words("asset list"), Summary: "List your images, or with --game a game's",
			Flags:  []cli.Flag{{Name: "game", Short: "g", Value: "<game>", Usage: "List this game's images instead of yours"}},
			Routes: []string{"GET /users/{user_id}/assets", "GET /games/{game_id}/assets"}, Scope: "read",
			Handler: handler(func(c *Ctx) error {
				client, err := c.Client()
				if err != nil {
					return err
				}
				var path string
				if c.Inv.Has("game") {
					gameID, err := c.resolveGame(c.Inv.String("game"))
					if err != nil {
						return err
					}
					path = api.Path("/games/{game_id}/assets", "game_id", gameID)
				} else {
					userID, err := c.UserID()
					if err != nil {
						return err
					}
					path = api.Path("/users/{user_id}/assets", "user_id", userID)
				}
				var answer any
				if err := client.Get(c, path, nil, &answer); err != nil {
					return err
				}
				return c.printAnswer(answer, "assets", assetCols)
			}),
		},
		{
			Path: words("asset upload"), Summary: "Upload images: PNG, JPEG or WebP, up to 10 MB each",
			Help: `An image you have already uploaded is not sent again: the answer is the
asset you have, with "duplicate": true. With --game the image belongs to
that game rather than to your library.`,
			Args: []cli.Arg{{Name: "file", Variadic: true, Usage: "The image files"}},
			Flags: []cli.Flag{
				{Name: "game", Short: "g", Value: "<game>", Usage: "Upload into this game"},
				{Name: "mat", Short: "m", Value: "<mat>", Usage: "With --game: note the mat it is for"},
			},
			Routes: []string{"POST /assets", "POST /games/{game_id}/assets", "GET /assets/by-content"}, Scope: "write",
			Handler: handler(func(c *Ctx) error {
				client, err := c.Client()
				if err != nil {
					return err
				}
				var gameID, matID string
				if c.Inv.Has("game") {
					if gameID, err = c.resolveGame(c.Inv.String("game")); err != nil {
						return err
					}
				}
				if c.Inv.Has("mat") {
					if gameID == "" {
						return fail.Usagef("--mat goes with --game")
					}
					if matID, err = c.resolveMat(c.Inv.String("mat")); err != nil {
						return err
					}
				}
				assets := []any{}
				for _, path := range c.Inv.ArgList("file") {
					asset, err := uploadImage(c, client, path, gameID, matID)
					if err != nil {
						return err
					}
					assets = append(assets, asset)
				}
				if len(assets) == 1 {
					return c.Print(assets[0])
				}
				return c.Table(assets, assetCols...)
			}),
		},
		{
			Path: words("asset find"), Summary: "Find the asset you already have for an image file, if any",
			Help:   "Prints the asset, or null when the image has not been uploaded.",
			Args:   []cli.Arg{{Name: "file", Usage: "The image file"}},
			Routes: []string{"GET /assets/by-content"}, Scope: "read",
			Handler: handler(func(c *Ctx) error {
				client, err := c.Client()
				if err != nil {
					return err
				}
				data, err := c.ReadFile(c.Inv.Arg("file"))
				if err != nil {
					return err
				}
				asset, err := findImage(c, client, data)
				if err != nil {
					return err
				}
				if asset == nil {
					return c.Print(nil)
				}
				return c.Print(asset)
			}),
		},
		{
			Path: words("asset download"), Summary: "Download an image's bytes",
			Args:   []cli.Arg{{Name: "asset", Usage: "The asset's id"}},
			Flags:  []cli.Flag{{Name: "output", Short: "o", Value: "<file>", Usage: "Where to write it: a file, or - for stdout (its own filename)"}},
			Routes: []string{"GET /assets/{asset_id}", "GET /assets/{asset_id}/content"}, Scope: "read",
			Handler: handler(func(c *Ctx) error {
				client, err := c.Client()
				if err != nil {
					return err
				}
				id := c.Inv.Arg("asset")
				output := c.Inv.String("output")
				if output == "" {
					var asset map[string]any
					if err := client.Get(c, api.Path("/assets/{asset_id}", "asset_id", id), nil, &asset); err != nil {
						return err
					}
					output = filepath.Base(text(asset["filename"]))
					if output == "" || output == "." || output == string(filepath.Separator) {
						output = id
					}
				}
				data, err := downloadImage(c, client, id)
				if err != nil {
					return err
				}
				if output == "-" {
					_, err := c.Stdout.Write(data)
					return err
				}
				if err := os.WriteFile(output, data, 0o644); err != nil {
					return fail.New(fail.Other, "cannot write %s: %v", output, unwrapPathError(err))
				}
				return c.Print(map[string]any{"id": id, "path": output, "bytes": len(data)})
			}),
		},
	}
	return append(commands, commandsOf(
		rest{name: "asset show", summary: "Show an asset", method: "GET", route: "/assets/{asset_id}"},
		rest{name: "asset rename", summary: "Rename an asset", method: "PATCH", route: "/assets/{asset_id}",
			args: []cli.Arg{{Name: "filename", Usage: "Its new filename"}},
			before: func(c *Ctx, req *api.Request) error {
				req.Body = map[string]any{"filename": c.Inv.Arg("filename")}
				return nil
			}},
		rest{name: "asset delete", summary: "Delete an asset", method: "DELETE", route: "/assets/{asset_id}",
			help:        "An asset in use as a background or an image cannot be deleted until it is taken off.",
			destructive: true, confirm: "Delete the asset?"},
		rest{name: "asset generate", summary: "Have an image made from a description", method: "POST", route: "/assets/generate",
			help: "The answer is the asset at once, still pending; --wait waits for the image. It counts against your monthly image generations (\"user usage\").",
			args: []cli.Arg{{Name: "prompt", Usage: "What the image shows"}},
			body: generation, rawBody: true, extraFlags: waitFlags, before: promptArg, after: awaitImage,
			covers:   []string{"POST /assets/generate", "GET /assets/{asset_id}"},
			examples: []string{`battlemat asset generate "top-down ruined stone altar in a swamp" --wait`}},
		rest{name: "asset edit", summary: "Have a new image made from one of yours and a description of the change",
			method: "POST", route: "/assets/{asset_id}/edit",
			args: []cli.Arg{{Name: "prompt", Usage: "What to change"}},
			body: generation, rawBody: true, extraFlags: waitFlags, before: promptArg, after: awaitImage,
			covers: []string{"POST /assets/{asset_id}/edit", "GET /assets/{asset_id}"}},
	)...)
}

// waitForAsset asks about a generated image until it is made or has failed.
func waitForAsset(c *Ctx, id string) (map[string]any, error) {
	limit := 300 * time.Second
	if c.Inv.Has("wait-seconds") {
		limit = time.Duration(c.Inv.Int("wait-seconds")) * time.Second
	}
	deadline := c.now().Add(limit)
	for {
		var asset map[string]any
		if err := c.client.Get(c, api.Path("/assets/{asset_id}", "asset_id", id), nil, &asset); err != nil {
			return nil, err
		}
		switch text(asset["generation_status"]) {
		case "failed":
			e := fail.New(fail.Other, "the image could not be made: %s", text(asset["generation_error"]))
			e.Detail = asset
			return nil, e
		case "pending", "generating":
		default:
			return asset, nil
		}
		if c.now().After(deadline) {
			e := fail.New(fail.Other, "the image was not made within %s", limit)
			e.Retryable, e.Hint = true, fmt.Sprintf("it may still be: `%s asset show %s`", c.Program, id)
			return nil, e
		}
		if err := c.sleep(2 * time.Second); err != nil {
			return nil, fail.New(fail.Other, "interrupted")
		}
	}
}

// findImage is the asset the user already has for these bytes, or nil.
func findImage(c *Ctx, client *api.Client, data []byte) (map[string]any, error) {
	sum := sha256.Sum256(data)
	query := url.Values{"sha256": {hex.EncodeToString(sum[:])}, "size_bytes": {strconv.Itoa(len(data))}}
	var asset map[string]any
	if err := client.Get(c, "/assets/by-content", query, &asset); err != nil {
		return nil, err
	}
	return asset, nil
}

// uploadImage uploads an image file, unless the user has it already, and
// answers its asset.
func uploadImage(c *Ctx, client *api.Client, path, gameID, matID string) (map[string]any, error) {
	contentType, ok := imageTypes[strings.ToLower(filepath.Ext(path))]
	if !ok {
		return nil, fail.Invalidf("%s is not an image the server stores: PNG, JPEG and WebP are", path)
	}
	data, err := c.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(data) > maxImageBytes {
		return nil, fail.Invalidf("%s is %d MB: an image may be 10 MB at most", path, len(data)>>20)
	}
	if gameID == "" {
		// A personal upload of bytes the user has anywhere answers that
		// asset; asking first saves sending them.
		if asset, err := findImage(c, client, data); err != nil {
			return nil, err
		} else if asset != nil {
			return asset, nil
		}
	}

	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	header := textproto.MIMEHeader{}
	header.Set("Content-Disposition", fmt.Sprintf(`form-data; name="file"; filename=%q`, filepath.Base(path)))
	header.Set("Content-Type", contentType)
	part, err := form.CreatePart(header)
	if err != nil {
		return nil, fail.New(fail.Other, "%v", err)
	}
	part.Write(data)
	form.Close()

	req := api.Request{Method: http.MethodPost, Path: "/assets", Raw: body.Bytes(), ContentType: form.FormDataContentType(), Query: url.Values{}}
	if gameID != "" {
		req.Path = api.Path("/games/{game_id}/assets", "game_id", gameID)
		if matID != "" {
			req.Query.Set("mat_id", matID)
		}
	}
	var asset map[string]any
	if _, err := doInto(c, client, req, &asset); err != nil {
		return nil, err
	}
	return asset, nil
}

// downloadImage reads an asset's bytes from the API itself.
func downloadImage(c *Ctx, client *api.Client, id string) ([]byte, error) {
	resp, err := client.Do(c, api.Request{Method: http.MethodGet, Path: api.Path("/assets/{asset_id}/content", "asset_id", id),
		Header: http.Header{"Accept": {"*/*"}}})
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}
