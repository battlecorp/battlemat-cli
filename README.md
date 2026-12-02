# battlemat-cli

`battlemat` is the command line for [Battlemat](https://battlemat.app), a virtual tabletop. It does what the API can do: run a table, edit a mat in detail, and build whole games from files. It is made to be used by people and by AI agents alike.

It is one static binary that starts in a few milliseconds. It needs a Battlemat server of version 0.60.0 or later.

## Install

On Linux and macOS:

```sh
curl -fsSL https://raw.githubusercontent.com/battlecorp/battlemat-cli/main/install.sh | sh
```

The script downloads the release for your machine, checks it against the release's checksums, and installs it in `~/.local/bin`. It also adds the short name `bm`, unless something else already has that name: a program on your `PATH`, or a file in that folder.

On Windows, download the zip from the [releases](https://github.com/battlecorp/battlemat-cli/releases) and put `battlemat.exe` on your `PATH`.

With a Go toolchain:

```sh
go install github.com/battlecorp/battlemat-cli/cmd/battlemat@latest
```

To add the short name by hand: `alias bm=battlemat`.

## Sign in

Make an API token in the app (User Settings on the games page, API Tokens), then:

```sh
battlemat auth login          # paste the token at the hidden prompt
battlemat auth status
```

Or sign in without a token to paste. The CLI shows a code, you approve it in the app, and it is given a token of its own:

```sh
battlemat auth login --device
```

Agents and scripts need no login. Set `BATTLEMAT_TOKEN` instead.

## A first session

```sh
battlemat game create "The Sunken Shrine"
battlemat context set --game "name:The Sunken Shrine"

battlemat mat create Shrine --rows 24 --columns 32 --activate
battlemat mat background set shrine.png

battlemat mat token add --at 10,12 --name "Goblin Boss" --size large --hp 21 --hidden --roll "Scimitar:1d6+2"
battlemat pin add --at 12,7 --name "Pit trap" --hidden --trigger --dm-notes "DC 12 Dexterity save."

battlemat mat fog --fill
battlemat mat fog --reveal --rect 8,6,6,5

battlemat mat token move "name:Goblin Boss" 14,9
battlemat mat token set "name:Goblin Boss" hp=12 hidden=false
battlemat roll 2d6+3 --show
battlemat mat undo
```

`battlemat --help` lists the commands, and `battlemat <command> --help` explains one.

## What it does

| | Commands |
|---|---|
| Games and mats | `game`, `mat list/create/show/update/delete/activate`, `player`, `guest` |
| The board | `mat token`, `mat object`, `pin add`, `mat wall`, `mat line`, `mat grid`, `mat permissions`, `mat initiative` |
| Paint, fog, history | `mat paint`, `mat fog`, `mat undo`, `mat redo`, `mat history` |
| Exact edits | `mat get`, `mat set`, `mat unset`, `mat patch`, `mat diff`, `mat edit`, `mat put` |
| Many changes as one | `mat do` |
| Whole games as files | `game import`, `game export`, `mat import`, `validate` |
| Live | `mat watch`, `game watch`, `ws` |
| Dice, tokens, images | `roll`, `token`, `asset`, `mat background`, `mat handout` |
| The mat's AI | `mat ai`, `mat ai-jobs` |
| Adventures | `adventure` |
| Anything else | `api <METHOD> <path>` |

### Naming things

A game is named by its id or as `name:<its name>`. A mat is named by its id, as `name:<its name>`, or as `active` for the game's active mat, which is also what you get when you name no mat. A token or object on a mat is named the same way. A name that two things share is refused, with the candidates listed.

`battlemat context set --game ... --mat ...` stores defaults in your profile. `BATTLEMAT_GAME` and `BATTLEMAT_MAT` do the same for a script, and `--game` and `--mat` come before both.

### Changes to a mat

The commands that move, change and remove what is on a mat (tokens, objects, walls, lines, the grid, permissions, initiative, and `mat set`, `mat unset` and `mat do`) read the part of the mat they need, work out a JSON Patch, and send it with the revision they read. If someone else changed the mat meanwhile, the command makes its change again on the new state. On these, `--dry-run` prints the patch and sends nothing.

Placing a token or a pin, painting, fog and undo are requests of their own, which the server applies to the mat as it is.

`mat do` makes several changes as one patch: one revision, one step to undo, all or nothing.

```sh
battlemat mat do <<'EOF'
{"do": "token.move", "token": "name:Rogue", "to": [14, 9]}
{"do": "token.set", "token": "name:Rogue", "set": {"hp": 11}}
{"do": "wall.add", "points": [[2, 2], [8, 2]]}
EOF
```

### Whole games as files

`game import` makes a game from one document, in JSON or YAML: its mats, pieces, descriptions and images. The server checks it as a whole and makes it in one transaction, or not at all.

```sh
battlemat validate mill/game.yaml      # checked by the server; no game is made
battlemat game import mill/game.yaml
battlemat game export -g "name:The Mill" -o mill-copy
```

`game export` writes the same format into a folder with the images beside it, so a game can be kept in git, copied, or moved to another account or server. `battlemat game import --help` shows the format.

A document's images are files in its own folder. `validate` and `game import --dry-run` upload them to your library, since the server's check needs them there; nothing else is made.

## For agents

- **Token:** `BATTLEMAT_TOKEN`. **Server:** `BATTLEMAT_URL`. **Defaults:** `BATTLEMAT_GAME`, `BATTLEMAT_MAT`.
- **Output:** results are one line of JSON on stdout when it is not a terminal.
- **Errors:** one line of JSON on stderr, with a `kind`, the server's own `message` and a `retryable` flag.
- **Receipts:** a change answers the mat's new revision and the ids it touched, not the whole mat.
- **No prompts:** destructive commands need `--yes`.
- **Discovery:** `battlemat skill` prints the guide for agents, `battlemat commands --json` the catalog of every command, and `battlemat schema mat-state` the schema of a mat's state.

| Exit code | Meaning |
|---|---|
| 0 | Done |
| 1 | Any other failure |
| 2 | Bad usage |
| 3 | Not signed in, or the token is refused |
| 4 | The token lacks the scope, or the account the right |
| 5 | Not found |
| 6 | Conflict: the mat changed, or there is nothing to undo |
| 7 | The server refused the content |
| 8 | Rate limited, after retries |
| 9 | Network or server failure |

### MCP

`battlemat mcp` serves the commands to an agent as tools over stdio (the Model Context Protocol). Each command is a tool named for its words: `mat_token_move`. There are many, so `--groups` offers only some:

```json
{
  "mcpServers": {
    "battlemat": {
      "command": "battlemat",
      "args": ["mcp", "--groups", "game,mat,pin,roll,asset"],
      "env": {"BATTLEMAT_TOKEN": "bmat_pat_..."}
    }
  }
}
```

## Settings

Flags come first, then the environment, then the stored profile.

A token goes only to the server it is for. `BATTLEMAT_TOKEN` is sent to `--url` or `BATTLEMAT_URL`, or to the default server: never to a stored profile's. A stored profile's token is sent to the server it was signed in to, and to no other. `--profile` chooses a stored profile even when `BATTLEMAT_TOKEN` is set.

A default mat goes with the default game beside it. Naming another game (`--game` over `BATTLEMAT_MAT`, or `BATTLEMAT_GAME` over the profile's mat) means that game's active mat, unless you name a mat too. Commands that delete or replace (`game delete`, `mat delete`, `mat put`) do not act on a default at all: name the game or the mat on the command line.

| Variable | Use |
|---|---|
| `BATTLEMAT_TOKEN` | The API token |
| `BATTLEMAT_URL` | The server, by default `https://api.battlemat.app` |
| `BATTLEMAT_PROFILE` | Which stored profile to use |
| `BATTLEMAT_GAME`, `BATTLEMAT_MAT` | Defaults for the game and the mat |
| `BATTLEMAT_CONFIG` | Where the config file is |

Profiles are kept in `battlemat/config.json` in your config directory, readable only by you. `battlemat auth login --profile work --url https://...` signs a second one in, and `battlemat auth use work` switches to it.

Shell completion: `eval "$(battlemat completion bash)"`, or `zsh` or `fish`.

## Development

```sh
make build      # bin/battlemat, static, without cgo
make test       # unit tests, against a stand-in server
make budget     # the binary's size and start-up time
make cross      # every release target
```

One command table (`internal/app`) drives the help, completion, the catalog and the MCP tools. A test holds it to the server's API document (`contract/openapi.json`): every published route is used by a command, or excluded with a reason.

The live suite runs the built binary against a real server, making and deleting games of its own:

```sh
BATTLEMAT_TEST_URL=https://... BATTLEMAT_TEST_TOKEN=bmat_pat_... make live
```

The version is set in `cmd/battlemat/main.go`. A release is made by pushing the tag of that version: `git tag v0.1.0 && git push origin v0.1.0`. The release workflow refuses a tag that does not match.

## License

MIT. See [LICENSE](LICENSE).
