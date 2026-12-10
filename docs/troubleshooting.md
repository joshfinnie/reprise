# Troubleshooting

Find the message you're seeing. Most problems come from the Spotify app settings, so [spotify-app.md](spotify-app.md) is a good second stop.

## Reprise won't start

**`SPOTIFY_CLIENT_ID and SPOTIFY_CLIENT_SECRET are required`.** Reprise couldn't find them. Check that `.env` is in the folder you run Reprise from (with Docker, next to `compose.yaml`) and that the names are spelled exactly like that.

**`REPRISE_BASE_URL must be an absolute http(s) URL`.** It needs the scheme and host, like `https://reprise.example.com`.

**`REPRISE_POLL_INTERVAL must be between 5m and 90m`** or **`REPRISE_NOW_PLAYING_INTERVAL must be between 30s and 10m`.** Use a duration in range, written like `15m` or `45s`.

**`bind: address already in use`.** Something else is using port 8080. Stop it, or set `REPRISE_ADDR` to another port (with Docker, change the first number in `127.0.0.1:8080:8080` instead).

## Signing in

**Spotify's page says `INVALID_CLIENT: Invalid redirect URI`.** The redirect URI in your Spotify app doesn't match the one Reprise sent. It must be exactly `REPRISE_BASE_URL` plus `/auth/callback`: same scheme, host, and port, and no trailing slash. Remember that Spotify only accepts `http` for `127.0.0.1`.

**Spotify's page says `INVALID_CLIENT: Invalid client`.** The client ID in `.env` is wrong or belongs to a deleted app.

**Sign-in expired.** Reprise couldn't match the sign-in that came back from Spotify with one it started. The usual causes:

- You opened Reprise at one address, but `REPRISE_BASE_URL` points to another, so Spotify sent you back somewhere your browser had no sign-in in progress. Open Reprise at exactly the `REPRISE_BASE_URL` address. (Reprise sends `localhost` to `127.0.0.1` for you.)
- More than ten minutes passed on Spotify's page.
- Your browser blocks cookies for the site.

**Spotify sign-in failed: Spotify refused access for this account.** Spotify blocked the account. Either it isn't the Spotify app's owner and isn't listed under **User Management**, or the app owner doesn't have Spotify Premium. The email in User Management has to be the one the person signs in to Spotify with.

**Spotify sign-in failed: Spotify did not accept the sign-in.** Reprise couldn't trade Spotify's sign-in code for access. Check the redirect URI, then check that the client secret in `.env` is current. If you rotated it in the Spotify dashboard, update `.env` and restart.

**Spotify rejected this server's app credentials.** The client ID or secret is wrong.

**This server is private.** `REPRISE_ALLOWED_USERS` is set and this Spotify account isn't in it.

**Spotify sign-in was cancelled.** Someone chose Cancel on Spotify's page. Start again from the home page.

## The dashboard

**Spotify syncing is paused until (a time) because this app reached Spotify's request limit.** Your Spotify app used up its request quota. Reprise stops calling Spotify for everyone until the time shown, then picks up again by itself. If it happens often, raise `REPRISE_POLL_INTERVAL`, and check whether other apps on the same developer account are making requests.

**The last Spotify sync failed. Spotify refused access.** The same causes as the sign-in refusal above: the account was removed from User Management, or the app owner's Premium lapsed.

**The last Spotify sync failed. Spotify rejected the sign-in token.** Sign out and sign in again.

**The last Spotify sync failed. Spotify had a server problem** or **Could not reach Spotify.** A temporary problem on Spotify's side or with the server's internet connection. Reprise tries again at the next sync.

**Spotify access was removed.** This person removed Reprise from [their Spotify apps](https://www.spotify.com/account/apps/). Spotify's terms say their data must be deleted, so Reprise deletes the account on the date shown, four days after it noticed. To keep it, choose **Reconnect Spotify** before then, or download the plays first.

**Times are hours off.** Reprise uses your browser's time zone until you pick one under **Settings → Time zone**. If you picked the wrong one, pick again there.

**Some plays are missing.** Reprise only sees the last 50 plays at each sync. If the server was off while you played more than 50 songs, the ones in between were never visible to it. Request a Spotify export and import it to fill the gap; plays that are already stored won't be duplicated.

**Recent plays show up late.** Spotify only lists a song after it finishes, and Reprise checks every 15 minutes by default, so a play can take up to that long to appear. Turning on **Show what I'm playing on Spotify** in Settings shows the current song within a minute.

## Importing

**(file) is not a Spotify streaming history file or a Last.fm CSV export.** Reprise didn't recognize the file. Upload the zip from Spotify as it arrived, or a CSV from one of the tools in [importing.md](importing.md).

**The upload could not be read. Files must total less than 1 GB.** Split the upload, or use `reprise import` from the command line, which has no size limit.

**Added 0 plays.** Everything in the file was already stored, or was skipped as too short, private, or not music. The message shows how many plays were read and skipped.

## Players

**A player can't connect.** Check that the player can actually reach your Reprise address from where it runs (a phone can't use `127.0.0.1`), that the URL matches [scrobbling.md](scrobbling.md), and that the token is current. Creating a new token in Settings stops the old one right away.

## Still stuck

Set `REPRISE_DEBUG=1`, restart, and reproduce the problem; the log shows every request and the response it got. Then [open an issue](https://github.com/joshfinnie/reprise/issues) with the log lines and the message you saw. Remove any tokens or secrets from the log first.
