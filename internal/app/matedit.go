package app

import (
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/battlecorp/battlemat-cli/internal/api"
	"github.com/battlecorp/battlemat-cli/internal/fail"
	"github.com/battlecorp/battlemat-cli/internal/jsonpatch"
)

// stateFields are the fields of a mat's state, which GET /mats/{id}?fields=
// takes and "mat show --only" offers.
var stateFields = []string{
	"backgroundPlacement", "fogRegions", "gridSize", "gridType", "markerOrder", "markersById", "matPermissions",
	"nextObjectId", "nextTokenId", "objectOrder", "objectsById", "paintRegionsByColor", "revision", "schemaVersion",
	"tokenOrder", "tokensById", "wallOrder", "wallsById",
}

// fetchMat reads a mat with the named fields of its state; with none
// named, all of it. The state always has its revision.
func fetchMat(c *Ctx, client *api.Client, matID string, fields []string) (mat, state map[string]any, err error) {
	query := url.Values{}
	if len(fields) > 0 {
		query.Set("fields", strings.Join(fields, ","))
	}
	if err := client.Get(c, api.Path("/mats/{mat_id}", "mat_id", matID), query, &mat); err != nil {
		return nil, nil, err
	}
	state, _ = mat["data"].(map[string]any)
	if state == nil {
		return nil, nil, fail.New(fail.Network, "the server answered a mat without its state")
	}
	return mat, state, nil
}

// edit is a change to a mat's state, made by changing a copy of it: the
// CLI sends the difference as one JSON Patch.
type edit struct {
	// fields are the fields of the state the change reads and writes; nil
	// reads all of it.
	fields []string
	apply  func(env *editEnv) error
}

// editEnv is what a change works on.
type editEnv struct {
	c *Ctx
	// mat is the mat as it was read; state its data, to change in place.
	mat   map[string]any
	state map[string]any
	// summary goes into the receipt: the ids a change made or touched.
	summary map[string]any
}

// note adds an id to a list in the receipt.
func (env *editEnv) note(key, id string) {
	list, _ := env.summary[key].([]string)
	for _, existing := range list {
		if existing == id {
			return
		}
	}
	env.summary[key] = append(list, id)
}

// maxEditAttempts is how many times a change is made again on the mat as
// it now is, when someone else changed the mat in between.
const maxEditAttempts = 4

// editMat makes a change to a mat and prints its receipt.
func (c *Ctx) editMat(matID string, ed edit) error {
	receipt, err := c.applyEdit(matID, ed)
	if err != nil {
		return err
	}
	return c.Print(receipt)
}

// applyEdit makes a change to a mat: read the part of the state it needs,
// change it, and send the difference with the revision that was read. If
// the mat changed in between, the change is made again on the new state.
// The answer is the receipt: the mat's revision and what was touched. With
// --dry-run nothing is sent, and the receipt holds the patch.
func (c *Ctx) applyEdit(matID string, ed edit) (map[string]any, error) {
	client, err := c.Client()
	if err != nil {
		return nil, err
	}
	fields := ed.fields
	if fields != nil {
		fields = uniqueSorted(fields)
	}
	for attempt := 1; ; attempt++ {
		mat, state, err := fetchMat(c, client, matID, fields)
		if err != nil {
			return nil, err
		}
		before := jsonpatch.Clone(state)
		env := &editEnv{c: c, mat: mat, state: state, summary: map[string]any{}}
		if err := ed.apply(env); err != nil {
			return nil, err
		}
		revision := int(number(state["revision"]))
		delete(state, "revision")
		delete(before.(map[string]any), "revision")
		ops := jsonpatch.Diff(before, state)

		receipt := map[string]any{"id": matID, "revision": revision, "changed": len(ops) > 0}
		for key, value := range env.summary {
			receipt[key] = value
		}
		if c.Inv.Bool("dry-run") {
			receipt["dry_run"], receipt["changed"] = true, false
			receipt["base_revision"] = revision
			delete(receipt, "revision")
			if ops == nil {
				ops = []jsonpatch.Op{} // an empty patch is [], not null
			}
			receipt["patch"] = ops
			return receipt, nil
		}
		if len(ops) == 0 {
			return receipt, nil
		}
		var answer map[string]any
		_, err = doInto(c, client, api.Request{
			Method: http.MethodPatch, Path: api.Path("/mats/{mat_id}", "mat_id", matID),
			Header: http.Header{"If-Match": {strconv.Itoa(revision)}, "Prefer": {"return=minimal"}},
			Body:   map[string]any{"patch": ops},
		}, &answer)
		if err != nil {
			if failure := fail.From(err); failure.Kind == fail.Conflict && attempt < maxEditAttempts {
				c.Notef("the mat changed meanwhile: making the change again (attempt %d of %d)", attempt+1, maxEditAttempts)
				continue
			}
			return nil, err
		}
		receipt["revision"] = answer["revision"]
		receipt["changed"] = answer["changed"]
		receipt["operations"] = len(ops)
		if extra, ok := answer["patch"]; ok {
			// What the change set off besides itself: pin triggers.
			receipt["patch"] = extra
		}
		return receipt, nil
	}
}

func uniqueSorted(values []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, value := range values {
		if !seen[value] {
			seen[value] = true
			out = append(out, value)
		}
	}
	sort.Strings(out)
	return out
}

// object is a member of a state that is an object, made when it is not
// there yet.
func object(state map[string]any, key string) map[string]any {
	if existing, ok := state[key].(map[string]any); ok {
		return existing
	}
	made := map[string]any{}
	state[key] = made
	return made
}

// order is a member of a state that is a list of ids.
func order(state map[string]any, key string) []any {
	list, _ := state[key].([]any)
	return list
}

// withoutID is a list of ids without one of them.
func withoutID(list []any, id string) []any {
	out := make([]any, 0, len(list))
	for _, item := range list {
		if text(item) != id {
			out = append(out, item)
		}
	}
	return out
}
