# Install and run Reprise

Reprise is one program and one SQLite file. Run it with Docker Compose (easiest to keep updated) or as a plain binary under systemd. Both read their settings from environment variables or a `.env` file; [configuration.md](configuration.md) lists them all.

You'll need a Spotify app first. If you don't have one, follow [spotify-app.md](spotify-app.md) and come back.

## Docker Compose

The image is published at `ghcr.io/joshfinnie/reprise` for both Intel and ARM machines, so it runs on a Raspberry Pi or an ARM NAS as well as a regular server.

```sh
mkdir reprise && cd reprise
curl -fsSLO https://raw.githubusercontent.com/joshfinnie/reprise/main/compose.yaml
curl -fsSL -o .env https://raw.githubusercontent.com/joshfinnie/reprise/main/.env.example
```

Put your Spotify client ID and secret in `.env`, then:

```sh
docker compose up -d
```

Reprise is now at <http://127.0.0.1:8080>. A few things about the included `compose.yaml`:

- It reads every setting from `.env`, except the listen address and database path, which it fixes for the container. Don't set `REPRISE_ADDR` or `REPRISE_DB` in `.env` when using Docker.
- Your data lives in a Docker volume named `data`. Removing the container keeps it; `docker compose down -v` deletes it.
- The port is published on `127.0.0.1` only, so nothing else on your network can reach Reprise directly. That's deliberate: the next section covers the right ways to open it up.

To see what it's doing:

```sh
docker compose logs -f
```

Set `REPRISE_DEBUG=1` in `.env` and run `docker compose up -d` again to log every request.

## Reaching Reprise from other devices

Spotify only sends people back to an `http://` address if it's `127.0.0.1`. Anything else, including an address on your home network like `http://192.168.1.20:8080`, has to be `https://`. So to use Reprise from your phone or another computer, it needs an HTTPS address. Pick whichever of these fits.

Whichever you choose, finish with the same three steps:

1. Set `REPRISE_BASE_URL` in `.env` to the new address, with no trailing slash.
2. Add `<that address>/auth/callback` as a redirect URI in your Spotify app.
3. Run `docker compose up -d` (or restart the service), open the new address, and sign in there.

When the address starts with `https`, Reprise marks its cookies secure, so browsers only send them over HTTPS.

### Tailscale

If you already use [Tailscale](https://tailscale.com), this is the least work, and Reprise stays private to your own devices. Turn on MagicDNS and HTTPS certificates in the Tailscale admin console, then on the server run:

```sh
sudo tailscale serve --bg 8080
```

Tailscale prints an address like `https://server.your-tailnet.ts.net`. Use that as `REPRISE_BASE_URL`. Any device signed in to your tailnet can now use Reprise, and nothing else can.

### A domain and a reverse proxy

If you have a domain name and want Reprise on the internet (behind its Spotify sign-in), put a reverse proxy in front of it that handles HTTPS.

With [Caddy](https://caddyserver.com), which gets certificates by itself, the whole configuration is:

```
reprise.example.com {
	reverse_proxy 127.0.0.1:8080
}
```

With nginx and a certificate from Certbot:

```nginx
server {
    listen 443 ssl;
    server_name reprise.example.com;

    ssl_certificate     /etc/letsencrypt/live/reprise.example.com/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/reprise.example.com/privkey.pem;

    client_max_body_size 1g;

    location / {
        proxy_pass http://127.0.0.1:8080;
        proxy_set_header Host $host;
    }
}
```

`client_max_body_size` matters if you'll upload large Spotify exports through the web page; nginx rejects uploads over 1 MB by default. Reprise accepts up to 1 GB.

### An SSH tunnel, for occasional use

If you only check Reprise now and then from a laptop, you don't need HTTPS at all. Forward the port over SSH and keep the default `REPRISE_BASE_URL`:

```sh
ssh -L 8080:127.0.0.1:8080 you@your-server
```

Then open <http://127.0.0.1:8080> on the laptop. This doesn't help with phones.

## Without Docker

There are no prebuilt binaries yet, so build one with Go 1.26 or newer:

```sh
git clone https://github.com/joshfinnie/reprise.git
cd reprise
make build
sudo install -m 755 reprise /usr/local/bin/reprise
```

To try it out, put a `.env` file in the current directory and run `reprise serve`. It listens on `127.0.0.1:8080` and creates `reprise.db` next to you.

To keep it running, use systemd. Create a system user and a settings file that only root can read:

```sh
sudo useradd --system --home-dir /var/lib/reprise --shell /usr/sbin/nologin reprise
sudo install -m 600 /dev/null /etc/reprise.env
sudoedit /etc/reprise.env
```

Put your settings in it, at least:

```sh
SPOTIFY_CLIENT_ID=your-client-id
SPOTIFY_CLIENT_SECRET=your-client-secret
REPRISE_DB=/var/lib/reprise/reprise.db
```

Then save this as `/etc/systemd/system/reprise.service`:

```ini
[Unit]
Description=Reprise listening history
Wants=network-online.target
After=network-online.target

[Service]
User=reprise
EnvironmentFile=/etc/reprise.env
ExecStart=/usr/local/bin/reprise serve
StateDirectory=reprise
WorkingDirectory=/var/lib/reprise
Restart=on-failure

[Install]
WantedBy=multi-user.target
```

and start it:

```sh
sudo systemctl enable --now reprise
journalctl -u reprise -f
```

Run any other `reprise` command as the same user, so the files it creates stay readable by the service:

```sh
sudo -u reprise env REPRISE_DB=/var/lib/reprise/reprise.db reprise users
```

## Backups

Everything is in the one database file: plays, accounts, settings, and Spotify tokens. `reprise backup` makes a consistent copy while the server keeps running.

With Docker, this writes the copy into the current folder:

```sh
docker compose exec -T reprise reprise backup - > reprise-$(date +%F).db
```

Without Docker:

```sh
sudo -u reprise env REPRISE_DB=/var/lib/reprise/reprise.db reprise backup /var/lib/reprise/reprise-$(date +%F).db
```

Backups contain Spotify tokens, so store them somewhere private. Each listener can also download their own plays as a CSV from **Settings**, which any Reprise server can import.

To restore, stop Reprise and put the backup in place of `reprise.db`. With Docker, the volume is named after your folder (`reprise_data` for a folder called `reprise`):

```sh
docker compose down
docker run --rm -v reprise_data:/data -v "$PWD:/backup" alpine \
  sh -c 'cp /backup/reprise-2026-01-15.db /data/reprise.db && rm -f /data/reprise.db-wal /data/reprise.db-shm && chown 65532:65532 /data/reprise.db'
docker compose up -d
```

## Upgrading

Back up first, then:

```sh
docker compose pull
docker compose up -d
```

Reprise updates its database by itself when it starts. `docker compose exec reprise reprise version` shows the version you're running.

`compose.yaml` follows the `latest` tag. To choose when you upgrade, pin a version instead, like `ghcr.io/joshfinnie/reprise:1.2`, and change it when you're ready.

Without Docker, pull the repository, run `make build` again, install the new binary, and run `sudo systemctl restart reprise`.
