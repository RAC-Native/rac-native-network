# Putting a network online

For a Debian or Raspberry Pi OS machine with Docker, Caddy and ufw, and the name `rac.example.org`.

1. **DNS**: an `A` record for the name, straight to your public address. On Cloudflare, "DNS only": its proxy does not carry
   the relay's UDP. Do this first. Caddy asks for the certificate as soon as it knows the name, and fails without it.
2. **Router**: forward TCP 80 and 443, and UDP 47110, to the machine.
3. **The service**: in the repository's folder, `cp .env.example .env`, set `RNN_HOST=rac.example.org`, then
   `docker compose up -d --build --wait`. A Raspberry Pi 5 builds both images itself.
4. **Firewall**: `sudo ufw allow 47110/udp comment 'RAC relay'`. The directory's own port stays on 127.0.0.1.
5. **Shut the containers in**: they only ever answer, so let them do nothing else. One that was broken into then reaches neither
   your home network nor this machine's other services:
   ```
   sudo cp deploy/firewall.nft /etc/rac-network.nft
   sudo cp deploy/rac-network-firewall.service /etc/systemd/system/
   sudo systemctl enable --now rac-network-firewall
   ```
6. **HTTPS**: add [the site](Caddyfile.example) to `/etc/caddy/Caddyfile`, then
   `sudo caddy validate --config /etc/caddy/Caddyfile && sudo systemctl reload caddy`.
7. **Check** from outside your network, such as a phone's hotspot: `https://rac.example.org/v1/info` answers, and two players
   meet through the list. From inside, the router may show the relay local addresses, so a test there proves less.

**Update**: `git pull && docker compose up -d --build`. Listed games come back by themselves within a heartbeat.

**Take it down**: `docker compose down`, then remove the site from Caddy and the rule from ufw
(`sudo ufw delete allow 47110/udp`), and `sudo systemctl disable --now rac-network-firewall`.

`relay/Dockerfile` names the rac-engine commit the relay is built from. Move it forward when the engine's relay changes.
