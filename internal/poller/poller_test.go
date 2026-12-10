package poller

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joshfinnie/reprise/internal/spotify"
	"github.com/joshfinnie/reprise/internal/store"
)

type fake struct {
	recent    http.HandlerFunc
	token     http.HandlerFunc
	apiCalls  atomic.Int32
	refreshes atomic.Int32
}

func setup(t *testing.T, f *fake, users ...string) (*Poller, *store.Store, []store.User) {
	t.Helper()
	ctx := context.Background()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/token", func(w http.ResponseWriter, r *http.Request) {
		f.refreshes.Add(1)
		if f.token != nil {
			f.token(w, r)
			return
		}
		fmt.Fprint(w, `{"access_token":"fresh","expires_in":3600}`)
	})
	mux.HandleFunc("GET /me/player/recently-played", func(w http.ResponseWriter, r *http.Request) {
		f.apiCalls.Add(1)
		f.recent(w, r)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "poll.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	var created []store.User
	for _, name := range users {
		u, err := db.UpsertSpotifyUser(ctx, name, name, store.SpotifyToken{AccessToken: "old", RefreshToken: "r", ExpiresAt: time.Now().Add(time.Hour)})
		if err != nil {
			t.Fatal(err)
		}
		created = append(created, u)
	}
	sp := spotify.New("id", "secret", "http://127.0.0.1/auth/callback")
	sp.AccountsBase, sp.APIBase = srv.URL, srv.URL
	return New(db, sp, time.Hour, slog.New(slog.NewTextHandler(io.Discard, nil))), db, created
}

const onePlay = `{"items":[{"played_at":"%s","track":{"id":"t1","name":"Song","duration_ms":200000,
	"artists":[{"id":"a1","name":"Band"}],"album":{"id":"al1","name":"Record","images":[]}}}]}`

func TestQuotaPausesEveryAccount(t *testing.T) {
	f := &fake{recent: func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "3600")
		w.WriteHeader(http.StatusTooManyRequests)
		fmt.Fprint(w, `{"error":{"status":429,"message":"Too many requests","reason":"QUOTA_EXCEEDED"}}`)
	}}
	p, db, users := setup(t, f, "one", "two")
	ctx := context.Background()

	p.PollAll(ctx)
	if f.apiCalls.Load() != 1 {
		t.Fatalf("API calls = %d, want 1: the second account must not be polled after a quota error", f.apiCalls.Load())
	}
	if until := p.BlockedUntil(); time.Until(until) < 59*time.Minute {
		t.Fatalf("BlockedUntil = %s, want about an hour from now", until)
	}
	p.PollAll(ctx)
	if f.apiCalls.Load() != 1 {
		t.Fatalf("polled again while paused (%d calls)", f.apiCalls.Load())
	}
	acct, _ := db.SpotifyAccount(ctx, users[0].ID)
	if !strings.Contains(acct.LastError, "quota") {
		t.Fatalf("LastError = %q", acct.LastError)
	}

	p.Now = func() time.Time { return time.Now().Add(61 * time.Minute) }
	if !p.BlockedUntil().IsZero() {
		t.Fatal("still paused after Retry-After passed")
	}
}

func TestUnauthorizedRefreshesAndRetriesOnce(t *testing.T) {
	f := &fake{}
	f.recent = func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fresh" {
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, `{"error":{"status":401,"message":"The access token expired"}}`)
			return
		}
		fmt.Fprintf(w, onePlay, time.Now().Add(-time.Hour).UTC().Format(time.RFC3339))
	}
	p, db, users := setup(t, f, "one")
	ctx := context.Background()
	p.PollAll(ctx)
	if f.refreshes.Load() != 1 || f.apiCalls.Load() != 2 {
		t.Fatalf("refreshes=%d calls=%d, want 1 and 2", f.refreshes.Load(), f.apiCalls.Load())
	}
	acct, _ := db.SpotifyAccount(ctx, users[0].ID)
	if acct.LastError != "" || acct.Token.AccessToken != "fresh" {
		t.Fatalf("account = %+v", acct)
	}
	if n, _ := db.PlayCount(ctx, users[0].ID, time.Time{}); n != 1 {
		t.Fatalf("stored %d plays", n)
	}
}

