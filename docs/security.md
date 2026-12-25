# Security

## What is protected
- **The directory is HTTPS only**, with a certificate from a public authority (through the proxy) or a pinned key.
- **The game traffic** goes over UDP, not through the directory. The engine encrypts it between the players (X25519 and
  XChaCha20-Poly1305, rac-engine's `docs/online.md` 9.10). The relay forwards sealed packets and cannot read them.
- **The relay cannot pose as the host.** Each game is listed with its host's public key, and a player who joins from the list
  accepts only the host that proves it holds the secret half (online.md 9.27).
- **The relay remembers nothing of an address that has not proven it is real**, and stops answering a source that tries many
  wrong codes.
- **Only the host changes its lobby**: a random 256-bit token, kept as a hash and compared in constant time.
- **Nobody can list someone else's address**: a directly reachable host is listed at the address its request came from, and a
  code can only be one of the network's own relay. The list cannot be used to aim players at a third party.
- **`X-Forwarded-For` counts only from a trusted proxy.**
- **What players read** is short, printable, single-line text. No control or direction-changing characters.
- **Limits** per IPv4 address or IPv6 /64: requests, new lobbies, and lobbies at once, and clients on the relay. Also limits
  on the size of a request, the time it may take, and the lobbies in all.
- **The containers** hold one static binary, run as an ordinary user with no capabilities, on a read-only file system, with
  limits on memory, processor and processes. With [deploy/firewall.nft](../deploy/firewall.nft) they cannot open a connection to
  anything, and the relay's traffic has a ceiling, for each address and in all.

- **The operator can take a game off the list and block its host**, with the admin token only (below). A block holds the
  host's address and key in memory, is never written down, and ends by itself. The admin page does not show addresses, beyond
  those a host with an open port publishes itself.
- **Chat logs are off** unless the operator turns them on, and then only a host that chose to sends lines. Only the operator
  reads them, with a token of 32 characters or more, compared in constant time; wrong tokens from an address are slowed down.
  The admin page loads nothing from elsewhere and runs no inline script (a strict Content-Security-Policy), shows every line
  as text, keeps the token in the browser and sends it only as a header, so no other site can act with it. Logs have limits
  of their own: lines and bytes per log, logs open per address, days kept, and space in all (the oldest go first).

## What is not
- **The network's operator.** The list says which key a host has, so whoever runs the directory could name their own. Use a
  network you trust, or your own.
- **A code read aloud.** `K7QM-2XA` alone does not carry the host's key, so it is as safe as the relay is honest. The full code,
  made to be copied, does: `K7QM-2XA@relay.example.org#<key>`. A game found on the local network has no key either.
- **A kept chat is readable by the operator**, in plain text on the server's disk. Its lines are what the players wrote, as
  the host relayed them: the host could leave lines out or make them up. Players must be told; a game that keeps the chat says
  so before the first line.
- **Listed games are public.** Anyone can read a listed code and try to join. A game between friends is simply not listed:
  the code alone is enough.
- **A host and its guests can learn each other's address**, as in any peer-to-peer game: the relay tells it to both, so that they
  can connect directly. That holds for anyone who has the code, before joining the game, and a listed code is public. A game kept
  on the relay (`LobbyConfig::punching`) does not hide it: the relay still answers who asks. Guests do not learn each other's
  address from the relay, which introduces only the host and a guest.
- **A false lobby** can be listed with a made-up code. Joining it fails, and it counts towards its sender's limit.
- **A lapsed lobby's code can be listed by someone else** who read it on the list, under another name, until that entry ends.
  Listed with another key, it cannot be joined. The real listing comes back when the other one stops.

## Reporting
Open a private report from the repository's *Security* tab.
