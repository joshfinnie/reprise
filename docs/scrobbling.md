# Scrobble from other players

Reprise speaks two scrobbling protocols, so players that can send plays to ListenBrainz or to a custom Last.fm-style server can send them to Reprise instead. Plays from players show up alongside Spotify's, and when a player reports a song starting, it shows as **Now** at the top of Recently played.

Everything you need is on the **Settings** page under **Scrobble from other players**: the two server addresses, your username, and your token. The token works like a password for scrobbling. If it leaks, choose **Create a new token** and update each player.

Players have to reach your Reprise server over the network, so it needs an address they can get to. Your phone, for example, can't use `127.0.0.1`. See [deploy.md](deploy.md#reaching-reprise-from-other-devices).

## ListenBrainz-compatible players

| Setting | Value |
| --- | --- |
| Server or API URL | `<your Reprise address>/apis/listenbrainz` |
| Token | your Reprise token |

Some players want the API version on the end. If yours doesn't connect, try `<your Reprise address>/apis/listenbrainz/1/`.

Reprise supports `validate-token` and `submit-listens` with all three listen types (`single`, `import`, and `playing_now`), up to 1,000 listens per request.

## Last.fm-compatible players

| Setting | Value |
| --- | --- |
| API URL | `<your Reprise address>/apis/audioscrobbler/2.0/` |
| Username | your Reprise username |
| Password | your Reprise token |

Reprise supports `auth.getMobileSession`, `track.scrobble` (up to 50 plays per request), and `track.updateNowPlaying`. It doesn't check request signatures, because players that let you change the server ship with a shared secret that's public anyway.

## Specific players

Menus change between versions, so treat these as directions rather than exact labels.

**Navidrome.** In Navidrome's configuration, set `ListenBrainz.BaseURL` to `<your Reprise address>/apis/listenbrainz/1/` and restart it. Each Navidrome user then opens their personal settings, turns on ListenBrainz scrobbling, and enters their own Reprise token.

**Jellyfin.** Install the ListenBrainz plugin from Jellyfin's plugin catalog. If your version has a field for the API URL, set it to `<your Reprise address>/apis/listenbrainz/1/`, then add your Reprise token for your Jellyfin user.

**Pano Scrobbler** (Android). Add an account, choose the custom ListenBrainz option, and enter the ListenBrainz URL and your token. If you'd rather use the Last.fm protocol, choose the GNU FM option and enter the Last.fm API URL, your username, and your token as the password.

**Web Scrobbler** (browser extension). In its account settings, set up ListenBrainz with a custom API URL pointing at Reprise, and paste your token.

**Anything else.** If a player lets you change the ListenBrainz server or the Last.fm API URL, it should work. If it only talks to the real ListenBrainz or Last.fm, it can't send plays to Reprise.

## Duplicates

Reprise stores each listen once, even when it arrives several ways. If a player scrobbles a song that Reprise also picked up from Spotify, or one that's in an export you import later, it's kept once.
