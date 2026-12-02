package app

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/battlecorp/battlemat-cli/internal/api"
	"github.com/battlecorp/battlemat-cli/internal/cli"
	"github.com/battlecorp/battlemat-cli/internal/fail"
)

// Paint, fog, undo and redo, handouts, backgrounds and the mat AI: the
// changes to a mat that are routes of their own rather than patches.

// shapeFlags say what a paint or fog change covers.
func shapeFlags() []cli.Flag {
	return []cli.Flag{
		{Name: "rect", Value: "<x,y,w,h>", Usage: "A rectangle: its top-left corner, width and height, in cells"},
		{Name: "cells", Value: "<x,y ...>", Usage: "Cells, each as x,y, in one argument: \"3,4 3,5 4,5\""},
		{Name: "polygon", Value: "<x,y ...>", Usage: "A polygon's corners in one argument, or its rings as JSON"},
		{Name: "stroke", Value: "<x,y ...>", Usage: "A brush stroke along a path of points"},
		{Name: "diameter", Kind: cli.Int, Value: "<cells>", Usage: "The brush's width for --stroke, 1 to 20 (1)"},
		{Name: "if-match", Kind: cli.Int, Value: "<revision>", Usage: "Refuse the change unless the mat is at this revision"},
	}
}

// shapeInto reads the shape flags into an overlay change. It answers
// whether a shape was given.
func shapeInto(c *Ctx, body map[string]any) (bool, error) {
	given := 0
	for _, name := range []string{"rect", "cells", "polygon", "stroke"} {
		if c.Inv.Has(name) {
			given++
		}
	}
	if given > 1 {
		return false, fail.Usagef("give one of --rect, --cells, --polygon and --stroke")
	}
	if c.Inv.Has("diameter") && !c.Inv.Has("stroke") {
		return false, fail.Usagef("--diameter goes with --stroke")
	}
	switch {
	case c.Inv.Has("rect"):
		parts := strings.Split(c.Inv.String("rect"), ",")
		if len(parts) != 4 {
			return false, fail.Usagef("--rect is x,y,width,height")
		}
		numbers := make([]float64, 4)
		for i, part := range parts {
			n, err := strconv.ParseFloat(strings.TrimSpace(part), 64)
			if err != nil {
				return false, fail.Usagef("--rect is x,y,width,height: %q is not a number", part)
			}
			numbers[i] = n
		}
		body["rect"] = map[string]any{"x": numbers[0], "y": numbers[1], "width": numbers[2], "height": numbers[3]}
	case c.Inv.Has("cells"):
		points, err := opArgs{"cells": c.Inv.String("cells")}.points("cells")
		if err != nil {
			return false, err
		}
		body["cells"] = pointList(points)
	case c.Inv.Has("polygon"):
		raw := strings.TrimSpace(c.Inv.String("polygon"))
		if strings.HasPrefix(raw, "[") {
			var rings any
			if err := json.Unmarshal([]byte(raw), &rings); err != nil {
				return false, fail.Usagef("--polygon is not valid JSON: %v", err)
			}
			body["polygon"] = rings
			break
		}
		points, err := opArgs{"polygon": raw}.points("polygon")
		if err != nil {
			return false, err
		}
		if len(points) < 3 {
			return false, fail.Usagef("a polygon has three corners at least")
		}
		if points[0] != points[len(points)-1] {
			points = append(points, points[0])
		}
		body["polygon"] = []any{pointList(points)}
	case c.Inv.Has("stroke"):
		points, err := opArgs{"stroke": c.Inv.String("stroke")}.points("stroke")
		if err != nil {
			return false, err
		}
		body["points"] = pointList(points)
		body["diameter"] = 1
		if c.Inv.Has("diameter") {
			body["diameter"] = c.Inv.Int("diameter")
		}
	default:
		return false, nil
	}
	return true, nil
}

func pointList(points [][2]float64) []any {
	out := make([]any, len(points))
	for i, point := range points {
		out[i] = []any{point[0], point[1]}
	}
	return out
}

