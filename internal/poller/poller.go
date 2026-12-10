// Package poller periodically copies each user's recently played Spotify
// tracks into the store.
package poller

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/joshfinnie/reprise/internal/spotify"
	"github.com/joshfinnie/reprise/internal/store"
)

type Poller struct {
	Store    *store.Store
	Spotify  *spotify.Client
	Interval time.Duration
	// NowPlayingInterval is how often to ask Spotify what opted-in listeners
	// are playing.
	NowPlayingInterval time.Duration
	Log                *slog.Logger
	Now                func() time.Time
	trigger            chan struct{}

	mu           sync.Mutex
	blockedUntil time.Time
}

func New(s *store.Store, sp *spotify.Client, interval time.Duration, log *slog.Logger) *Poller {
	return &Poller{Store: s, Spotify: sp, Interval: interval, NowPlayingInterval: time.Minute, Log: log, Now: time.Now, trigger: make(chan struct{}, 1)}
}

// Trigger asks the poller to run soon, for example right after a new user
// connects their account.
func (p *Poller) Trigger() {
	select {
	case p.trigger <- struct{}{}:
	default:
	}
}

// BlockedUntil reports when Spotify will accept requests again after a quota
// or rate limit response. It is the zero time when polling is not paused.
func (p *Poller) BlockedUntil() time.Time {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.Now().Before(p.blockedUntil) {
		return time.Time{}
	}
	return p.blockedUntil
}

func (p *Poller) block(d time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if until := p.Now().Add(d); until.After(p.blockedUntil) {
		p.blockedUntil = until
	}
}

func (p *Poller) Run(ctx context.Context) {
	ticker := time.NewTicker(p.Interval)
	defer ticker.Stop()
	p.PollAll(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-p.trigger:
		}
		p.PollAll(ctx)
	}
}

