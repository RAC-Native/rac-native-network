# The API, version 1

JSON over HTTPS. A client is given one address, the network's, and asks `/v1/info` for the rest.

Rules that keep old and new clients working together: a server ignores fields it does not know, a client does the same, and
a field never changes its meaning. A change that breaks this is a `/v2`, listed in `info.api`.

## The network's address

What a player types:
- `rac.example.org` or `rac.example.org:8443`: HTTPS, with a certificate checked as usual.
- `https://203.0.113.5:8470#sha256=<pin>`: a self-signed server. The client skips the usual checks and instead requires the
  certificate's public key (SubjectPublicKeyInfo, DER) to have this SHA-256, written in base64url without padding. Any other
  key is refused before anything is sent.

A client never uses plain HTTP, and never falls back from a pin that does not match.

## `GET /v1/info`

```json
{"service": "rac-native-network", "api": [1], "version": "1.0.0", "name": "RAC Native Network", "message": "",
 "relay": "rac.example.org:47110", "heartbeat_s": 15, "expiry_s": 45,
 "chat_log": {"on": true, "key": false, "days": 90}}
```

`chat_log` says whether this network keeps chat logs (below), whether a game needs a key to open one, and for how many days
an idle log is kept. Older servers have no `chat_log`: they keep none.

`relay` is where hosts register and where the codes in this network's lists are valid. Empty: there is none.

## Every game is apart

Lobbies live under their game: `/v1/games/{game}/lobbies`, where `{game}` is the engine's `RAC_GAME_ID` (1 to 4 for the four
games; a mod uses its own number). No request returns lobbies of two games (but the operator's), and a lobby's id means nothing under another
game's path. The engine checks again when players connect: a game refuses a peer with another game id, protocol major or
simulation id, so even a code typed by hand cannot join two different games.

## `GET /v1/games/{game}/lobbies`

Newest first, 200 at most. `total` counts every match. The filters, all optional:

| | |
|---|---|
| `protocol_major` | the same `rac::net` protocol major |
| `sim` | exactly this simulation id (the same build and the same mods) |
| `mode` | exactly this mode |
| `joinable=1` | there is room, and the game has not started or lets players drop in |
| `limit` | fewer than 200 |

```json
{"total": 1, "lobbies": [{
  "id": "9f2c51d07a3be846", "game_id": 1, "sim": "2f6c1a", "protocol_major": 1, "build": "rac1 1.0",
  "name": "Veldin together", "mode": "coop", "map": "Veldin", "players": 1, "max_players": 4, "state": "lobby",
  "password": false, "drop_in": true, "extra": {"difficulty": "hard"},
  "join": {"code": "K7QM-2XA"}, "key": "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8", "age_s": 12}]}
```

`join` has either `code`, joined through the network's relay, or `address` (`ip:port`), joined directly. `key` is
the host's public key: a game joins with it and accepts no other host (rac-engine's `docs/online.md` 9.27), so neither the relay
nor anyone else on the way can pose as the host. A quick match is
this request with `sim` and `joinable=1`, and joining the first that answers.

## `POST /v1/games/{game}/lobbies`

| Field | |
|---|---|
| `name` | required, 48 bytes |
| `sim` | required, 64 bytes |
| `protocol_major` | required |
| `max_players` | required, 1 to 64 |
| `code` or `port` | exactly one. `code`: from the network's relay. `port`: an open UDP port from 1024 up, on the machine that sends the request |
| `key` | required: the host's public key, 32 bytes in base64url without padding (43 characters) |
| `players` | 0 to `max_players` |
| `state` | `lobby` (default) or `playing` |
| `mode`, `map`, `build` | 32, 48 and 64 bytes |
| `password`, `drop_in` | shown to players; the host enforces them |
| `extra` | the game's own, at most 16 pairs of strings (32 and 64 bytes) |

Texts are one line of UTF-8; unprintable characters are removed. The answer is `201` with `{"token": "...", "lobby": {...}}`.
The token is needed to change the lobby: keep it in memory, never show it.

With `port` the host's address is published to everyone who reads the list. A game must ask the player first. With `code` it
is not, but the relay still tells it to a guest who joins, and the guest's to the host, so that the two can connect directly
([security.md](security.md)).

## `PATCH` and `DELETE /v1/games/{game}/lobbies/{id}`

Both need `Authorization: Bearer <token>`.

`PATCH` takes the fields that change (not `sim`, `protocol_major`, `key`, `code` or `port`). `{}` is a heartbeat. Send one every
`heartbeat_s`, and one when something changes. A lobby not heard from for `expiry_s` is gone. On `404` the host creates it
again: the server may have restarted.