// sendOverlay sends a paint or fog change and prints its receipt.
func sendOverlay(c *Ctx, body map[string]any) error {
	client, err := c.Client()
	if err != nil {
		return err
	}
	matID, err := c.Mat()
	if err != nil {
		return err
	}
	header := http.Header{}
	if c.Inv.Has("if-match") {
		header.Set("If-Match", c.Inv.String("if-match"))
	}
	var answer any
	if _, err := doInto(c, client, api.Request{Method: http.MethodPost, Path: api.Path("/mats/{mat_id}/overlay", "mat_id", matID),
		Header: header, Body: body}, &answer); err != nil {
		return err
	}
	return c.Print(answer)
}

func overlayCommands() []*cli.Command {
	historyFlags := []cli.Flag{gameFlag(), matFlag(),
		{Name: "if-match", Kind: cli.Int, Value: "<revision>", Usage: "Refuse it unless the mat is at this revision"}}
	navigate := func(direction string) any {
		return handler(func(c *Ctx) error {
			client, err := c.Client()
			if err != nil {
				return err
			}
			matID, err := c.Mat()
			if err != nil {
				return err
			}
			body := map[string]any{"direction": direction}
			if c.Inv.Has("if-match") {
				body["baseRevision"] = c.Inv.Int("if-match")
			}
			var answer any
			if err := client.Post(c, api.Path("/mats/{mat_id}/history", "mat_id", matID), nil, body, &answer); err != nil {
				return err
			}
			return c.Print(answer)
		})
	}

	return append([]*cli.Command{
		{
			Path: words("mat paint"), Summary: "Paint cells of a mat a color, or erase paint",
			Help: `The server merges what you paint into what is there: painting over another
color takes those cells from it, and nothing anyone else drew is lost. Give
what to cover as one of --rect, --cells, --polygon and --stroke.`,
			Flags: append([]cli.Flag{gameFlag(), matFlag(),
				{Name: "color", Value: "<color>", Usage: "The color to paint, such as #33aaff"},
				{Name: "erase", Kind: cli.Bool, Usage: "Erase the paint the shape covers, of every color"},
				{Name: "clear", Kind: cli.Bool, Usage: "Remove all paint from the mat"},
			}, shapeFlags()...),
			Examples: []string{"battlemat mat paint --color '#33aaff' --rect 2,3,4,2", `battlemat mat paint --erase --cells "5,5 5,6"`},
			Routes:   []string{"POST /mats/{mat_id}/overlay"}, Scope: "write",
			Handler: handler(func(c *Ctx) error {
				body := map[string]any{"overlay": "color", "operation": "paint"}
				shaped, err := shapeInto(c, body)
				if err != nil {
					return err
				}
				switch {
				case c.Inv.Bool("clear"):
					if shaped || c.Inv.Bool("erase") || c.Inv.Has("color") {
						return fail.Usagef("--clear removes all paint: it goes alone")
					}
					body["operation"] = "clear"
				case c.Inv.Bool("erase"):
					if c.Inv.Has("color") {
						return fail.Usagef("--erase takes paint of every color: give no --color")
					}
					body["operation"] = "erase"
				default:
					if !c.Inv.Has("color") {
						return fail.Usagef("which color? Give --color, or --erase to remove paint")
					}
					body["color"] = c.Inv.String("color")
				}
				if !shaped && body["operation"] != "clear" {
					return fail.Usagef("what to cover? Give --rect, --cells, --polygon or --stroke")
				}
				return sendOverlay(c, body)
			}),
		},
		{
			Path: words("mat fog"), Summary: "Cover a mat in fog of war, or reveal what is under it",
			Help: `--cover and --reveal take a shape: one of --rect, --cells, --polygon and
--stroke. --fill covers the whole board and --clear removes all fog. Fog is
the DM's alone.`,
			Flags: append([]cli.Flag{gameFlag(), matFlag(),
				{Name: "cover", Kind: cli.Bool, Usage: "Put fog on what the shape covers"},
				{Name: "reveal", Kind: cli.Bool, Usage: "Take the fog off what the shape covers"},
				{Name: "fill", Kind: cli.Bool, Usage: "Cover the whole board"},
				{Name: "clear", Kind: cli.Bool, Usage: "Remove all fog"},
			}, shapeFlags()...),
			Examples: []string{"battlemat mat fog --fill", `battlemat mat fog --reveal --cells "10,12 11,12 10,13"`},
			Routes:   []string{"POST /mats/{mat_id}/overlay"}, Scope: "write",
			Handler: handler(func(c *Ctx) error {
				body := map[string]any{"overlay": "fog"}
				shaped, err := shapeInto(c, body)
				if err != nil {
					return err
				}
				chosen := ""
				for flag, operation := range map[string]string{"cover": "paint", "reveal": "erase", "fill": "fill", "clear": "clear"} {
					if c.Inv.Bool(flag) {
						if chosen != "" {
							return fail.Usagef("give one of --cover, --reveal, --fill and --clear")
						}
						chosen = operation
					}
				}
				switch {
				case chosen == "":
					return fail.Usagef("give one of --cover, --reveal, --fill and --clear")
				case (chosen == "fill" || chosen == "clear") && shaped:
					return fail.Usagef("--fill and --clear are the whole board: give no shape")
				case (chosen == "paint" || chosen == "erase") && !shaped:
					return fail.Usagef("what to cover? Give --rect, --cells, --polygon or --stroke")
				}
				body["operation"] = chosen
				return sendOverlay(c, body)
			}),
		},
		{
			Path: words("mat undo"), Summary: "Undo a mat's last change, whoever made it",
			Help:  "Undo covers everything in the mat's state: patches, paint and fog. It is a change itself, with a revision of its own.",
			Flags: historyFlags, Routes: []string{"POST /mats/{mat_id}/history"}, Scope: "write", Handler: navigate("undo"),
		},
		{
			Path: words("mat redo"), Summary: "Make the last undone change again",
			Flags: historyFlags, Routes: []string{"POST /mats/{mat_id}/history"}, Scope: "write", Handler: navigate("redo"),
		},
		{
			Path: words("mat handout"), Summary: "Show a pin or a token to everyone at the mat: its image and description",
			Help:   "The piece must be on the mat and not hidden. The answer says how many connections it reached; 0 means nobody is at the table.",
			Args:   []cli.Arg{{Name: "piece", Usage: "The pin or the token: its id, or name:<its name>"}},
			Flags:  []cli.Flag{gameFlag(), matFlag(), {Name: "token", Kind: cli.Bool, Usage: "The piece is a token, not a pin"}},
			Routes: []string{"POST /mats/{mat_id}/handout", "GET /mats/{mat_id}"}, Scope: "write",
			Handler: handler(func(c *Ctx) error {
				client, err := c.Client()
				if err != nil {
					return err
				}
				matID, err := c.Mat()
				if err != nil {
					return err
				}
				kind := objectPieces
				if c.Inv.Bool("token") {
					kind = tokenPieces
				}
				id := c.Inv.Arg("piece")
				if strings.HasPrefix(id, namePrefix) {
					_, state, err := fetchMat(c, client, matID, []string{kind.byID})
					if err != nil {
						return err
					}
					ids, err := kind.find(state, id, false)
					if err != nil {
						return err
					}
					id = ids[0]
				}
				var answer any
				body := map[string]any{"entityId": id, "entityType": kind.noun}
				if err := client.Post(c, api.Path("/mats/{mat_id}/handout", "mat_id", matID), nil, body, &answer); err != nil {
					return err
				}
				return c.Print(answer)
			}),
		},
		{
			Path: words("mat background set"), Summary: "Give a mat a background image: an asset, or an image file to upload",
			Args:   []cli.Arg{{Name: "image", Usage: "An asset's id, or the path of a PNG, JPEG or WebP file"}},
			Flags:  []cli.Flag{gameFlag(), matFlag()},
			Routes: []string{"PUT /mats/{mat_id}/background/{asset_id}", "POST /assets", "GET /assets/by-content"}, Scope: "write",
			Handler: handler(func(c *Ctx) error {
				client, err := c.Client()
				if err != nil {
					return err
				}
				matID, err := c.Mat()
				if err != nil {
					return err
				}
				assetID := c.Inv.Arg("image")
				if _, isImage := imageTypes[strings.ToLower(filepath.Ext(assetID))]; isImage {
					if _, err := os.Stat(assetID); err == nil {
						asset, err := uploadImage(c, client, assetID, "", "")
						if err != nil {
							return err
						}
						assetID = text(asset["id"])
					}
				}
				var answer map[string]any
				path := api.Path("/mats/{mat_id}/background/{asset_id}", "mat_id", matID, "asset_id", assetID)
				if err := client.Put(c, path, nil, nil, &answer); err != nil {
					return err
				}
				return c.Print(map[string]any{"id": matID, "background_asset_id": assetID})
			}),
		},
		{
			Path: words("mat ai"), Summary: "Tell the mat's AI what to do, in words",
			Help: `The mat AI changes the mat as the DM asks: "add four goblins by the bridge",
"fog everything north of the river". The command waits for it and prints what
it did. With --async it is queued instead: "mat ai-jobs" lists what became of it.
Each command counts against your monthly AI use. DM only.`,
			Args: []cli.Arg{{Name: "prompt", Usage: "What to do"}},
			Flags: []cli.Flag{gameFlag(), matFlag(),
				{Name: "token", Kind: cli.List, Value: "<id>", Usage: "A token the words \"this\" or \"these\" mean; may be given more than once"},
				{Name: "object", Kind: cli.List, Value: "<id>", Usage: "An object they mean; may be given more than once"},
				{Name: "focus", Value: "<x,y>", Usage: "The cell \"here\" means"},
				{Name: "async", Kind: cli.Bool, Usage: "Queue the command and answer at once"}},
			Examples: []string{`battlemat mat ai "add three wolves at the forest edge, hidden"`},
			Routes:   []string{"POST /mats/{mat_id}/ai-command", "POST /mats/{mat_id}/ai-command-jobs"}, Scope: "write",
			Handler: handler(func(c *Ctx) error {
				// The AI thinks for longer than other routes take.
				c.patience = 5 * time.Minute
				client, err := c.Client()
				if err != nil {
					return err
				}
				matID, err := c.Mat()
				if err != nil {
					return err
				}
				body := map[string]any{"prompt": c.Inv.Arg("prompt")}
				if c.Inv.Has("token") {
					body["selectedTokenIds"] = c.Inv.List("token")
				}
				if c.Inv.Has("object") {
					body["selectedObjectIds"] = c.Inv.List("object")
				}
				if c.Inv.Has("focus") {
					x, y, err := parsePoint(c.Inv.String("focus"))
					if err != nil {
						return err
					}
					body["focusCell"] = map[string]any{"x": x, "y": y}
				}
				route := "/mats/{mat_id}/ai-command"
				if c.Inv.Bool("async") {
					route = "/mats/{mat_id}/ai-command-jobs"
				}
				var answer any
				if err := client.Post(c, api.Path(route, "mat_id", matID), nil, body, &answer); err != nil {
					return err
				}
				return c.Print(answer)
			}),
		},
	}, commandsOf(
		rest{name: "mat history", summary: "Say whether a mat has changes to undo or redo", method: "GET", route: "/mats/{mat_id}/history"},
		rest{name: "mat background clear", summary: "Take a mat's background image off", method: "DELETE", route: "/mats/{mat_id}/background"},
		rest{name: "mat ai-jobs", summary: "List your recent queued mat AI commands and what became of them", method: "GET",
			route: "/mats/{mat_id}/ai-command-jobs", listKey: "jobs",
			cols: []Col{{"id", "id"}, {"status", "status"}, {"prompt", "prompt"}, {"message", "message"}}},
	)...)
}
