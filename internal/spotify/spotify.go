// Package spotify is a minimal client for the parts of the Spotify Web API
// Reprise needs: OAuth, the current user, recently played tracks, and search.
package spotify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/joshfinnie/reprise/internal/store"
)

const (
	accountsURL = "https://accounts.spotify.com"
	apiURL      = "https://api.spotify.com/v1"
	// ScopeRecentlyPlayed is the only permission Reprise needs by default.
	ScopeRecentlyPlayed = "user-read-recently-played"
	// ScopeCurrentlyPlaying is requested only when a listener turns on
	// showing what they're playing on Spotify.
	ScopeCurrentlyPlaying = "user-read-currently-playing"
)

// ErrRevoked means the refresh token no longer works and the user must
// sign in again.
var ErrRevoked = errors.New("Spotify access was revoked. Sign out and sign in again to reconnect.")

// ErrInvalidClient means Spotify rejected the app's client ID or secret.
var ErrInvalidClient = errors.New("Spotify rejected this server's app credentials. Check SPOTIFY_CLIENT_ID and SPOTIFY_CLIENT_SECRET.")

type Client struct {
	ClientID     string
	ClientSecret string
	RedirectURL  string
	HTTP         *http.Client
	AccountsBase string
	APIBase      string
}

func New(clientID, clientSecret, redirectURL string) *Client {
	return &Client{
		ClientID:     clientID,
		ClientSecret: clientSecret,
		RedirectURL:  redirectURL,
		HTTP:         &http.Client{Timeout: 20 * time.Second},
		AccountsBase: accountsURL,
		APIBase:      apiURL,
	}
}

// AuthCodeURL starts sign-in, asking for recently played tracks plus any
// extra scopes.
func (c *Client) AuthCodeURL(state string, extra ...string) string {
	q := url.Values{
		"client_id":     {c.ClientID},
		"response_type": {"code"},
		"redirect_uri":  {c.RedirectURL},
		"scope":         {strings.Join(append([]string{ScopeRecentlyPlayed}, extra...), " ")},
		"state":         {state},
	}
	return c.AccountsBase + "/authorize?" + q.Encode()
}

type tokenResponse struct {
	AccessToken      string `json:"access_token"`
	RefreshToken     string `json:"refresh_token"`
	ExpiresIn        int    `json:"expires_in"`
	Scope            string `json:"scope"`
	Error            string `json:"error"`
	ErrorDescription string `json:"error_description"`
}

func (c *Client) requestToken(ctx context.Context, form url.Values) (tokenResponse, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.AccountsBase+"/api/token", strings.NewReader(form.Encode()))
	if err != nil {
		return tokenResponse{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.SetBasicAuth(c.ClientID, c.ClientSecret)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return tokenResponse{}, err
	}
	defer resp.Body.Close()
	var tr tokenResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&tr); err != nil {
		return tokenResponse{}, fmt.Errorf("spotify token endpoint returned %s", resp.Status)
	}
	switch tr.Error {
	case "invalid_grant":
		return tokenResponse{}, ErrRevoked
	case "invalid_client":
		return tokenResponse{}, ErrInvalidClient
	}
	if resp.StatusCode != http.StatusOK || tr.AccessToken == "" {
		return tokenResponse{}, fmt.Errorf("spotify token endpoint: %s %s", tr.Error, tr.ErrorDescription)
	}
	return tr, nil
}

func (c *Client) Exchange(ctx context.Context, code string) (store.SpotifyToken, error) {
	tr, err := c.requestToken(ctx, url.Values{
		"grant_type":   {"authorization_code"},
		"code":         {code},
		"redirect_uri": {c.RedirectURL},
	})
	if err != nil {
		return store.SpotifyToken{}, err
	}
	return store.SpotifyToken{
		AccessToken:  tr.AccessToken,
		RefreshToken: tr.RefreshToken,
		ExpiresAt:    time.Now().Add(time.Duration(tr.ExpiresIn) * time.Second),
		Scope:        tr.Scope,
	}, nil
}

func (c *Client) Refresh(ctx context.Context, tok store.SpotifyToken) (store.SpotifyToken, error) {
	tr, err := c.requestToken(ctx, url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {tok.RefreshToken},
	})
	if err != nil {
		return store.SpotifyToken{}, err
	}
	next := store.SpotifyToken{
		AccessToken:  tr.AccessToken,
		RefreshToken: tr.RefreshToken,
		ExpiresAt:    time.Now().Add(time.Duration(tr.ExpiresIn) * time.Second),
		Scope:        tr.Scope,
	}
	if next.RefreshToken == "" {
		next.RefreshToken = tok.RefreshToken
	}
	if next.Scope == "" {
		next.Scope = tok.Scope
	}
	return next, nil
}