func TestRevokedAccessIsDeletedAfterRetention(t *testing.T) {
	f := &fake{
		recent: func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
		},
		token: func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"error":"invalid_grant","error_description":"Refresh token revoked"}`)
		},
	}
	p, db, users := setup(t, f, "one", "two")
	ctx := context.Background()

	p.PollAll(ctx)
	acct, _ := db.SpotifyAccount(ctx, users[0].ID)
	if acct.RevokedAt.IsZero() || acct.Token.RefreshToken != "" {
		t.Fatalf("account not marked revoked or token kept: %+v", acct)
	}

	calls := f.apiCalls.Load()
	p.PollAll(ctx)
	if f.apiCalls.Load() != calls {
		t.Fatal("polled a revoked account")
	}

	if n, err := db.PurgeRevoked(ctx, time.Now().Add(-store.RevokedRetention)); err != nil || n != 0 {
		t.Fatalf("purged %d accounts before retention passed (err %v)", n, err)
	}
	if n, err := db.PurgeRevoked(ctx, time.Now().Add(time.Minute)); err != nil || n != 2 {
		t.Fatalf("purged %d accounts, want 2 (err %v)", n, err)
	}
	if _, err := db.UserByID(ctx, users[0].ID); err != store.ErrNotFound {
		t.Fatalf("user still exists: %v", err)
	}
}

func TestWithTokenRefreshesAndRespectsPause(t *testing.T) {
	f := &fake{recent: func(w http.ResponseWriter, r *http.Request) {}}
	p, db, users := setup(t, f, "one")
	ctx := context.Background()
	db.SaveSpotifyToken(ctx, users[0].ID, store.SpotifyToken{AccessToken: "stale", RefreshToken: "r", ExpiresAt: time.Now().Add(10 * time.Second)})

	var got string
	if err := p.WithToken(ctx, users[0].ID, func(tok string) error { got = tok; return nil }); err != nil {
		t.Fatal(err)
	}
	if got != "fresh" || f.refreshes.Load() != 1 {
		t.Fatalf("token %q after %d refreshes, want a refreshed token", got, f.refreshes.Load())
	}

	quota := &spotify.APIError{Status: http.StatusTooManyRequests, Reason: "QUOTA_EXCEEDED", RetryAfter: time.Hour}
	if err := p.WithToken(ctx, users[0].ID, func(string) error { return quota }); err != quota {
		t.Fatalf("err = %v", err)
	}
	called := false
	if err := p.WithToken(ctx, users[0].ID, func(string) error { called = true; return nil }); err != ErrPaused || called {
		t.Fatalf("while paused: err = %v, called = %v", err, called)
	}
}

func TestPollNowPlayingOnlyForOptedInAccounts(t *testing.T) {
	var current atomic.Value
	current.Store(`{"is_playing":true,"progress_ms":30000,"currently_playing_type":"track","item":{"id":"t1","name":"Song","duration_ms":200000,"artists":[{"id":"a1","name":"Band"}],"album":{"id":"al1","name":"Record","images":[]}}}`)
	var nowCalls atomic.Int32
	f := &fake{recent: func(w http.ResponseWriter, r *http.Request) {}}
	p, db, users := setup(t, f, "opted-in", "no-scope", "not-opted-in")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		nowCalls.Add(1)
		body := current.Load().(string)
		if body == "" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		fmt.Fprint(w, body)
	}))
	t.Cleanup(srv.Close)
	p.Spotify.APIBase = srv.URL
	ctx := context.Background()
	both := spotify.ScopeRecentlyPlayed + " " + spotify.ScopeCurrentlyPlaying
	for i, u := range users {
		scope := both
		if i == 1 {
			scope = spotify.ScopeRecentlyPlayed
		}
		db.SaveSpotifyToken(ctx, u.ID, store.SpotifyToken{AccessToken: "ok", RefreshToken: "r", ExpiresAt: time.Now().Add(time.Hour), Scope: scope})
		db.SetSpotifyNowPlaying(ctx, u.ID, i < 2)
	}

	p.PollNowPlaying(ctx)
	if nowCalls.Load() != 1 {
		t.Fatalf("asked Spotify %d times, want 1 (only the opted-in account with permission)", nowCalls.Load())
	}
	np, ok, _ := db.CurrentlyPlaying(ctx, users[0].ID, time.Now())
	if !ok || np.Track != "Song" {
		t.Fatalf("now playing = %+v, %v", np, ok)
	}
	for _, u := range users[1:] {
		if _, ok, _ := db.CurrentlyPlaying(ctx, u.ID, time.Now()); ok {
			t.Fatal("stored now playing for an account that didn't opt in")
		}
	}

	db.SetNowPlaying(ctx, users[0].ID, store.NowPlaying{Song: store.Song{Artist: "Other", Track: "From Navidrome"}, Source: store.SourceListenBrainz, StartedAt: time.Now(), ExpiresAt: time.Now().Add(time.Hour)})
	current.Store("")
	p.PollNowPlaying(ctx)
	if np, ok, _ := db.CurrentlyPlaying(ctx, users[0].ID, time.Now()); !ok || np.Track != "From Navidrome" {
		t.Fatal("Spotify going quiet cleared another player's track")
	}
	db.ClearNowPlaying(ctx, users[0].ID, store.SourceListenBrainz)
	current.Store(`{"is_playing":true,"progress_ms":0,"currently_playing_type":"track","item":{"id":"t2","name":"Next","duration_ms":200000,"artists":[{"id":"a1","name":"Band"}],"album":{"id":"al1","name":"Record","images":[]}}}`)
	p.PollNowPlaying(ctx)
	current.Store("")
	p.PollNowPlaying(ctx)
	if _, ok, _ := db.CurrentlyPlaying(ctx, users[0].ID, time.Now()); ok {
		t.Fatal("stopped Spotify playback still shows as playing")
	}
}
