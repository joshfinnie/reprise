# Your data and Spotify's terms

Reprise exists so you keep your own listening history, so it's worth being clear about what it stores, where, and how that sits with Spotify's rules.

## What Reprise stores

For each person who connects:

- their Spotify user ID and display name
- Spotify's access and refresh tokens, so it can keep syncing
- every play: artist, track, album, when it started, how long it lasted, and Spotify IDs and cover art links when Spotify provided them
- the scrobble token for other players, and the time zone setting

All of it is in one SQLite file on the server. The file is created readable only by the account that runs Reprise, because it holds Spotify tokens. Nothing is sent anywhere except to Spotify, to ask for plays.

## Leaving

Everyone who signs in can, from **Settings**:

- **Download your plays** as a CSV that any Reprise server (or a spreadsheet) can read
- **Delete my account**, which removes their plays, tokens, and sign-in from the server immediately

If someone removes the app at [spotify.com/account/apps](https://www.spotify.com/account/apps/) instead, Reprise notices at its next sync, stops syncing, shows them a notice with a deletion date, and deletes the account four days later unless they reconnect. Spotify's Developer Terms require apps to delete a user's data within five days of losing access.

## Spotify's Developer Terms

Spotify's [Developer Terms](https://developer.spotify.com/personal/documentation/terms) limit how apps may store content they get from the Spotify Web API, and a database of everything you've played through the API is the kind of thing those limits are about. Reprise is built for personal use, by people keeping their own history on their own server, but it's your server and your Spotify app, so read the terms and decide for yourself whether running Reprise against the API fits.

Two things don't come through the API at all:

- **Your Spotify data export.** It's a copy of your own data that Spotify gives you.
- **Last.fm exports and plays from other players.**

So a Reprise server that only imports exports and receives scrobbles never stores API content in the first place.

## Spotify's design guidelines

Pages that show Spotify data carry the Spotify logo, and artist, album, and track names link back to Spotify, as Spotify's [design guidelines](https://developer.spotify.com/personal/documentation/design) require. If you change the templates, keep those in place.