// APIError is a non-2xx response from the Web API.
type APIError struct {
	Status     int
	Message    string
	Reason     string
	RetryAfter time.Duration
}

func (e *APIError) Error() string {
	msg := fmt.Sprintf("spotify api: %d %s", e.Status, e.Message)
	if e.Reason != "" {
		msg += " (" + e.Reason + ")"
	}
	return msg
}

// QuotaExceeded reports whether the developer account's shared request quota
// is used up. Spotify asks clients to stop calling until RetryAfter passes.
func (e *APIError) QuotaExceeded() bool {
	return e.Status == http.StatusTooManyRequests && e.Reason == "QUOTA_EXCEEDED"
}

const (
	maxRateLimitRetries = 3
	maxInlineWait       = 30 * time.Second
)

func (c *Client) get(ctx context.Context, accessToken, path string, out any) error {
	for attempt := 0; ; attempt++ {
		err := c.getOnce(ctx, accessToken, path, out)
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.Status != http.StatusTooManyRequests || apiErr.QuotaExceeded() {
			return err
		}
		if attempt >= maxRateLimitRetries || apiErr.RetryAfter > maxInlineWait {
			return err
		}
		t := time.NewTimer(apiErr.RetryAfter)
		select {
		case <-ctx.Done():
			t.Stop()
			return ctx.Err()
		case <-t.C:
		}
	}
}

