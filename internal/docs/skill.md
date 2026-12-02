# Battlemat CLI guide (for AI agents)

`battlemat` is the command line for Battlemat, a virtual tabletop. Use this guide when you run a game, or build one, through the CLI. `battlemat commands --json` lists every command with its arguments and flags, and `battlemat <command> --help` explains one.

## 1) Setup

- **Token:** set `BATTLEMAT_TOKEN` to an API token (`bmat_pat_...`). Your user makes one in the app: User Settings on the games page, API Tokens. A token needs the `write` scope to change anything.
- **Check it first:** `battlemat auth status` prints who the token is and its scopes.
- **Server:** `BATTLEMAT_URL`, when it is not `https://api.battlemat.app`.
- **Defaults:** set `BATTLEMAT_GAME` (and `BATTLEMAT_MAT`) once, and leave `--game` and `--mat` off every command after. When you give `--game` for another game, `BATTLEMAT_MAT` is not used: you get that game's active mat unless you name a mat.

Never ask your user to paste a token into the conversation when they can set it in the environment.

## 2) Conventions

- **Output:** results are one line of JSON on stdout. Nothing else is written there.
- **Errors:** one line of JSON on stderr: `{"error": {"kind", "message", "status", "retryable", "hint"}}`. `message` is the server's own explanation; read it before trying again.
- **Exit codes:** `0` done, `2` bad usage, `3` not signed in, `4` not allowed (scope or role), `5` not found, `6` conflict, `7` the server refused the content, `8` rate limited, `9` network or server failure, `1` anything else.
- **Receipts:** a change answers the mat's new `revision` and the ids it touched, not the whole mat.
- **Destructive commands** (`game delete`, `mat delete`, `mat put`, ...) need `--yes`, and the game or mat named on the command line: they do not act on a default.
- **Rate limits** are waited out for you, up to three times.

## 3) Naming things

- **A game:** its id, or `name:<its name>`: `--game "name:The Mill"`.
- **A mat:** its id, `name:<its name>`, or `active` for the game's active mat. With a game and no mat, the active mat is used.
- **A token or object on a mat:** its id, or `name:<its name>`.
- **A name two things share is refused**, with the candidates' ids in the error's `detail`. Name one by id, or give `--all` where a command takes it.
- **Coordinates** are `x,y`: the 0-based column and row of a piece's top-left cell. `0,0` is the board's top-left.

## 4) Look before you change

A busy mat's paint and fog run to megabytes. Read the part you need:

```bash
battlemat mat show --summary                 # counts, grid, permissions: no paint or fog
battlemat mat token list                     # the tokens, with ids, names and places
battlemat mat object list
battlemat mat show --only tokens,walls --state
battlemat mat get /tokensById/<id>/hitPoints
battlemat game show                          # active mat, description, DM notes
```

`mat show --only` takes `tokens`, `objects`, `walls`, `lines`, `paint`, `fog`, `grid`, `permissions` and `background`.

## 5) Build a table

```bash
battlemat game create "The Sunken Shrine"
export BATTLEMAT_GAME="name:The Sunken Shrine"
battlemat mat create "Shrine" --rows 24 --columns 32 --activate
battlemat game update --description "The village priest has vanished." --dm-notes "The priest leads the cult."
battlemat mat update --description "Moonlight falls on a cracked altar."
battlemat mat background set shrine.png      # uploads the file, or takes an asset id
```

`description` is what the players read; never put secrets in it. `dm-notes` are the DM's alone.

Place tokens, each with its metadata and rolls, as one change:

```bash
battlemat mat token add --at 10,12 --name "Goblin Boss" --size large --hp 21 --hidden \
  --dm-notes "Flees at half hit points." --roll "Scimitar:1d6+2"
battlemat mat token add -f goblins.json      # many at once, up to 50
```

`goblins.json` holds `{"tokens": [{"x": 12, "y": 12, "name": "Goblin", "hit_points": 7}, ...]}`.

Place a pin: an object the players open to read, with notes and rolls for the DM, and optionally a trigger or a link to another mat:

```bash
battlemat pin add --at 12,7 --name "Pit trap" --hidden --trigger --trigger-crossing \
  --dm-notes "DC 12 Dexterity save or fall 20 ft." --roll "Falling damage:2d6"
battlemat pin add --at 3,3 --name "Cellar door" --emoji 🚪 --link name:Cellar
```

## 6) Run the board

```bash
battlemat mat token move name:Rogue 14,9
battlemat mat token move name:Goblin --by 0,-2 --all
battlemat mat token set name:Rogue hp=11 conditions='["poisoned"]'
battlemat mat token set name:"Goblin Boss" hidden=false
battlemat mat token remove name:Goblin --all
battlemat mat object set name:"Pit trap" hidden=false
battlemat mat wall add 2,2 8,2 8,6            # a run of walls through these corners
battlemat mat initiative roll --all
battlemat mat initiative next
battlemat mat initiative list
```

`mat token set` takes `name`, `color`, `size`, `icon`, `hidden`, `hp`, `initiative`, `init_mod`, `conditions`, `altitude`, `owner`, `active` and `asset`; a value of `null` removes a field. Each value must be of its field's kind (`hidden=true`, `hp=11`): one that is not is refused, not stored. It changes the piece on the board. `--metadata` also writes `name`, `hp` and `init_mod` to the token's metadata, which `token update` changes on its own.

