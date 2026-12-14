# Configuration

Reprise reads its settings from environment variables. It also loads a `.env` file from the directory it runs in, but a variable that's already set in the environment wins over the same one in `.env`. Copy [`.env.example`](../.env.example) to get started.

| Variable | Default | What it does |
| --- | --- | --- |
| `SPOTIFY_CLIENT_ID` | required | Your Spotify app's client ID. See [spotify-app.md](spotify-app.md). |
| `SPOTIFY_CLIENT_SECRET` | required | Your Spotify app's client secret. |
| `REPRISE_BASE_URL` | `http://127.0.0.1:8080` | The address people type to reach Reprise. Spotify's redirect URI is this plus `/auth/callback`, and cookies are marked secure when it starts with `https`. |
| `REPRISE_ADDR` | `127.0.0.1:8080` | The address and port to listen on. Use `0.0.0.0:8080` to accept connections from other machines (the Docker image already does). |
| `REPRISE_DB` | `reprise.db` | Path to the SQLite database. It's created on first start, readable only by its owner. |
| `REPRISE_POLL_INTERVAL` | `15m` | How often to ask Spotify for each person's recent plays. Allowed: `5m` to `90m`. |
| `REPRISE_NOW_PLAYING_INTERVAL` | `1m` | How often to check what's playing, for people who turned on **Show what I'm playing on Spotify**. Allowed: `30s` to `10m`. |
| `REPRISE_ALLOWED_USERS` | empty | Spotify user IDs allowed to sign in, separated by commas. Empty means anyone your Spotify app accepts. |
| `REPRISE_DEBUG` | empty | Set to any value to log every request. |

Durations are written like `90s`, `15m`, or `1h30m`.

## Choosing the poll interval

Spotify only returns each person's last 50 plays. Fifty songs usually cover a few hours, so the 15-minute default has plenty of room, and every poll counts against your Spotify app's shared request limit. Shorter intervals make new plays appear sooner and spend more of the limit. Past about 90 minutes, a long listening session could push plays out of the 50 before Reprise sees them, which is why the setting stops there.

The now-playing check runs separately and only for people who turned it on. If nobody has, it makes no requests at all.

## Restricting sign-in

Your Spotify app already limits who can sign in to the owner plus the people you added under User Management. `REPRISE_ALLOWED_USERS` adds a second list that Reprise checks itself, which is useful if your Spotify app also serves something else.

Use Spotify user IDs, not display names or emails. Each person's ID is the last part of their Spotify profile link (`https://open.spotify.com/user/<id>`), and `reprise users` lists the IDs of everyone who has signed in.

## Commands

The same binary has a few commands besides `serve`. They use the same settings, so run them where Reprise's `.env` or environment is available.

| Command | What it does |
| --- | --- |
| `reprise serve` | Runs the web server and the Spotify sync. |
| `reprise users` | Lists the accounts on this server. |
| `reprise import -user NAME FILE...` | Imports Spotify or Last.fm exports into an account. See [importing.md](importing.md). |
| `reprise backup FILE` | Copies the database to `FILE`, or to standard output with `-`. Safe while the server runs. See [deploy.md](deploy.md#backups). |
| `reprise post [-user NAME] [-period 7day] [-limit 5]` | Prints your top artists as one line to share, like `♫ My Top 5 played artists in the past week: A (19), B (14), C (9), D (5), & E (4). Via #Reprise ♫`. Periods are rolling windows ending now: `7day`, `1month`, `3month`, `6month`, `12month`, or `overall`. `-user` can be left out when the server has one account. |
| `reprise version` | Prints the version. |

With Docker, run them inside the container, for example `docker compose exec reprise reprise users`.