func (c *Client) getOnce(ctx context.Context, accessToken, path string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.APIBase+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNoContent {
		return nil
	}
	if resp.StatusCode == http.StatusOK {
		return json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(out)
	}

	apiErr := &APIError{Status: resp.StatusCode, Message: http.StatusText(resp.StatusCode)}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<10))
	var parsed struct {
		Error struct {
			Message string `json:"message"`
			Reason  string `json:"reason"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &parsed) == nil && parsed.Error.Message != "" {
		apiErr.Message, apiErr.Reason = parsed.Error.Message, parsed.Error.Reason
	} else if text := strings.TrimSpace(string(body)); text != "" {
		apiErr.Message = text
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		apiErr.RetryAfter = time.Second
		if secs, err := strconv.Atoi(strings.TrimSpace(resp.Header.Get("Retry-After"))); err == nil && secs >= 0 {
			apiErr.RetryAfter = time.Duration(secs) * time.Second
		}
	}
	return apiErr
}

// IsUnauthorized reports whether Spotify rejected the access token, which
// usually means it expired early and should be refreshed.
func IsUnauthorized(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.Status == http.StatusUnauthorized
}

// Describe turns an error from this package into a message for the listener.
func Describe(err error) string {
	var apiErr *APIError
	switch {
	case err == nil:
		return ""
	case errors.Is(err, ErrRevoked), errors.Is(err, ErrInvalidClient):
		return err.Error()
	case errors.As(err, &apiErr):
		switch {
		case apiErr.QuotaExceeded():
			return "Spotify's request quota for this app is used up, so syncing is paused until " +
				time.Now().Add(apiErr.RetryAfter).Format("Jan 2 at 3:04 PM MST") + "."
		case apiErr.Status == http.StatusTooManyRequests:
			return "Spotify is limiting requests right now. The next sync will retry."
		case apiErr.Status == http.StatusUnauthorized:
			return "Spotify rejected the sign-in token. Sign out and sign in again to reconnect."
		case apiErr.Status == http.StatusForbidden:
			return "Spotify refused access. The usual causes: this Spotify account is not the app owner " +
				"and is not listed under User Management in the Spotify developer dashboard, the app owner " +
				"does not have Spotify Premium, or the app is missing access to recently played tracks " +
				"(sign out and sign in again to grant it)."
		case apiErr.Status >= 500:
			return "Spotify had a server problem. The next sync will retry."
		}
		return "Spotify returned an unexpected error (" + strconv.Itoa(apiErr.Status) + "). The next sync will retry."
	}
	return "Could not reach Spotify. The next sync will retry."
}

type Profile struct {
	ID          string `json:"id"`
	DisplayName string `json:"display_name"`
}

func (c *Client) Me(ctx context.Context, accessToken string) (Profile, error) {
	var p Profile
	err := c.get(ctx, accessToken, "/me", &p)
	return p, err
}

type trackObject struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	DurationMs int64  `json:"duration_ms"`
	Artists    []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"artists"`
	Album struct {
		ID     string `json:"id"`
		Name   string `json:"name"`
		Images []struct {
			URL   string `json:"url"`
			Width int    `json:"width"`
		} `json:"images"`
	} `json:"album"`
}

// song converts a track to a store.Song, choosing the smallest cover at
// least 300px wide. It reports false for tracks with no artist.
func (t trackObject) song() (store.Song, bool) {
	if len(t.Artists) == 0 || t.Name == "" {
		return store.Song{}, false
	}
	image := ""
	for _, img := range t.Album.Images {
		if image == "" || img.Width >= 300 {
			image = img.URL
		}
	}
	return store.Song{
		Artist:          t.Artists[0].Name,
		Track:           t.Name,
		Album:           t.Album.Name,
		ImageURL:        image,
		DurationMs:      t.DurationMs,
		SpotifyID:       t.ID,
		ArtistSpotifyID: t.Artists[0].ID,
		AlbumSpotifyID:  t.Album.ID,
	}, true
}

type recentlyPlayed struct {
	Items []struct {
		PlayedAt time.Time   `json:"played_at"`
		Track    trackObject `json:"track"`
	} `json:"items"`
}

// RecentlyPlayed returns up to the last 50 plays. Spotify's played_at marks
// when playback finished, so the start is derived from the track length.
func (c *Client) RecentlyPlayed(ctx context.Context, accessToken string) ([]store.Play, error) {
	var rp recentlyPlayed
	if err := c.get(ctx, accessToken, "/me/player/recently-played?limit=50", &rp); err != nil {
		return nil, err
	}
	plays := make([]store.Play, 0, len(rp.Items))
	for _, it := range rp.Items {
		song, ok := it.Track.song()
		if !ok {
			continue
		}
		plays = append(plays, store.Play{
			Artist:          song.Artist,
			Track:           song.Track,
			Album:           song.Album,
			StartedAt:       it.PlayedAt.Add(-time.Duration(song.DurationMs) * time.Millisecond),
			DurationMs:      song.DurationMs,
			SpotifyID:       song.SpotifyID,
			ArtistSpotifyID: song.ArtistSpotifyID,
			AlbumSpotifyID:  song.AlbumSpotifyID,
			ImageURL:        song.ImageURL,
			Source:          store.SourceSpotify,
		})
	}
	return plays, nil
}

// SearchTracks returns Spotify's best track matches for a free-text query.
func (c *Client) SearchTracks(ctx context.Context, accessToken, query string, limit int) ([]store.Song, error) {
	var res struct {
		Tracks struct {
			Items []trackObject `json:"items"`
		} `json:"tracks"`
	}
	q := url.Values{"q": {query}, "type": {"track"}, "limit": {strconv.Itoa(limit)}}
	if err := c.get(ctx, accessToken, "/search?"+q.Encode(), &res); err != nil {
		return nil, err
	}
	songs := make([]store.Song, 0, len(res.Tracks.Items))
	for _, t := range res.Tracks.Items {
		if song, ok := t.song(); ok {
			songs = append(songs, song)
		}
	}
	return songs, nil
}

// nowPlayingGrace keeps a track showing a little past its end, so a short
// pause or a slow poll doesn't make it flicker out.
const nowPlayingGrace = 30 * time.Second

// CurrentlyPlaying returns the track playing on the user's Spotify account.
// It reports false when nothing is playing, playback is paused, or the item
// is not a music track.
func (c *Client) CurrentlyPlaying(ctx context.Context, accessToken string, now time.Time) (store.NowPlaying, bool, error) {
	var res struct {
		IsPlaying  bool        `json:"is_playing"`
		ProgressMs int64       `json:"progress_ms"`
		Type       string      `json:"currently_playing_type"`
		Item       trackObject `json:"item"`
	}
	if err := c.get(ctx, accessToken, "/me/player/currently-playing", &res); err != nil {
		return store.NowPlaying{}, false, err
	}
	song, ok := res.Item.song()
	if !ok || !res.IsPlaying || res.Type != "track" {
		return store.NowPlaying{}, false, nil
	}
	started := now.Add(-time.Duration(res.ProgressMs) * time.Millisecond)
	return store.NowPlaying{
		Song:      song,
		Source:    store.SourceSpotify,
		StartedAt: started,
		ExpiresAt: started.Add(time.Duration(song.DurationMs)*time.Millisecond + nowPlayingGrace),
	}, true, nil
}