Each of these commands reads the part of the mat it needs, works out a JSON Patch, and sends it with the revision it read. If someone else changed the mat meanwhile, the command makes its change again on the new state, so you do not handle conflicts yourself. `--dry-run` prints the patch and sends nothing. (Placing a token or a pin, paint, fog and undo are requests of their own and have no `--dry-run`.)

### Many changes as one

`mat do` makes several changes as one patch: one revision, one step to undo, all or nothing.

```bash
battlemat mat do <<'EOF'
{"do": "token.move", "token": "name:Rogue", "to": [14, 9]}
{"do": "token.set", "token": "name:Rogue", "set": {"hp": 11}}
{"do": "object.set", "object": "name:Pit trap", "set": {"hidden": false}}
EOF
```

`battlemat mat do --list` lists the operations. Use `mat do` whenever a turn is more than one change: it is one request, and the table sees it happen at once.

### Paint and fog

The server merges what you paint into what is there. Give one shape: `--rect x,y,width,height`, `--cells "x,y x,y"`, `--polygon "x,y x,y x,y"` or `--stroke "x,y x,y"`.

```bash
battlemat mat paint --color '#33aaff' --rect 0,9,16,3
battlemat mat paint --erase --cells "5,5 5,6"
battlemat mat fog --fill
battlemat mat fog --reveal --rect 8,6,6,5
```

### Undo

```bash
battlemat mat undo        # the mat's last change, whoever made it
battlemat mat redo
battlemat mat history     # {"history": {"canUndo", "canRedo"}}
```

### Rolls and handouts

```bash
battlemat roll 2d6+3 --show                   # rolled here, logged, and shown at the mat
battlemat roll token <token id> Scimitar      # one of a token's own rolls
battlemat token roll list <token id>
battlemat mat handout name:"Old map"          # shows a visible pin to everyone at the mat
battlemat mat activate name:Cellar            # takes the table to another mat
```

## 7) Exact edits

When no command says what you mean, edit the state itself. `battlemat schema mat-state` prints its JSON Schema.

```bash
battlemat mat set /tokensById/<id>/altitude 6
battlemat mat unset /tokensById/<id>/altitude
echo '[{"op":"replace","path":"/gridSize","value":{"rows":36,"columns":54}}]' | battlemat mat patch
battlemat mat diff -f wanted.json             # the patch that would make the mat match a file
battlemat mat diff -f wanted.json --apply
```

Do not patch `paintRegionsByColor` or `fogRegions`: use `mat paint` and `mat fog`. The server validates the whole state after every change and refuses one that leaves it malformed (exit code 7), saying why.

## 8) A whole game from a file

Write the game as one document and import it. It is checked as a whole and made in one transaction, or not at all.

```yaml
game:
  name: The Mill
  description: A mill by a stream.
  dm_notes: The miller is a smuggler.
  active_mat: yard
assets:
  - id: map
    file: assets/yard.png              # an image beside this file, uploaded for you
mats:
  - id: yard
    name: Yard
    background: map
    state:
      gridSize: {rows: 12, columns: 16}
      tokensById:
        miller: {id: miller, name: Miller, icon: M, color: "#8a6d3b", x: 3, y: 4, size: medium}
      tokenOrder: [miller]
    paint:
      - {color: "#33aaff", rect: [0, 9, 16, 3]}
    fog:
      - {operation: fill}
      - {operation: reveal, cells: [[3, 4], [4, 4]]}
  - {id: cellar, name: Cellar}
tokens:
  - id: miller
    mat: yard
    name: The miller
    description: Floury and nervous.
    hit_points: 9
    rolls: [{name: Rolling pin, num_dice: 1, dice_type: 4, modifier: 1}]
```

```bash
battlemat validate mill/game.yaml             # checked by the server; no game is made
battlemat game import mill/game.yaml          # answers the real ids: {"ids": {"mats": {"yard": "..."}}}
battlemat mat import more-mats.yaml -g name:"The Mill"
battlemat game export -g name:"The Mill" -o mill-copy
```

- Ids in the file are names of your choosing, used only inside it. Use the real ids the import answers from then on.
- `paint` and `fog` shapes are applied after the game is made, one request each, and are not part of the transaction.
- An image's `file` is a path inside the document's own folder. `validate` uploads the images too, since the server's check needs them.
- A token's `rolls` are exactly the rolls it gets: an import does not parse descriptions for rolls.
- `battlemat schema game-document` prints the document's JSON Schema.

## 9) Watch a table

`mat watch` prints what happens at a mat, one JSON object to a line: `matPatch` (a change), `userConnected`, `roll`, `handout`, `pinTriggered` (the DM only), `activeMatChanged` and more.

```bash
battlemat mat watch --until pinTriggered --for 600    # wait up to ten minutes for a trap to be sprung
battlemat mat watch --types matPatch,roll
```

With `--until` the command exits 0 when that message arrives, and 1 when the time runs out first. Do not poll the mat in a loop to see whether something changed: watch it, or read `battlemat mat show --only revision --state`.

## 10) Images

```bash
battlemat asset upload goblin.png             # answers the asset; an image you already have is not sent again
battlemat asset generate "top-down ruined stone altar in a swamp" --wait
battlemat mat token add --at 4,4 --name Goblin --asset <asset id>
```

Generated images count against a monthly allowance: `battlemat user usage`.

## 11) Anything else

`battlemat api <METHOD> <path>` calls any route with your token: `battlemat api GET /auth/whoami`. `battlemat skill --api` prints the server's guide to its HTTP API.
