package app

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/battlecorp/battlemat-cli/internal/api"
	"github.com/battlecorp/battlemat-cli/internal/cli"
	"github.com/battlecorp/battlemat-cli/internal/fail"
)

// Authoring: a whole game written as a file and made with one request, and
// a game written out as such a file.
//
// The file is the server's game document, in JSON or YAML, with two things
// the CLI adds. An asset may name an image file beside the document
// ("file": "assets/map.png"), which the CLI uploads. And a mat may list
// paint and fog as shapes ("paint", "fog"), which the CLI applies through
// the overlay route once the game is made, since a document's own paint and
// fog must be finished polygons.

const importHelp = `The file is a game document, in JSON or YAML:

  game:
    name: The Mill
    description: A mill by a stream.
    active_mat: yard
  assets:
    - id: map
      file: assets/yard.png        # an image beside this file, uploaded for you
  mats:
    - id: yard
      name: Yard
      background: map
      state:
        gridSize: {rows: 12, columns: 16}
      paint:                       # shapes, applied once the game is made
        - {color: "#33aaff", rect: [0, 9, 16, 3]}
      fog:
        - {operation: fill}
        - {operation: reveal, cells: [[3, 4], [4, 4]]}
  tokens:
    - {id: miller, mat: yard, name: The miller, hit_points: 9}

Ids in the file are names of your own choosing; the answer says which real
ids they were given. The game is checked as a whole and made in one
transaction, or not at all. The paint and fog shapes are applied after it,
one request each, and are not part of that transaction.`

func authoringCommands() []*cli.Command {
	return []*cli.Command{
		{
			Path: words("game import"), Summary: "Make a game from a file: its mats, pieces, descriptions and images, in one request",
			Help: importHelp,
			Args: []cli.Arg{{Name: "file", Usage: "The game document, or - for stdin"}},
			Flags: []cli.Flag{
				{Name: "name", Value: "<name>", Usage: "Name the game otherwise than the file does"},
				{Name: "dry-run", Kind: cli.Bool, Usage: "Check the file and make nothing. Its images are still uploaded, since the check needs them"},
			},
			Examples: []string{"battlemat game import mill/game.yaml", "battlemat game import mill/game.yaml --dry-run"},
			Routes:   []string{"POST /games/import", "POST /assets", "GET /assets/by-content", "POST /mats/{mat_id}/overlay"}, Scope: "write",
			Handler: handler(func(c *Ctx) error { return importDocument(c, "") }),
		},
		{
			Path: words("mat import"), Summary: "Add a file's mats to a game that is already there",
			Help: "The file is a game document as \"game import\" takes one; its \"game\" part is not read. The mats are added after the ones the game has.",
			Args: []cli.Arg{{Name: "file", Usage: "The game document, or - for stdin"}},
			Flags: []cli.Flag{gameFlag(),
				{Name: "dry-run", Kind: cli.Bool, Usage: "Check the file and make nothing. Its images are still uploaded, since the check needs them"}},
			Routes: []string{"POST /games/{game_id}/import", "POST /assets", "GET /assets/by-content", "POST /mats/{mat_id}/overlay"}, Scope: "write",
			Handler: handler(func(c *Ctx) error {
				gameID, err := c.Game()
				if err != nil {
					return err
				}
				return importDocument(c, gameID)
			}),
		},
		{
			Path: words("validate"), Summary: "Check a game document against the server, making nothing",
			Help:   "The same check \"game import --dry-run\" makes. The file's images are uploaded to your library, since the check needs them.",
			Args:   []cli.Arg{{Name: "file", Usage: "The game document, or - for stdin"}},
			Routes: []string{"POST /games/import", "POST /assets", "GET /assets/by-content"}, Scope: "write",
			Handler: handler(func(c *Ctx) error {
				c.Inv.Set("dry-run", "true")
				return importDocument(c, "")
			}),
		},
		{
			Path: words("game export"), Summary: "Write a game as a document, with its images beside it",
			Help: `Writes a folder holding game.json (or game.yaml) and an assets folder with
the game's images: what "game import" reads, so a game can be kept in git,
copied, or moved to another account or server. With --output - the document
alone is printed, its images left on the server.

What a game is played with stays behind: who owns its pieces, its history,
its roll log and its players.`,
			Args: []cli.Arg{{Name: "game", Optional: true, Usage: "The game, as --game takes it"}},
			Flags: []cli.Flag{gameFlag(),
				{Name: "output", Short: "o", Value: "<folder>", Usage: "The folder to write, or - to print the document (a folder named for the game)"},
				{Name: "mats", Kind: cli.List, Value: "<ids>", Usage: "Only these mats, by id"},
				{Name: "format", Enum: []string{"json", "yaml"}, Usage: "How the document is written (json)"},
				{Name: "force", Kind: cli.Bool, Usage: "Write into a folder that has files in it, over those of the same names"}},
			Examples: []string{"battlemat game export -g name:Mill -o mill", "battlemat game export -g name:Mill -o - > mill.json"},
			Routes:   []string{"GET /games/{game_id}/export", "GET /assets/{asset_id}/content"}, Scope: "read",
			Handler: handler(exportGame),
		},
	}
}