`DELETE` unlists it and answers `204`.

## Chat logs

The chat itself never goes through the network: it travels in the session, encrypted between the players (rac-engine's
`chat.h`). A host whose players agreed to it can also send the lines it numbered to the network, which writes them to a file
for whoever runs it, to read later (for testers: ideas said during a game are not lost). Nobody else can read them back.
A game that does this must say so to every player, on the lobby and in the chat, before the first line is sent.

`POST /v1/games/{game}/chats` opens a log. With `chat_log.key`, it needs `Authorization: Bearer <key>`.

```json
{"title": "Veldin together", "build": "rac1 dev", "mode": "coop"}
```

48, 64 and 32 bytes. The answer is `201` with `{"id": "1f0c...", "token": "...", "max_lines": 10000, "batch": 50}`; keep the
token in memory, as a lobby's.

`POST /v1/games/{game}/chats/{id}/lines`, with `Authorization: Bearer <token>`, adds lines, `batch` at most:

```json
{"lines": [{"n": 12, "member": 1, "name": "Ania", "text": "the wrench glitch is back after dying"}]}
```

`n` is the host's number for the line (from 1, rising). A line whose `n` is not above the highest kept is skipped, so a
request sent again after a lost answer keeps nothing twice. The answer is `{"kept": 1}`. A log not written to for 30 minutes
is closed; on `404` the host opens a new one (the server may have restarted). On `413 chat_full` it opens a new one too.

`DELETE /v1/games/{game}/chats/{id}`, with the token, closes it: `204`.

## For the operator

With `-admin-token`, `https://<network>/admin/` shows every game's lobbies and the chat logs live, and the same with `Authorization: Bearer <admin token>`:

| | |
|---|---|
| `GET /v1/admin/chats` | `{"chats": [{"id", "game_id", "title", "build", "mode", "started", "last", "lines", "bytes", "open", "file"}]}`, newest first |
| `GET /v1/admin/chats/{id}?after=N` | `{"chat": {...}, "lines": [{"seq", "n", "member", "name", "text", "at"}]}`: the lines after `seq` N. Poll it to follow a game |
| `GET /v1/admin/chats/{id}/file?format=txt&offset=60` | the log as text, times `offset` minutes east of UTC; `format=jsonl`: its file as kept |
| `GET /v1/admin/chats.zip?offset=60` | every log, both ways, in one archive |
| `DELETE /v1/admin/chats/{id}` | deletes it |
| `GET /v1/admin/lobbies` | `{"lobbies": [...], "blocks": [{"id", "host", "game_id", "name", "until", "left_s"}]}`: the lobbies of every game, each as in its list with `seen_s`, the seconds since its last heartbeat |
| `DELETE /v1/admin/lobbies/{id}` | takes one game off the list, and keeps it off for 12 hours: `{"block": {...}}` |
| `POST /v1/admin/blocks` | `{"lobby": "<id>", "minutes": 1440}` blocks that lobby's host, by its address and its key, for up to 30 days: `201` with `{"block": {...}, "removed": 2}`, the lobbies that went |
| `DELETE /v1/admin/blocks/{id}` | lifts a block, of either kind |

A game taken off gets `404` on its next heartbeat, then `403 blocked` when it lists itself again; it keeps trying, more and
more slowly, and is back once the block ends. This changes the list only: a session already running goes on, and a player who
has its code can still join it. Blocks are kept in memory, so a restart lifts them.

Without the token every one is `401`, and after ten wrong ones from an address `429`. Without `-admin-token` (or from outside
`-admin-allow`) they are all `404`. Chat files are `<chat-dir>/<game>/<started>_<id>.jsonl`: a `start` record, `line`s, and an
`end`.

## Errors

`{"error": {"code": "invalid", "message": "name: required"}}`. Act on `code`; `message` is for logs.

| Status | `code` | |
|---|---|---|
| 400 | `invalid`, `bad_request` | the request is wrong: do not repeat it |
| 403 | `wrong_token` | |
| 403 | `blocked` | the operator took this game, or its host, off the list for a while |
| 404 | `not_found` | gone, expired, or another game's |
| 409 | `already_listed` | this code or address is in a list already |
| 413 | `too_large`, `chat_full` | over 8 KiB (64 KiB for chat lines); a chat log at its end |
| 429 | `rate_limited`, `too_many_lobbies`, `too_many_chats` | wait `Retry-After` seconds; eight lobbies, four open chat logs per address |
| 503 | `full` | 2,000 lobbies |
