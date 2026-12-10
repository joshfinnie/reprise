package spotify

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joshfinnie/reprise/internal/store"
)

func clientFor(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c := New("id", "secret", "http://127.0.0.1/auth/callback")
	c.AccountsBase, c.APIBase = srv.URL, srv.URL
	return c
}

func TestQuotaExceededStopsWithoutRetrying(t *testing.T) {
	var calls atomic.Int32
	c := clientFor(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Retry-After", "7200")
		w.WriteHeader(http.StatusTooManyRequests)
		fmt.Fprint(w, `{"error":{"status":429,"message":"Too many requests","reason":"QUOTA_EXCEEDED"}}`)
	})
	_, err := c.RecentlyPlayed(context.Background(), "tok")
	var apiErr *APIError
	if !errors.As(err, &apiErr) || !apiErr.QuotaExceeded() || apiErr.RetryAfter != 2*time.Hour {
		t.Fatalf("err = %#v, want quota error with 2h Retry-After", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("made %d requests, want 1 (quota errors must not be retried)", calls.Load())
	}
	if msg := Describe(err); !strings.Contains(msg, "quota") || !strings.Contains(msg, "paused until") {
		t.Fatalf("Describe = %q", msg)
	}
}

func TestRateLimitRetriesThenSucceeds(t *testing.T) {
	var calls atomic.Int32
	c := clientFor(t, func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) <= 2 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			fmt.Fprint(w, `{"error":{"status":429,"message":"Too many requests"}}`)
			return
		}
		fmt.Fprint(w, `{"items":[]}`)
	})
	if _, err := c.RecentlyPlayed(context.Background(), "tok"); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 3 {
		t.Fatalf("made %d requests, want 3", calls.Load())
	}
}

func TestRateLimitGivesUpAfterRetries(t *testing.T) {
	var calls atomic.Int32
	c := clientFor(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Retry-After", "0")
		w.WriteHeader(http.StatusTooManyRequests)
		fmt.Fprint(w, `{"error":{"status":429,"message":"Too many requests"}}`)
	})
	_, err := c.RecentlyPlayed(context.Background(), "tok")
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != 429 || apiErr.QuotaExceeded() {
		t.Fatalf("err = %v", err)
	}
	if want := int32(maxRateLimitRetries + 1); calls.Load() != want {
		t.Fatalf("made %d requests, want %d", calls.Load(), want)
	}
}

func TestLongRetryAfterIsNotWaitedInline(t *testing.T) {
	var calls atomic.Int32
	c := clientFor(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Retry-After", "600")
		w.WriteHeader(http.StatusTooManyRequests)
	})
	start := time.Now()
	_, err := c.RecentlyPlayed(context.Background(), "tok")
	if err == nil || calls.Load() != 1 || time.Since(start) > 5*time.Second {
		t.Fatalf("err=%v calls=%d took=%s", err, calls.Load(), time.Since(start))
	}
}

func TestForbiddenPlainTextBody(t *testing.T) {
	c := clientFor(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		fmt.Fprint(w, "Check settings on https://developer.spotify.com/dashboard, the user may not be registered.")
	})
	_, err := c.Me(context.Background(), "tok")
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != 403 || !strings.Contains(apiErr.Message, "may not be registered") {
		t.Fatalf("err = %#v", err)
	}
	if msg := Describe(err); !strings.Contains(msg, "User Management") || !strings.Contains(msg, "Premium") {
		t.Fatalf("Describe = %q", msg)
	}
}

func TestTokenErrors(t *testing.T) {
	for body, want := range map[string]error{
		`{"error":"invalid_grant","error_description":"Refresh token revoked"}`: ErrRevoked,
		`{"error":"invalid_client","error_description":"Invalid client"}`:       ErrInvalidClient,
	} {
		c := clientFor(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, body)
		})
		if _, err := c.Refresh(context.Background(), storeToken()); !errors.Is(err, want) {
			t.Errorf("body %s: err = %v, want %v", body, err, want)
		}
	}
}

func TestRecentlyPlayedParsesIDsAndStartTime(t *testing.T) {
	c := clientFor(t, func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("limit"); got != "50" {
			t.Errorf("limit = %q", got)
		}
		fmt.Fprint(w, `{"items":[{"played_at":"2026-01-01T12:05:00.000Z","track":{"id":"t1","name":"Song","duration_ms":300000,
			"artists":[{"id":"a1","name":"Band"},{"id":"a2","name":"Guest"}],
			"album":{"id":"al1","name":"Record","images":[{"url":"big","width":640},{"url":"mid","width":300},{"url":"small","width":64}]}}}]}`)
	})
	plays, err := c.RecentlyPlayed(context.Background(), "tok")
	if err != nil || len(plays) != 1 {
		t.Fatalf("plays=%v err=%v", plays, err)
	}
	p := plays[0]
	if p.Artist != "Band" || p.SpotifyID != "t1" || p.ArtistSpotifyID != "a1" || p.AlbumSpotifyID != "al1" || p.ImageURL != "mid" {
		t.Fatalf("play = %+v", p)
	}
	if want := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC); !p.StartedAt.Equal(want) {
		t.Fatalf("StartedAt = %s, want %s", p.StartedAt, want)
	}
}