// overlayShapes are the paint and fog a document asks for on one mat.
type overlayShapes struct {
	mat    string
	bodies []map[string]any
}

// shapeBody reads one shape of a document's "paint" or "fog" into an
// overlay change.
func shapeBody(overlay string, entry map[string]any, where string) (map[string]any, error) {
	body := map[string]any{"overlay": overlay, "operation": "paint"}
	operation := text(entry["operation"])
	if overlay == "color" {
		if operation != "" && operation != "paint" {
			return nil, fail.Invalidf("%s: paint in a document is painted, not %q", where, operation)
		}
		color := text(entry["color"])
		if color == "" {
			return nil, fail.Invalidf("%s needs a color", where)
		}
		body["color"] = color
	} else {
		switch operation {
		case "", "cover", "paint":
		case "reveal", "erase":
			body["operation"] = "erase"
		case "fill":
			body["operation"] = "fill"
			return body, nil
		default:
			return nil, fail.Invalidf("%s: a fog operation is cover, reveal or fill, not %q", where, operation)
		}
	}
	shapes := 0
	if rect, ok := entry["rect"]; ok {
		shapes++
		switch v := rect.(type) {
		case []any:
			if len(v) != 4 {
				return nil, fail.Invalidf("%s: a rect is [x, y, width, height]", where)
			}
			body["rect"] = map[string]any{"x": v[0], "y": v[1], "width": v[2], "height": v[3]}
		case map[string]any:
			body["rect"] = v
		default:
			return nil, fail.Invalidf("%s: a rect is [x, y, width, height]", where)
		}
	}
	if cells, ok := entry["cells"]; ok {
		shapes++
		body["cells"] = cells
	}
	if polygon, ok := entry["polygon"].([]any); ok {
		shapes++
		// One ring of points, or the rings themselves.
		if len(polygon) > 0 {
			if first, ok := polygon[0].([]any); ok && len(first) == 2 {
				if _, isNumber := first[0].(float64); isNumber {
					ring := append([]any{}, polygon...)
					if last, ok := ring[len(ring)-1].([]any); !ok || len(last) != 2 || last[0] != first[0] || last[1] != first[1] {
						ring = append(ring, first)
					}
					polygon = []any{ring}
				}
			}
		}
		body["polygon"] = polygon
	}
	if points, ok := entry["stroke"]; ok {
		shapes++
		body["points"] = points
		body["diameter"] = 1
		if diameter, ok := entry["diameter"]; ok {
			body["diameter"] = diameter
		}
	}
	if shapes != 1 {
		return nil, fail.Invalidf("%s needs one of rect, cells, polygon and stroke", where)
	}
	return body, nil
}

// takeShapes takes the "paint" and "fog" shapes out of a document's mats,
// since the server's document has no such fields.
func takeShapes(doc map[string]any) ([]overlayShapes, error) {
	var out []overlayShapes
	mats, _ := doc["mats"].([]any)
	for i, raw := range mats {
		mat, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		key := text(mat["id"])
		shapes := overlayShapes{mat: key}
		for _, part := range []struct{ field, overlay string }{{"paint", "color"}, {"fog", "fog"}} {
			value, present := mat[part.field]
			if !present {
				continue
			}
			delete(mat, part.field)
			entries, ok := value.([]any)
			if !ok {
				return nil, fail.Invalidf("mat %d: %q is a list of shapes", i+1, part.field)
			}
			for j, rawEntry := range entries {
				entry, ok := rawEntry.(map[string]any)
				where := "mat " + describeMat(mat, i) + ", " + part.field + " " + text(float64(j+1))
				if !ok {
					return nil, fail.Invalidf("%s is not a shape", where)
				}
				body, err := shapeBody(part.overlay, entry, where)
				if err != nil {
					return nil, err
				}
				shapes.bodies = append(shapes.bodies, body)
			}
		}
		if len(shapes.bodies) > 0 {
			if key == "" {
				return nil, fail.Invalidf("mat %d has paint or fog shapes and no id to find it by once it is made", i+1)
			}
			out = append(out, shapes)
		}
	}
	return out, nil
}

