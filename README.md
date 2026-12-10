# Reprise

A reprise brings back music you've already heard. Reprise keeps all of yours: a self-hosted place for your Spotify listening history. It checks Spotify every few minutes, stores each play in a SQLite file you control, and shows your top artists, albums, and tracks over time.

It also:

- imports your full history from Spotify's "Extended streaming history" export and from Last.fm CSV exports
- accepts plays from other players over the ListenBrainz and Last.fm (Audioscrobbler 2.0) APIs, so Navidrome, Jellyfin, Pano Scrobbler, Web Scrobbler, and similar tools can scrobble here too
- skips duplicates, so the same play arriving from Spotify, an export, and Last.fm is stored once

It runs as a single static binary with no external services.

## How it works

Spotify's Web API only returns your last 50 plays. Reprise polls that endpoint (every 15 minutes by default) and keeps everything it sees. Your past listening has to come from an export, which you upload once.

Plays are stored by the time they *started*, the same convention Last.fm and ListenBrainz use. Spotify reports when a track ended, so Reprise subtracts the track length. That lets a play from Spotify and the same play from an old Last.fm export line up and be stored once.

## Setup

### 1. Create a Spotify app

1. Go to the [Spotify developer dashboard](https://developer.spotify.com/dashboard) and create an app. Select "Web API" when asked which APIs you'll use. Don't put "Spotify" in the app name; Spotify's branding rules don't allow it.
2. Add a redirect URI of `<your base URL>/auth/callback`. For a local install that is `http://127.0.0.1:8080/auth/callback`. Spotify accepts plain `http` only for loopback addresses like `127.0.0.1`, not for `localhost` or other hosts. Anything public needs `https`.
3. New apps are on Spotify's **Personal** tier. It works for you, the app owner, plus up to five other people you add under **User Management** using the email address of their Spotify account. The app owner needs Spotify Premium, or every request fails.
4. Copy `.env.example` to `.env` and fill in the client ID and client secret. `.env` is ignored by git.

### 2. Run it

With Docker, which reads `.env` automatically:

```sh
docker compose up -d
```

Or from source (Go 1.26 or newer). The binary reads `.env` from the current directory:

```sh
make run    # same as: go run ./cmd/reprise serve
```

Open <http://127.0.0.1:8080> and choose **Connect Spotify**. The first sync runs right after you sign in.

### Configuration

| Variable | Default | Purpose |
| --- | --- | --- |
| `SPOTIFY_CLIENT_ID` | required | From your Spotify app |
| `SPOTIFY_CLIENT_SECRET` | required | From your Spotify app |
| `REPRISE_BASE_URL` | `http://127.0.0.1:8080` | The public URL people use to reach the server. The Spotify redirect URI is built from it, and cookies are marked `Secure` when it starts with `https`. |
| `REPRISE_ADDR` | `127.0.0.1:8080` | Address to listen on (`0.0.0.0:8080` in Docker) |
| `REPRISE_DB` | `reprise.db` | SQLite database path (`/data/reprise.db` in Docker) |
| `REPRISE_POLL_INTERVAL` | `15m` | How often to ask Spotify for new plays, from `5m` to `90m`. Longer saves quota; shorter shows plays sooner. Above about 90 minutes, plays can fall out of Spotify's 50-track window. |
| `REPRISE_NOW_PLAYING_INTERVAL` | `1m` | How often to check Spotify for listeners who turned on now playing, from `30s` to `10m` |
| `REPRISE_ALLOWED_USERS` | empty | Comma-separated Spotify user IDs allowed to sign in. Empty means anyone your Spotify app's User Management list allows. |
| `REPRISE_DEBUG` | empty | Set to anything to log every request |

To put it on the internet, run it behind a reverse proxy that terminates TLS (Caddy, nginx, Traefik) and set `REPRISE_BASE_URL` to the `https://` address.

## Importing your history

On the **Settings** page, upload any of these. Zip files can be uploaded unopened.

- **Spotify Extended streaming history.** Request it from [your Spotify privacy settings](https://www.spotify.com/account/privacy/). It takes a few days and covers your whole account history. Plays under 30 seconds, podcasts, and private-session plays are skipped.
- **Spotify Account data.** The faster export with only the last year (`StreamingHistory_music_*.json`). It has minute-level timestamps and no album names.
- **Last.fm.** A CSV from [lastfm.ghan.nl](https://lastfm.ghan.nl/export/) or [lastfm-to-csv](https://benjaminbenben.com/lastfm-to-csv/).

For large exports you can use the command line instead:

```sh
reprise users                                   # find your username
reprise import -user yourname my_spotify_data.zip scrobbles.csv
```

Importing overlapping files is safe. Plays that are already stored are skipped.

## Adding plays by hand

For music you heard away from Spotify (a record, the radio, a show), use **Add a play**. Search finds songs you've already played, then Spotify's catalog, and fills in the artist, track, album, and cover art. You can also type the details yourself. Plays can be dated any time in the past.

Spotify searches count against the same request quota as syncing, so results are cached for a few minutes and searches wait until you stop typing.

## Now playing

When a player that scrobbles here reports a song starting (ListenBrainz `playing_now` or Last.fm `track.updateNowPlaying`), it shows at the top of Recently played until the song ends. The dashboard refreshes that line every 30 seconds.

Each listener can also turn on **Show what I'm playing on Spotify** in Settings. Spotify then asks them to allow one more permission (`user-read-currently-playing`), and Reprise checks Spotify for them every minute. Those checks count against your developer account's shared Spotify quota, so it is off until someone turns it on, and it makes no requests for anyone who hasn't.

## Scrobbling from other players

The Settings page lists your endpoints and token.

**ListenBrainz-compatible clients:** set the server URL to `<base URL>/apis/listenbrainz` and the token to your Reprise token. Supported: `validate-token` and `submit-listens` (`single`, `import`, and `playing_now`).

**Last.fm-compatible clients:** set the API URL to `<base URL>/apis/audioscrobbler/2.0/`, use your Reprise username, and use your token as the password. Supported: `auth.getMobileSession`, `track.scrobble` (batches of up to 50), and `track.updateNowPlaying`. Request signatures are not checked, since clients that support custom servers ship with a public shared secret.

## Spotify limits and errors

Spotify's request quota is shared by every app on your developer account. When Spotify reports the quota is used up, Reprise stops calling Spotify for every user until the time Spotify gives, and the dashboard says when syncing resumes. Short rate limits are retried up to three times. If Spotify refuses a request with a 403, the dashboard explains the usual causes: an account missing from User Management, an app owner without Premium, or a missing permission.

## Your data and Spotify's terms

- Settings has **Download your plays**, a CSV of every play that any Reprise server can import, and **Delete my account**, which removes your plays, tokens, and sign-in.
- If someone removes the app at [spotify.com/account/apps](https://www.spotify.com/account/apps/), Reprise notices on its next sync, stops syncing, shows a notice with the deletion date, and deletes that account four days later unless they reconnect. Spotify's Developer Terms require deletion within five days.
- Pages that show Spotify data carry the Spotify logo, and names link back to Spotify, as the [Spotify design guidelines](https://developer.spotify.com/personal/documentation/design) require.
- The database file is created readable only by its owner, since it holds Spotify tokens.

Spotify's [Developer Terms](https://developer.spotify.com/personal/documentation/terms) limit how long apps may store content from the Spotify API. Read them and decide whether running Reprise against the API fits your use. Plays you import from your own Spotify data export or from Last.fm don't come through the API.

## Backups

Everything lives in one SQLite file. To copy it safely while the server runs:

```sh
sqlite3 reprise.db ".backup backup.db"
```

## Development

```sh
make dev    # runs the server and rebuilds it when Go files, templates, or static files change
make test   # go test -race ./...
make lint   # gofmt check and go vet
make build  # builds ./reprise
```

The web tests run the full sign-in, poll, and dashboard flow against a fake Spotify server, so no Spotify credentials are needed.

## License

MIT
