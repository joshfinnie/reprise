# Import your history

Spotify's API only ever shows your last 50 plays, so Reprise can't reach back on its own. Everything before you connected has to come from an export: either Spotify's own copy of your data, or a CSV of your Last.fm scrobbles.

Imports never create duplicates. Plays that are already stored, whether they came from Spotify, another export, or a scrobbler, are skipped, so it's safe to import overlapping files or the same file twice.

## Spotify

Go to your [Spotify privacy settings](https://www.spotify.com/account/privacy/), scroll to **Download your data**, tick what you want, and request it. Spotify emails a confirmation link, then another email when the files are ready. There are two kinds, and you can request both at once:

| | Account data | Extended streaming history |
| --- | --- | --- |
| How far back | The last year | Your whole account |
| Arrives in | Up to 5 days, often sooner | Up to 30 days |
| Files inside | `StreamingHistory_music_*.json` | `Streaming_History_Audio_*.json` |
| Timestamps | To the minute | To the second |
| Album names and Spotify links | No | Yes |

Extended streaming history is the better import. Account data is worth requesting too if you don't want to wait a month.

Either way, Reprise skips:

- plays shorter than 30 seconds (Last.fm's rule for what counts as a listen)
- podcasts, audiobooks, and videos
- anything played in a private session

Imported plays have no cover art, because the exports don't include it. Plays Reprise picks up from Spotify afterwards do.

## Last.fm

If you scrobbled to Last.fm, a CSV of your scrobbles from either of these tools imports directly:

- [lastfm.ghan.nl](https://lastfm.ghan.nl/export/)
- [lastfm-to-csv](https://benjaminbenben.com/lastfm-to-csv/)

Both read your history through Last.fm's API, so whether they still work depends on Last.fm. If you already have a CSV from either one, it'll import.

## Another Reprise server

**Settings → Download your plays** gives you a CSV of everything in your account, in the same layout as lastfm.ghan.nl. Upload it to any Reprise server to move your history over.

## Uploading

Open **Settings** and use **Import your history**. Upload the Spotify zip as it arrived; there's no need to unzip it. You can pick several files at once, and the total can be up to 1 GB. When it's done, Reprise says how many plays it read, how many were new, and how many it skipped.

## From the command line

For very large exports, or to import for someone else on your server, use `reprise import`. First find the account's username:

```sh
reprise users
```

Then pass the username and any number of files:

```sh
reprise import -user yourname my_spotify_data.zip scrobbles.csv
```

With Docker, mount the folder holding your exports into a one-off container, which shares Reprise's data volume:

```sh
docker compose run --rm -v "$PWD/exports:/exports:ro" reprise import -user yourname /exports/my_spotify_data.zip
```

The person has to have signed in to Reprise once before you can import into their account.