func describeMat(mat map[string]any, index int) string {
	if id := text(mat["id"]); id != "" {
		return "'" + id + "'"
	}
	return text(float64(index + 1))
}

// uploadDocumentImages uploads the image files a document's assets name,
// and names each by the asset it became.
func uploadDocumentImages(c *Ctx, client *api.Client, doc map[string]any, dir string) (uploaded, reused int, err error) {
	assets, _ := doc["assets"].([]any)
	for i, raw := range assets {
		asset, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		file := text(asset["file"])
		if file == "" {
			continue
		}
		// An image is beside the document, in its folder or under it. A
		// document from someone else must not be able to name a file of
		// yours from anywhere on the disk and have it uploaded.
		path := filepath.Join(dir, filepath.FromSlash(file))
		if inside, err := filepath.Rel(dir, path); filepath.IsAbs(filepath.FromSlash(file)) || err != nil ||
			inside == ".." || strings.HasPrefix(inside, ".."+string(filepath.Separator)) {
			return uploaded, reused, fail.Invalidf("asset %d (%s) names the file %q, which is outside the document's folder", i+1, text(asset["id"]), file).
				WithHint("put the image in the document's folder and name it by its path from there")
		}
		// Nor may a link in the folder lead out of it.
		if realDir, err := filepath.EvalSymlinks(dir); err == nil {
			if real, err := filepath.EvalSymlinks(path); err == nil {
				if inside, err := filepath.Rel(realDir, real); err != nil || inside == ".." || strings.HasPrefix(inside, ".."+string(filepath.Separator)) {
					return uploaded, reused, fail.Invalidf("asset %d (%s) names %q, a link to a file outside the document's folder", i+1, text(asset["id"]), file)
				}
			}
		}
		made, err := uploadImage(c, client, path, "", "")
		if err != nil {
			failure := fail.From(err)
			failure.Message = "asset " + text(float64(i+1)) + " (" + text(asset["id"]) + "): " + failure.Message
			return uploaded, reused, failure
		}
		if made["duplicate"] == true {
			reused++
		} else {
			uploaded++
		}
		delete(asset, "file")
		// The asset is named by its id here; the bytes' hash would name
		// the same one.
		delete(asset, "sha256")
		delete(asset, "size_bytes")
		asset["asset_id"] = made["id"]
	}
	return uploaded, reused, nil
}

// importDocument makes a game from a document, or with a game given adds
// the document's mats to it.
func importDocument(c *Ctx, gameID string) error {
	// A game with many mats takes the server longer than most requests.
	c.patience = 5 * time.Minute
	client, err := c.Client()
	if err != nil {
		return err
	}
	source := c.Inv.Arg("file")
	data, err := c.ReadFile(source)
	if err != nil {
		return err
	}
	loaded, err := loadDocument(data, source)
	if err != nil {
		return err
	}
	doc, ok := loaded.(map[string]any)
	if !ok {
		return fail.Invalidf("%s does not hold a game document", describeSource(source))
	}
	shapes, err := takeShapes(doc)
	if err != nil {
		return err
	}
	dir := "."
	if source != "-" {
		dir = filepath.Dir(source)
	}
	uploaded, reused, err := uploadDocumentImages(c, client, doc, dir)
	if err != nil {
		return err
	}

	dryRun := c.Inv.Bool("dry-run")
	query := url.Values{}
	if dryRun {
		query.Set("dry_run", "true")
	}
	if c.Inv.Has("name") {
		query.Set("name", c.Inv.String("name"))
	}
	route := "/games/import"
	if gameID != "" {
		route = api.Path("/games/{game_id}/import", "game_id", gameID)
	}
	var answer map[string]any
	if err := client.Post(c, route, query, doc, &answer); err != nil {
		return err
	}
	answer["images"] = map[string]any{"uploaded": uploaded, "already_there": reused}

	painted := 0
	for _, shape := range shapes {
		painted += len(shape.bodies)
	}
	if dryRun {
		if painted > 0 {
			answer["shapes"] = map[string]any{"would_apply": painted}
		}
		return c.Print(answer)
	}
	if painted > 0 {
		ids, _ := answer["ids"].(map[string]any)
		matIDs, _ := ids["mats"].(map[string]any)
		applied := 0
		for _, shape := range shapes {
			matID := text(matIDs[shape.mat])
			for _, body := range shape.bodies {
				err := error(fail.New(fail.Other, "the server did not say which mat '%s' became", shape.mat))
				if matID != "" {
					err = client.Post(c, api.Path("/mats/{mat_id}/overlay", "mat_id", matID), nil, body, nil)
				}
				if err != nil {
					// The game is made; say so, and what is missing.
					failure := fail.From(err)
					failure.Message = "the game was made, but painting mat '" + shape.mat + "' failed after " +
						text(float64(applied)) + " of " + text(float64(painted)) + " shapes: " + failure.Message
					failure.Detail = answer
					return failure
				}
				applied++
			}
		}
		answer["shapes"] = map[string]any{"applied": applied}
	}
	return c.Print(answer)
}

