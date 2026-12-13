# Security

## What is protected
- **The directory is HTTPS only**, with a certificate from a public authority (through the proxy) or a pinned key.
- **The game traffic** goes over UDP, not through the directory. The engine encrypts it between the players (X25519 and
  XChaCha20-Poly1305, rac-engine's `docs/online.md` 9.10). The relay forwards sealed packets and cannot read them.
- **Only the host changes its lobby**: a random 256-bit token, kept as a hash and compared in constant time.
- **Nobody can list someone else's address**: a directly reachable host is listed at the address its request came from, and a
  code can only be one of the network's own relay. The list cannot be used to aim players at a third party.
- **`X-Forwarded-For` counts only from a trusted proxy.**
- **What players read** is short, printable, single-line text. No control or direction-changing characters.
- **Limits** per IPv4 address or IPv6 /64: requests, new lobbies, and lobbies at once, and clients on the relay. Also limits
  on the size of a request, the time it may take, and the lobbies in all.
- **The containers** hold one static binary, run as an ordinary user with no capabilities, on a read-only file system, with
  limits on memory and processes.

## What is not
- **The host's identity.** The engine's key exchange is anonymous (online.md 9.6), so whoever runs the relay could place
  themselves between two players. Use a relay you trust. A host key vouched for by the directory is the planned fix, and
  fits the API as a new field.
- **Listed games are public.** Anyone can read a listed code and try to join. A game between friends is simply not listed:
  the code alone is enough.
- **Players who connect directly learn each other's address**, as in any peer-to-peer game. The host can keep a game on the
  relay (`LobbyConfig::punching`).
- **A false lobby** can be listed with a made-up code. Joining it fails, and it counts towards its sender's limit.
- **A lapsed lobby's code can be listed by someone else** who read it on the list, under another name, until that entry ends.
  The code still leads to the real host's game, and its listing comes back when the other one stops.
- **The relay does not prove a sender's address** before it remembers it. It amplifies nothing, but a flood from many forged
  addresses can fill its table for as long as it lasts.

## Reporting
Open a private report from the repository's *Security* tab.
