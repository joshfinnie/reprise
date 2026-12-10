# Create your Spotify app

Reprise talks to Spotify through an app that you register on Spotify's developer site. Every Reprise install needs its own, because nobody hosts a shared one. It's free.

Spotify labels new apps as the **Personal** tier. That tier has two limits worth knowing before you start:

- **The account that creates the app needs Spotify Premium.** Without it, every request fails with a 403 and Reprise tells you so.
- **The app works for its owner plus up to five other people**, and only after you add each of them by email. If you're setting up Reprise for a household, use the account of whoever will run the server.

## 1. Create the app

1. Sign in at the [Spotify developer dashboard](https://developer.spotify.com/dashboard) with your normal Spotify account. Accept the developer terms if it asks.
2. Choose **Create app** and fill in the form:
   - **App name:** anything, but leave out the word "Spotify"; Spotify's branding rules don't allow it. "Reprise" or "Our listening history" works.
   - **App description:** anything, such as "Self-hosted listening history".
   - **Redirect URIs:** the address of your Reprise server followed by `/auth/callback`. See the next section for which address to use, then choose **Add**.
   - **Which API/SDKs are you planning to use?** Tick **Web API**.
3. Accept the terms and save.

## 2. Choose the redirect URI

After you approve Reprise on Spotify's site, Spotify sends you back to this address. It must match Reprise's `REPRISE_BASE_URL` setting plus `/auth/callback`, character for character.

Spotify has two rules about it:

- **Plain `http` only works for the loopback address `127.0.0.1`.** Spotify rejects `http://localhost`, and it rejects `http://` on any other host, including addresses on your home network like `http://192.168.1.20:8080`.
- **Everything else needs `https`.**

| How you'll open Reprise | Redirect URI | `REPRISE_BASE_URL` |
| --- | --- | --- |
| On the same computer that runs it | `http://127.0.0.1:8080/auth/callback` | leave unset (that's the default) |
| Through a domain with HTTPS | `https://reprise.example.com/auth/callback` | `https://reprise.example.com` |
| Through Tailscale | `https://server.your-tailnet.ts.net/auth/callback` | `https://server.your-tailnet.ts.net` |

The quick start uses the first row. To use Reprise from your phone or another computer, you'll want one of the HTTPS options; [deploy.md](deploy.md#reaching-reprise-from-other-devices) explains each one. You can add more than one redirect URI to the app, so it's fine to keep the `127.0.0.1` one while you set up HTTPS.

## 3. Copy the client ID and secret

Open your app and go to **Settings**. Copy the **Client ID**, then choose **View client secret** and copy that too. Put both in Reprise's `.env` file:

```sh
SPOTIFY_CLIENT_ID=your-client-id
SPOTIFY_CLIENT_SECRET=your-client-secret
```

Treat the secret like a password. Don't commit it or paste it anywhere public. If it leaks, choose **Rotate client secret** on the same page and update `.env`.

## 4. Add the other people who'll use it

Skip this if Reprise is just for you.

In the app's settings, open **User Management** and add each person's name and the **email address of their Spotify account**. That's the email they sign in to Spotify with, which isn't always the one they use day to day. Up to five people fit on the Personal tier.

Someone who isn't on the list can still reach the sign-in page, but Spotify refuses them, and Reprise shows a message explaining that the server's owner needs to add them.

To limit who can sign in to Reprise itself, regardless of your Spotify app's list, set `REPRISE_ALLOWED_USERS` to a comma-separated list of Spotify user IDs. See [configuration.md](configuration.md).

## What Reprise asks Spotify for

When someone connects, Spotify shows them what Reprise can access. By default that's one permission, `user-read-recently-played`, plus their Spotify user ID and display name.

If a listener turns on **Show what I'm playing on Spotify** in Settings, Spotify asks them for one more permission, `user-read-currently-playing`. Nobody else is asked for it.

## Request limits

Spotify limits how many requests each app can make, and the limit is shared by everyone using your app. Reprise asks for recent plays every 15 minutes per person by default, which is well within it.

If Spotify says the limit is used up, Reprise stops calling Spotify for everyone until the time Spotify gives, and the dashboard says when syncing will resume. If you run other apps on the same developer account, they share the limit too.