var unsafeFileChars = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// fileName is a name made safe to be a file's.
func fileName(name, fallback string) string {
	cleaned := strings.Trim(unsafeFileChars.ReplaceAllString(name, "-"), "-.")
	if cleaned == "" {
		return fallback
	}
	return cleaned
}

func exportGame(c *Ctx) error {
	c.patience = 5 * time.Minute
	client, err := c.Client()
	if err != nil {
		return err
	}
	gameID, err := c.Game()
	if err != nil {
		return err
	}
	query := url.Values{}
	if c.Inv.Has("mats") {
		query.Set("mats", strings.Join(c.Inv.List("mats"), ","))
	}
	var doc map[string]any
	if err := client.Get(c, api.Path("/games/{game_id}/export", "game_id", gameID), query, &doc); err != nil {
		return err
	}
	output := c.Inv.String("output")
	if output == "-" {
		return c.Print(doc)
	}
	game, _ := doc["game"].(map[string]any)
	if output == "" {
		output = fileName(strings.ToLower(text(game["name"])), "game")
	}
	format := "json"
	if c.Inv.Has("format") {
		format = c.Inv.String("format")
	}
	docPath := filepath.Join(output, "game."+format)
	if !c.Inv.Bool("force") {
		// Nothing of yours is written over: the folder is new, or empty.
		if entries, err := os.ReadDir(output); err == nil && len(entries) > 0 {
			return fail.New(fail.Conflict, "the folder %s is not empty", output).
				WithHint("give --force to write into it, over files of the same names, or another --output")
		}
	}
	if err := os.MkdirAll(filepath.Join(output, "assets"), 0o755); err != nil {
		return fail.New(fail.Other, "cannot create %s: %v", output, unwrapPathError(err))
	}

	// Each image is written beside the document and named there by its
	// file, so the folder is whole on its own.
	assets, _ := doc["assets"].([]any)
	total := 0
	used := map[string]bool{}
	for i, raw := range assets {
		asset, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		assetID := text(asset["asset_id"])
		if assetID == "" {
			continue
		}
		data, err := downloadImage(c, client, assetID)
		if err != nil {
			failure := fail.From(err)
			failure.Message = "cannot download the image '" + text(asset["id"]) + "': " + failure.Message
			return failure
		}
		ext := ".png"
		switch http.DetectContentType(data) {
		case "image/jpeg":
			ext = ".jpg"
		case "image/webp":
			ext = ".webp"
		}
		// Named as it was uploaded, when that is known, and by its id in
		// the document otherwise.
		name := fileName(strings.TrimSuffix(text(asset["filename"]), filepath.Ext(text(asset["filename"]))),
			fileName(text(asset["id"]), "image-"+text(float64(i+1))))
		for used[name+ext] {
			name += "-" + text(float64(i+1))
		}
		used[name+ext] = true
		if err := os.WriteFile(filepath.Join(output, "assets", name+ext), data, 0o644); err != nil {
			return fail.New(fail.Other, "cannot write %s: %v", name+ext, unwrapPathError(err))
		}
		total += len(data)
		delete(asset, "asset_id")
		asset["file"] = "assets/" + name + ext
	}

	var encoded []byte
	if format == "yaml" {
		if encoded, err = yaml.Marshal(doc); err != nil {
			return fail.New(fail.Other, "cannot write the document as YAML: %v", err)
		}
	} else {
		if encoded, err = marshalIndent(doc); err != nil {
			return err
		}
		encoded = append(encoded, '\n')
	}
	if err := os.WriteFile(docPath, encoded, 0o644); err != nil {
		return fail.New(fail.Other, "cannot write %s: %v", docPath, unwrapPathError(err))
	}
	mats, _ := doc["mats"].([]any)
	return c.Print(map[string]any{"game": game["name"], "path": output, "document": docPath, "mats": len(mats),
		"images": len(assets), "image_bytes": total})
}