// RunNowPlaying keeps the now-playing track current for listeners who turned
// it on. It makes no Spotify requests when nobody has.
func (p *Poller) RunNowPlaying(ctx context.Context) {
	ticker := time.NewTicker(p.NowPlayingInterval)
	defer ticker.Stop()
	for {
		p.PollNowPlaying(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// PollNowPlaying asks Spotify once what each opted-in listener is playing.
func (p *Poller) PollNowPlaying(ctx context.Context) {
	if !p.BlockedUntil().IsZero() {
		return
	}
	accounts, err := p.Store.SpotifyAccounts(ctx)
	if err != nil {
		p.Log.Error("list spotify accounts", "err", err)
		return
	}
	for _, acct := range accounts {
		if ctx.Err() != nil || !p.BlockedUntil().IsZero() {
			return
		}
		if !acct.NowPlaying || !acct.Token.HasScope(spotify.ScopeCurrentlyPlaying) || !acct.RevokedAt.IsZero() {
			continue
		}
		var np store.NowPlaying
		var playing bool
		err := p.call(ctx, acct, func(token string) error {
			var err error
			np, playing, err = p.Spotify.CurrentlyPlaying(ctx, token, p.Now())
			return err
		})
		switch {
		case err != nil:
			p.Log.Warn("spotify now playing", "user", acct.UserID, "err", err)
		case playing:
			err = p.Store.SetNowPlaying(ctx, acct.UserID, np)
		default:
			err = p.Store.ClearNowPlaying(ctx, acct.UserID, store.SourceSpotify)
		}
		if err != nil {
			p.Log.Error("save now playing", "user", acct.UserID, "err", err)
		}
	}
}

// PollAll polls every connected account once. Spotify's quota and rate limits
// are shared by every account using this app, so a 429 for one account pauses
// polling for all of them until Spotify's Retry-After has passed.
func (p *Poller) PollAll(ctx context.Context) {
	if until := p.BlockedUntil(); !until.IsZero() {
		p.Log.Info("spotify polling paused", "until", until)
		return
	}
	accounts, err := p.Store.SpotifyAccounts(ctx)
	if err != nil {
		p.Log.Error("list spotify accounts", "err", err)
		return
	}
	for _, acct := range accounts {
		if ctx.Err() != nil {
			return
		}
		if !acct.RevokedAt.IsZero() {
			continue
		}
		added, err := p.PollUser(ctx, acct)
		if recErr := p.Store.RecordPoll(ctx, acct.UserID, p.Now(), spotify.Describe(err)); recErr != nil {
			p.Log.Error("record poll", "user", acct.UserID, "err", recErr)
		}
		if !p.BlockedUntil().IsZero() {
			return
		}
		if err != nil {
			p.Log.Warn("poll spotify", "user", acct.UserID, "err", err)
			continue
		}
		if added > 0 {
			p.Log.Info("stored plays", "user", acct.UserID, "added", added)
		}
	}
}

// ErrPaused means Spotify's request limit was reached recently and no calls
// are made until BlockedUntil.
var ErrPaused = errors.New("Spotify requests are paused after reaching Spotify's request limit")

func (p *Poller) refresh(ctx context.Context, userID int64, tok store.SpotifyToken) (store.SpotifyToken, error) {
	next, err := p.Spotify.Refresh(ctx, tok)
	if err != nil {
		return store.SpotifyToken{}, err
	}
	if err := p.Store.SaveSpotifyToken(ctx, userID, next); err != nil {
		return store.SpotifyToken{}, err
	}
	return next, nil
}

// call runs fn with a valid access token for the account. A token that is
// about to expire, or that Spotify rejects, is refreshed and fn retried once.
// Revoked access marks the account for deletion, and a 429 pauses every
// Spotify call, because the quota is shared by all accounts.
func (p *Poller) call(ctx context.Context, acct store.SpotifyAccount, fn func(accessToken string) error) error {
	if !p.BlockedUntil().IsZero() {
		return ErrPaused
	}
	if !acct.RevokedAt.IsZero() {
		return spotify.ErrRevoked
	}
	err := p.callOnce(ctx, acct, fn)
	if errors.Is(err, spotify.ErrRevoked) {
		p.Log.Warn("spotify access revoked", "user", acct.UserID)
		if err := p.Store.MarkRevoked(ctx, acct.UserID, p.Now()); err != nil {
			p.Log.Error("mark revoked", "user", acct.UserID, "err", err)
		}
	}
	var apiErr *spotify.APIError
	if errors.As(err, &apiErr) && apiErr.Status == http.StatusTooManyRequests {
		p.block(apiErr.RetryAfter)
		p.Log.Warn("spotify limit reached; pausing Spotify requests",
			"quota_exceeded", apiErr.QuotaExceeded(), "retry_after", apiErr.RetryAfter)
	}
	return err
}

func (p *Poller) callOnce(ctx context.Context, acct store.SpotifyAccount, fn func(accessToken string) error) error {
	tok := acct.Token
	var err error
	if tok.ExpiresAt.Sub(p.Now()) < time.Minute {
		if tok, err = p.refresh(ctx, acct.UserID, tok); err != nil {
			return err
		}
	}
	err = fn(tok.AccessToken)
	if spotify.IsUnauthorized(err) {
		if tok, err = p.refresh(ctx, acct.UserID, tok); err != nil {
			return err
		}
		err = fn(tok.AccessToken)
	}
	return err
}

// WithToken runs fn with a valid access token for the user, for Spotify
// calls made outside polling, such as search.
func (p *Poller) WithToken(ctx context.Context, userID int64, fn func(accessToken string) error) error {
	acct, err := p.Store.SpotifyAccount(ctx, userID)
	if err != nil {
		return err
	}
	return p.call(ctx, acct, fn)
}

// PollUser stores one account's recent plays.
func (p *Poller) PollUser(ctx context.Context, acct store.SpotifyAccount) (int, error) {
	var plays []store.Play
	err := p.call(ctx, acct, func(token string) error {
		var err error
		plays, err = p.Spotify.RecentlyPlayed(ctx, token)
		return err
	})
	if err != nil {
		return 0, err
	}
	return p.Store.AddPlays(ctx, acct.UserID, plays)
}
