# RAC Native Network

A small, self-hostable matchmaking server for the Ratchet & Clank native ports. Hosts list their games, players find one
and join it. It runs no game: a game runs on its players' machines.

It is two small programs:

| | What it does | Port |
|---|---|---|
| **network** (this repository, Go) | the list of open games, one list per game, over HTTPS | behind your HTTPS proxy, or its own |
| **relay** ([rac-engine](https://github.com/RAC-Native/rac-engine)'s `rac-net-server --relay`, unchanged) | gives a host its code, introduces the host and each guest to each other, and forwards their encrypted packets when their routers do not let them connect directly | UDP 47110 |

There are no accounts, nothing is stored on disk, and no player address is logged by the directory. The one exception is
optional: an operator may keep the chat of games whose host turned it on, for testers ([Chat logs](docs/protocol.md#chat-logs)). Players choose the
server in the game's settings, so anyone can run one.

## Run your own

You need Docker with Compose, and UDP port 47110 open on the firewall and forwarded by the router.

```bash
git clone https://github.com/RAC-Native/rac-native-network
cd rac-native-network
cp .env.example .env    # set RNN_HOST: the name players reach this machine at
```

**With a domain name** (recommended). Point it straight at the machine, put an HTTPS proxy in front
([Caddy example](deploy/Caddyfile.example)), then:

```bash
docker compose up -d --build
```

Players enter `rac.example.org`.

**Without a domain name.** The server makes its own certificate and prints an address that contains the fingerprint of its
key. Clients accept that key and no other.

```bash
docker compose -f compose.yaml -f compose.self-signed.yaml up -d --build
docker compose logs network    # https://YOUR-HOST:8470#sha256=...
```

Forward TCP 8470 as well, and give players that whole address. Keep the `identity` volume: a new key is a new address.

## Settings

Set these in `.env` for Compose. `rac-native-network -help` lists every flag for running the program on its own.

| | |
|---|---|
| `RNN_HOST` | the name or address players reach this machine at (required) |
| `RNN_NAME`, `RNN_MESSAGE` | shown to players |
| `RNN_PORT` | the directory's port (8470) |
| `RNN_RELAY_PORT` | the relay's UDP port (47110) |
| `RNN_CHAT_DIR` | keep chat logs here (`/data/chats` in Compose); empty: none |
| `RNN_ADMIN_TOKEN` | see the open games, take one off the list, block a host and read the chat logs at `https://YOUR-HOST/admin/` (32 characters or more); `RNN_ADMIN_ALLOW` limits it to some addresses |
| `RNN_CHAT_KEY`, `RNN_CHAT_DAYS`, `RNN_CHAT_MAX_MB` | a key games need to open a log; days an idle log is kept (90); space for all (500 MB; at most 20,000 logs, the oldest go first) |

## Documentation

- [deploy/README.md](deploy/README.md): putting a network online, step by step.
- [docs/protocol.md](docs/protocol.md): the API, for anyone writing a client.
- [docs/security.md](docs/security.md): what is protected, what is not, and why.

## Development

```bash
go vet ./... && go test -race ./...
tests/e2e/run.sh PATH/TO/rac-engine    # the real images, the real relay, two players
```

MIT license ([LICENSE](LICENSE)), RAC-Native contributors ([CREDITS.md](CREDITS.md)).

## How we use AI

RAC Native is a fan project led by people and built with heavy use of AI coding tools, mainly Claude. AI writes much of the code. We decide what to build, set the direction and playtest the games. The code is public, so you can judge it for yourself.