func storeToken() store.SpotifyToken {
	return store.SpotifyToken{AccessToken: "a", RefreshToken: "r", ExpiresAt: time.Now()}
}

func TestSearchTracks(t *testing.T) {
	c := clientFor(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.URL.Path != "/search" || q.Get("q") != "smells like teen" || q.Get("type") != "track" || q.Get("limit") != "8" {
			t.Errorf("request = %s", r.URL)
		}
		fmt.Fprint(w, `{"tracks":{"items":[
			{"id":"t1","name":"Smells Like Teen Spirit","duration_ms":301920,
			 "artists":[{"id":"a1","name":"Nirvana"}],
			 "album":{"id":"al1","name":"Nevermind","images":[{"url":"big","width":640},{"url":"mid","width":300}]}},
			{"id":"t2","name":"No Artist","artists":[],"album":{}}
		]}}`)
	})
	songs, err := c.SearchTracks(context.Background(), "tok", "smells like teen", 8)
	if err != nil {
		t.Fatal(err)
	}
	want := store.Song{Artist: "Nirvana", Track: "Smells Like Teen Spirit", Album: "Nevermind", ImageURL: "mid",
		DurationMs: 301920, SpotifyID: "t1", ArtistSpotifyID: "a1", AlbumSpotifyID: "al1"}
	if len(songs) != 1 || songs[0] != want {
		t.Fatalf("songs = %+v", songs)
	}
}

func TestCurrentlyPlaying(t *testing.T) {
	now := time.Date(2026, 12, 10, 16, 0, 0, 0, time.UTC)
	for body, want := range map[string]bool{
		"": false,
		`{"is_playing":true,"progress_ms":60000,"currently_playing_type":"track","item":{"id":"t1","name":"Nina + Field of Cops","duration_ms":240000,"artists":[{"id":"a1","name":"Cameron Winter"}],"album":{"id":"al1","name":"Live at Carnegie Hall","images":[]}}}`:  true,
		`{"is_playing":false,"progress_ms":60000,"currently_playing_type":"track","item":{"id":"t1","name":"Nina + Field of Cops","duration_ms":240000,"artists":[{"id":"a1","name":"Cameron Winter"}],"album":{"id":"al1","name":"Live at Carnegie Hall","images":[]}}}`: false,
		`{"is_playing":true,"progress_ms":60000,"currently_playing_type":"episode","item":null}`: false,
	} {
		c := clientFor(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/me/player/currently-playing" {
				t.Errorf("path = %s", r.URL.Path)
			}
			if body == "" {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			fmt.Fprint(w, body)
		})
		np, ok, err := c.CurrentlyPlaying(context.Background(), "tok", now)
		if err != nil || ok != want {
			t.Fatalf("body %.40q: ok=%v err=%v, want ok=%v", body, ok, err, want)
		}
		if !ok {
			continue
		}
		if np.Track != "Nina + Field of Cops" || np.Source != store.SourceSpotify ||
			!np.StartedAt.Equal(now.Add(-time.Minute)) || !np.ExpiresAt.Equal(now.Add(3*time.Minute+30*time.Second)) {
			t.Fatalf("now playing = %+v", np)
		}
	}
}

func TestAuthCodeURLScopesAndTokenScope(t *testing.T) {
	c := clientFor(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"access_token":"a","refresh_token":"r","expires_in":3600,"scope":"user-read-recently-played user-read-currently-playing"}`)
	})
	u, _ := url.Parse(c.AuthCodeURL("st", ScopeCurrentlyPlaying))
	if got := u.Query().Get("scope"); got != "user-read-recently-played user-read-currently-playing" {
		t.Fatalf("scope = %q", got)
	}
	tok, err := c.Exchange(context.Background(), "code")
	if err != nil || !tok.HasScope(ScopeCurrentlyPlaying) {
		t.Fatalf("token = %+v, %v", tok, err)
	}

	c = clientFor(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"access_token":"b","expires_in":3600}`)
	})
	next, err := c.Refresh(context.Background(), tok)
	if err != nil || next.Scope != tok.Scope || next.RefreshToken != "r" {
		t.Fatalf("refreshed token lost its scope or refresh token: %+v", next)
	}
}
