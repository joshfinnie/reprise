# Reprise

A reprise brings back music you've already heard. Reprise keeps all of yours.

It's a small server you run yourself. Every few minutes it asks Spotify what you've played and saves each play to a SQLite file on your machine, so your listening history stays yours even if Spotify or Last.fm changes the rules. It shows your top artists, albums, and tracks for the week, month, year, or all time.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/dashboard-dark.webp">
  <img alt="The Reprise dashboard: 583 plays in the last 30 days, a bar chart of plays per day, and ranked lists of top artists, albums, and tracks with cover art." src="docs/images/dashboard-light.webp">
</picture>

Reprise also:

- imports your full history from Spotify's data exports and from Last.fm CSV exports
- accepts plays from other players (Navidrome, Jellyfin, Pano Scrobbler, Web Scrobbler, and anything else that speaks the ListenBrainz or Last.fm scrobbling APIs)
- lets you add plays by hand for records, radio, and shows, with search
- shows what's playing right now
- stores each play once, even when the same listen arrives from Spotify, an export, and a scrobbler

There's no hosted version. Each person or household runs their own copy.

## Before you start

You'll need:

- **A computer that stays on.** A home server, a NAS, a Raspberry Pi, or a small VPS. Reprise only sees your last 50 Spotify plays at a time, so if it's off for long stretches it can miss some (an export fills the gap later).
- **Docker**, or Go 1.26 to build from source.
- **Spotify Premium** on the account that creates the Spotify app.
- **Your own Spotify developer app.** It's free and takes about five minutes. Since nobody hosts Reprise centrally, every install brings its own app, and that app works for you plus up to five people you invite. [docs/spotify-app.md](docs/spotify-app.md) walks through it.

## Quick start

These steps run Reprise with Docker Compose on the machine you're sitting at. To reach it from your phone or other computers afterwards, see [Reaching Reprise from other devices](docs/deploy.md#reaching-reprise-from-other-devices).

1. Create a Spotify app with the redirect URI `http://127.0.0.1:8080/auth/callback`, following [docs/spotify-app.md](docs/spotify-app.md). Keep its client ID and client secret handy.
2. Make a folder for Reprise and download the two files it needs:
   ```sh
   mkdir reprise && cd reprise
   curl -fsSLO https://raw.githubusercontent.com/joshfinnie/reprise/main/compose.yaml
   curl -fsSL -o .env https://raw.githubusercontent.com/joshfinnie/reprise/main/.env.example
   ```
3. Open `.env` and paste in your client ID and client secret.
4. Start it:
   ```sh
   docker compose up -d
   ```
5. Go to <http://127.0.0.1:8080> and choose **Connect Spotify**. Your recent plays show up right away.
6. Optional: request your Spotify data export and upload it under **Settings** to fill in your past years. See [docs/importing.md](docs/importing.md).

## Documentation

- [Create your Spotify app](docs/spotify-app.md)
- [Install and run Reprise](docs/deploy.md): Docker, a plain binary with systemd, HTTPS and reverse proxies, backups, upgrades
- [Configuration](docs/configuration.md): every setting
- [Import your history](docs/importing.md): Spotify and Last.fm exports
- [Scrobble from other players](docs/scrobbling.md)
- [Troubleshooting](docs/troubleshooting.md): what each error message means
- [Your data and Spotify's terms](docs/spotify-terms.md)

## Development

```sh
make dev    # run the server, rebuilding on every change (uses air)
make test   # go test -race ./...
make lint   # gofmt check and go vet
make build  # builds ./reprise
make post   # prints your top 5 artists of the past week to share; PERIOD=, LIMIT=, ACCOUNT= override
```

The web tests run sign-in, syncing, search, and the dashboard against a fake Spotify server, so you don't need Spotify credentials to work on Reprise. [docs/releasing.md](docs/releasing.md) covers publishing a new version.

## License

MIT
