package web

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joshfinnie/reprise/internal/config"
	"github.com/joshfinnie/reprise/internal/importer"
	"github.com/joshfinnie/reprise/internal/poller"
	"github.com/joshfinnie/reprise/internal/spotify"
	"github.com/joshfinnie/reprise/internal/store"
)

// fakeSpotify implements the accounts and Web API endpoints Reprise uses.
type fakeSpotify struct {
	*httptest.Server
	refreshes atomic.Int32
	finished  time.Time
	meStatus  atomic.Int32
	searches  atomic.Int32
	quotaHit  atomic.Bool
	scope     atomic.Value
}

func newFakeSpotify(t *testing.T) *fakeSpotify {
	f := &fakeSpotify{finished: time.Now().Add(-10 * time.Minute).UTC().Truncate(time.Second)}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /authorize", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		f.scope.Store(q.Get("scope"))
		http.Redirect(w, r, q.Get("redirect_uri")+"?code=good-code&state="+url.QueryEscape(q.Get("state")), http.StatusFound)
	})
	mux.HandleFunc("POST /api/token", func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		if id, secret, _ := r.BasicAuth(); id != "cid" || secret != "secret" {
			http.Error(w, `{"error":"invalid_client"}`, http.StatusBadRequest)
			return
		}
		switch r.Form.Get("grant_type") {
		case "authorization_code":
			if r.Form.Get("code") != "good-code" {
				http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
				return
			}
			scope, _ := f.scope.Load().(string)
			json.NewEncoder(w).Encode(map[string]any{"access_token": "at-1", "refresh_token": "rt-1", "expires_in": 30, "scope": scope})
		case "refresh_token":
			f.refreshes.Add(1)
			fmt.Fprint(w, `{"access_token":"at-2","expires_in":3600}`)
		}
	})
	mux.HandleFunc("GET /v1/me", func(w http.ResponseWriter, r *http.Request) {
		if status := int(f.meStatus.Load()); status != 0 {
			w.WriteHeader(status)
			fmt.Fprint(w, "Check settings on https://developer.spotify.com/dashboard, the user may not be registered.")
			return
		}
		fmt.Fprint(w, `{"id":"spotlistener","display_name":"Spot Listener"}`)
	})
	mux.HandleFunc("GET /v1/me/player/recently-played", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer at-2" {
			http.Error(w, `{"error":{"status":401}}`, http.StatusUnauthorized)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"items": []any{
			map[string]any{
				"played_at": f.finished.Format(time.RFC3339),
				"track": map[string]any{
					"id": "t1", "name": "Teen Age Riot", "duration_ms": 417000,
					"artists": []any{map[string]any{"id": "ar1", "name": "Sonic Youth"}},
					"album": map[string]any{"id": "al1", "name": "Daydream Nation", "images": []any{
						map[string]any{"url": "https://i.scdn.co/image/640", "width": 640},
						map[string]any{"url": "https://i.scdn.co/image/300", "width": 300},
						map[string]any{"url": "https://i.scdn.co/image/64", "width": 64},
					}},
				},
			},
		}})
	})
	mux.HandleFunc("GET /v1/me/player/currently-playing", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"is_playing":true,"progress_ms":60000,"currently_playing_type":"track","item":{"id":"6ZFbXIJkuI1dVNWvzJzown","name":"Nina + Field of Cops","duration_ms":240000,
			"artists":[{"id":"2a9WSmjbt0zAvC1vTrnmuS","name":"Cameron Winter"}],"album":{"id":"0LG6p2r0uEEEDFbAzqo0VN","name":"Live at Carnegie Hall","images":[]}}}`)
	})
	mux.HandleFunc("GET /v1/search", func(w http.ResponseWriter, r *http.Request) {
		f.searches.Add(1)
		if r.Header.Get("Authorization") != "Bearer at-2" {
			http.Error(w, `{"error":{"status":401}}`, http.StatusUnauthorized)
			return
		}
		if f.quotaHit.Load() {
			w.Header().Set("Retry-After", "3600")
			w.WriteHeader(http.StatusTooManyRequests)
			fmt.Fprint(w, `{"error":{"status":429,"message":"Too many requests","reason":"QUOTA_EXCEEDED"}}`)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"tracks": map[string]any{"items": []any{
			map[string]any{
				"id": "4CeeEOM32jQcH3eN9Q2dGj", "name": "Smells Like Teen Spirit", "duration_ms": 301920,
				"artists": []any{map[string]any{"id": "6olE6TJLqED3rqDCT0FyPh", "name": "Nirvana"}},
				"album": map[string]any{"id": "2guirTSEqLizK7j9i1MTTZ", "name": "Nevermind", "images": []any{
					map[string]any{"url": "https://i.scdn.co/image/nevermind", "width": 300},
				}},
			},
		}}})
	})
	f.Server = httptest.NewServer(mux)
	t.Cleanup(f.Close)
	return f
}

type app struct {
	url    string
	store  *store.Store
	poller *poller.Poller
	client *http.Client
}

func (a *app) post(t *testing.T, path string, form url.Values) (int, string) {
	t.Helper()
	resp, err := a.client.PostForm(a.url+path, form)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func newApp(t *testing.T, allowed ...string) (*app, *fakeSpotify) {
	t.Helper()
	ctx := context.Background()
	fake := newFakeSpotify(t)
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "web.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })

	ts := httptest.NewUnstartedServer(nil)
	base, _ := url.Parse("http://" + ts.Listener.Addr().String())
	cfg := config.Config{BaseURL: base, AllowedUsers: map[string]bool{}}
	for _, a := range allowed {
		cfg.AllowedUsers[a] = true
	}
	sp := spotify.New("cid", "secret", cfg.RedirectURL())
	sp.AccountsBase, sp.APIBase = fake.URL, fake.URL+"/v1"
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	p := poller.New(db, sp, time.Hour, log)
	srv, err := New(cfg, db, sp, p, log)
	if err != nil {
		t.Fatal(err)
	}
	ts.Config.Handler = srv.Handler()
	ts.Start()
	t.Cleanup(ts.Close)

	jar, _ := cookiejar.New(nil)
	return &app{url: ts.URL, store: db, poller: p, client: &http.Client{Jar: jar}}, fake
}

func (a *app) get(t *testing.T, path string) (int, string) {
	t.Helper()
	resp, err := a.client.Get(a.url + path)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestSignInPollAndDashboard(t *testing.T) {
	a, fake := newApp(t)
	ctx := context.Background()

	status, body := a.get(t, "/")
	if status != 200 || !strings.Contains(body, "Connect Spotify") || !strings.Contains(body, a.url+"/auth/callback") {
		t.Fatalf("landing page: %d", status)
	}

	status, body = a.get(t, "/auth/login")
	if status != 200 || !strings.Contains(body, "Waiting for the first Spotify sync") || !strings.Contains(body, "Nothing here yet") {
		t.Fatalf("after sign-in: %d\n%s", status, body)
	}

	accounts, err := a.store.SpotifyAccounts(ctx)
	if err != nil || len(accounts) != 1 {
		t.Fatalf("accounts = %v, %v", accounts, err)
	}
	a.poller.PollAll(ctx)
	a.poller.PollAll(ctx)
	if fake.refreshes.Load() != 1 {
		t.Fatalf("refreshed %d times, want 1 (token expired in 30s, then lasted an hour)", fake.refreshes.Load())
	}

	recent, err := a.store.RecentPlays(ctx, accounts[0].UserID, 10)
	if err != nil || len(recent) != 1 {
		t.Fatalf("recent = %v, %v (polling twice must not duplicate)", recent, err)
	}
	if want := fake.finished.Add(-417 * time.Second); !recent[0].StartedAt.Equal(want) {
		t.Fatalf("StartedAt = %s, want %s", recent[0].StartedAt, want)
	}
	if recent[0].ImageURL != "https://i.scdn.co/image/300" {
		t.Fatalf("ImageURL = %s, want the 300px image", recent[0].ImageURL)
	}

	for _, rg := range []string{"", "7d", "30d", "1y", "all", "bogus"} {
		status, body = a.get(t, "/?range="+rg)
		if status != 200 || !strings.Contains(body, "Teen Age Riot") || !strings.Contains(body, "Sonic Youth") {
			t.Fatalf("dashboard range=%q: %d\n%s", rg, status, body)
		}
		if !strings.Contains(body, "1 play") || !strings.Contains(body, "Synced with Spotify") {
			t.Fatalf("dashboard range=%q missing total or sync state", rg)
		}
	}

	status, body = a.get(t, "/settings")
	if status != 200 || !strings.Contains(body, a.url+"/apis/listenbrainz") || !strings.Contains(body, "spotlistener") {
		t.Fatalf("settings: %d", status)
	}
}

func TestSignInRejectsBadState(t *testing.T) {
	a, _ := newApp(t)
	status, body := a.get(t, "/auth/callback?code=good-code&state=forged")
	if status != http.StatusBadRequest || !strings.Contains(body, "Sign-in expired") {
		t.Fatalf("forged state: %d", status)
	}
}

func TestAllowedUsers(t *testing.T) {
	a, _ := newApp(t, "someone-else")
	status, body := a.get(t, "/auth/login")
	if status != http.StatusForbidden || !strings.Contains(body, "This server is private") {
		t.Fatalf("disallowed user: %d", status)
	}
	if users, _ := a.store.Users(context.Background()); len(users) != 0 {
		t.Fatalf("created %d users for a disallowed account", len(users))
	}
}

func TestImportUploadAndSettingsForms(t *testing.T) {
	a, _ := newApp(t)
	a.get(t, "/auth/login")

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("files", "Streaming_History_Audio_2024.json")
	fw.Write([]byte(`[{"ts":"2024-05-01T10:03:00Z","ms_played":180000,"master_metadata_track_name":"Archangel","master_metadata_album_artist_name":"Burial","master_metadata_album_album_name":"Untrue"},
	                  {"ts":"2024-05-01T10:05:00Z","ms_played":1000,"master_metadata_track_name":"Near Dark","master_metadata_album_artist_name":"Burial"}]`))
	mw.Close()
	resp, err := a.client.Post(a.url+"/import", mw.FormDataContentType(), &buf)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(b), "Added 1 play from 1 file") {
		t.Fatalf("import: %d\n%s", resp.StatusCode, b)
	}

	buf.Reset()
	mw = multipart.NewWriter(&buf)
	fw, _ = mw.CreateFormFile("files", "notes.txt")
	fw.Write([]byte("hi"))
	mw.Close()
	resp, _ = a.client.Post(a.url+"/import", mw.FormDataContentType(), &buf)
	b, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 400 || !strings.Contains(string(b), "is not a Spotify streaming history file") {
		t.Fatalf("bad import: %d", resp.StatusCode)
	}

	users, _ := a.store.Users(context.Background())
	before := users[0].APIToken
	resp, _ = a.client.PostForm(a.url+"/settings/token", nil)
	resp.Body.Close()
	users, _ = a.store.Users(context.Background())
	if users[0].APIToken == before {
		t.Fatal("token was not rotated")
	}

	timezone := func() store.User {
		users, _ := a.store.Users(context.Background())
		return users[0]
	}
	resp, _ = a.client.Get(a.url + "/")
	b, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(b), `data-detect-timezone="UTC"`) {
		t.Fatal("dashboard does not ask the browser for its time zone")
	}
	resp, _ = a.client.PostForm(a.url+"/settings/timezone", url.Values{"timezone": {"Europe/Berlin"}, "detected": {"1"}})
	resp.Body.Close()
	if u := timezone(); resp.StatusCode != http.StatusNoContent || u.Timezone != "Europe/Berlin" || u.TimezoneChosen {
		t.Fatalf("detected time zone: status %d, user %+v", resp.StatusCode, u)
	}

	resp, _ = a.client.PostForm(a.url+"/settings/timezone", url.Values{"timezone": {"America/New_York"}})
	b, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(b), "Saved your time zone") || strings.Contains(string(b), "data-detect-timezone") {
		t.Fatalf("timezone save: %d", resp.StatusCode)
	}
	resp, _ = a.client.PostForm(a.url+"/settings/timezone", url.Values{"timezone": {"Europe/Berlin"}, "detected": {"1"}})
	resp.Body.Close()
	if u := timezone(); u.Timezone != "America/New_York" || !u.TimezoneChosen {
		t.Fatalf("a detected zone replaced the saved one: %+v", u)
	}
	resp, _ = a.client.PostForm(a.url+"/settings/timezone", url.Values{"timezone": {"Mars/Olympus"}})
	resp.Body.Close()
	if resp.StatusCode != 400 {
		t.Fatalf("bad timezone status %d", resp.StatusCode)
	}

	resp, _ = a.client.PostForm(a.url+"/auth/logout", nil)
	b, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(b), "Connect Spotify") {
		t.Fatal("logout did not return to the landing page")
	}
}

func TestCrossOriginPostRejected(t *testing.T) {
	a, _ := newApp(t)
	a.get(t, "/auth/login")
	req, _ := http.NewRequest("POST", a.url+"/settings/token", nil)
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	resp, err := a.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-site POST status %d, want 403", resp.StatusCode)
	}
}

func TestBuildChartBuckets(t *testing.T) {
	loc, _ := time.LoadLocation("America/New_York")
	now := time.Date(2026, 3, 9, 14, 30, 0, 0, loc)
	at := func(y int, m time.Month, d, h int) time.Time { return time.Date(y, m, d, h, 0, 0, 0, loc) }
	cases := []struct {
		name, key  string
		plays      []time.Time
		bars       int
		unit       string
		lastBucket int
		ticks      []string
	}{
		{"week is seven days, every one labeled", "7d", []time.Time{at(2026, 3, 9, 1), at(2026, 3, 8, 23), at(2026, 3, 3, 12)}, 7, "day", 1,
			[]string{"Tue", "Wed", "Thu", "Fri", "Sat", "Sun", "Today"}},
		{"month ticks fall on Mondays", "30d", []time.Time{at(2026, 2, 8, 12), at(2026, 3, 9, 1)}, 30, "day", 1,
			[]string{"Feb 9", "Feb 16", "Feb 23", "Mar 2", "Mar 9"}},
		{"year with a long history is weekly", "1y", []time.Time{at(2025, 3, 12, 12), at(2026, 3, 9, 1)}, 53, "week", 1, nil},
		{"year with ten days of history starts at the first play", "1y", []time.Time{at(2026, 2, 28, 12), at(2026, 3, 9, 1)}, 10, "day", 1, nil},
		{"all time with a few days still shows a week", "all", []time.Time{at(2026, 3, 8, 12)}, 7, "day", 0, nil},
		{"all time over a year is weekly", "all", []time.Time{at(2025, 1, 15, 12), at(2026, 3, 9, 1)}, 61, "week", 1, nil},
		{"all time over years is monthly, ticked by year", "all", []time.Time{at(2020, 6, 1, 12), at(2026, 3, 9, 1)}, 70, "month", 1,
			[]string{"2021", "2022", "2023", "2024", "2025", "2026"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := buildChart(tc.key, tc.plays, now, tc.plays[0], loc)
			if len(c.Bars) != tc.bars || c.Unit != tc.unit {
				t.Fatalf("%d %s bars, want %d %s", len(c.Bars), c.Unit, tc.bars, tc.unit)
			}
			total := 0
			for _, b := range c.Bars {
				total += b.Count
			}
			if total != len(tc.plays) {
				t.Errorf("counted %d plays, want %d", total, len(tc.plays))
			}
			last := c.Bars[len(c.Bars)-1]
			if last.Count != tc.lastBucket || !last.Current {
				t.Errorf("last bucket %+v, want %d plays and marked current", last, tc.lastBucket)
			}
			if tc.ticks != nil {
				var got []string
				for _, b := range c.Bars {
					if b.Tick != "" {
						got = append(got, b.Tick)
					}
				}
				if strings.Join(got, ",") != strings.Join(tc.ticks, ",") {
					t.Errorf("ticks %v, want %v", got, tc.ticks)
				}
			}
		})
	}

	short := buildChart("all", []time.Time{at(2026, 3, 1, 12)}, now, at(2026, 3, 1, 12), loc)
	var labels []string
	for _, b := range short.Bars {
		labels = append(labels, b.Tick)
	}
	if got := strings.Join(labels, ","); got != "Mar 1,Mar 2,Mar 3,Mar 4,Mar 5,Mar 6,Mar 7,Mar 8,Today" {
		t.Errorf("nine-day ticks = %s", got)
	}

	c := buildChart("30d", []time.Time{at(2026, 3, 3, 9), at(2026, 3, 3, 10), at(2026, 3, 9, 1)}, now, at(2026, 3, 3, 9), loc)
	if c.Summary != "Busiest day: Tue, Mar 3 (2 plays)" {
		t.Errorf("Summary = %q", c.Summary)
	}
	if c.Bars[len(c.Bars)-1].Label != "Today so far: 1 play" {
		t.Errorf("current label = %q", c.Bars[len(c.Bars)-1].Label)
	}
}

func TestFormatInt(t *testing.T) {
	for n, want := range map[int]string{0: "0", 999: "999", 1000: "1,000", 1234567: "1,234,567", -4200: "-4,200"} {
		if got := formatInt(n); got != want {
			t.Errorf("formatInt(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestSignInRefusedBySpotifyAllowlist(t *testing.T) {
	a, fake := newApp(t)
	fake.meStatus.Store(http.StatusForbidden)
	status, body := a.get(t, "/auth/login")
	if status != http.StatusBadGateway || !strings.Contains(body, "User Management") || !strings.Contains(body, "Premium") {
		t.Fatalf("403 sign-in: %d\n%s", status, body)
	}
	if users, _ := a.store.Users(context.Background()); len(users) != 0 {
		t.Fatal("created a user that Spotify refused")
	}
}

func TestAttributionAndLinksBackToSpotify(t *testing.T) {
	a, _ := newApp(t)
	a.get(t, "/auth/login")
	a.poller.PollAll(context.Background())
	_, body := a.get(t, "/")
	for _, want := range []string{
		`/static/spotify-logo-black.svg`,
		`/static/spotify-logo-white.svg`,
		`href="https://open.spotify.com/track/t1"`,
		`href="https://open.spotify.com/artist/ar1"`,
		`href="https://open.spotify.com/album/al1"`,
		`title="Teen Age Riot, Sonic Youth"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("dashboard is missing %s", want)
		}
	}
	for _, path := range []string{"/static/spotify-logo-black.svg", "/static/spotify-logo-white.svg"} {
		if status, _ := a.get(t, path); status != 200 {
			t.Errorf("%s: status %d", path, status)
		}
	}
}

func TestExportDownloadsReimportableCSV(t *testing.T) {
	a, _ := newApp(t)
	a.get(t, "/auth/login")
	a.poller.PollAll(context.Background())
	resp, err := a.client.Get(a.url + "/export.csv")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/csv") {
		t.Fatalf("Content-Type = %q", ct)
	}
	if !strings.Contains(resp.Header.Get("Content-Disposition"), "attachment") {
		t.Fatal("export is not a download")
	}
	res, err := importer.Parse("export.csv", body)
	if err != nil || len(res.Plays) != 1 || res.Plays[0].Track != "Teen Age Riot" || res.Plays[0].Album != "Daydream Nation" {
		t.Fatalf("re-import: %+v, %v\n%s", res.Plays, err, body)
	}
}

func TestDeleteAccount(t *testing.T) {
	a, _ := newApp(t)
	a.get(t, "/auth/login")
	a.poller.PollAll(context.Background())

	status, body := a.post(t, "/account/delete", nil)
	if status != http.StatusBadRequest || !strings.Contains(body, "Check the box") {
		t.Fatalf("unconfirmed delete: %d", status)
	}
	if users, _ := a.store.Users(context.Background()); len(users) != 1 {
		t.Fatal("deleted without confirmation")
	}

	status, body = a.post(t, "/account/delete", url.Values{"confirm": {"delete"}})
	if status != 200 || !strings.Contains(body, "Your account is deleted") || !strings.Contains(body, "spotify.com/account/apps") {
		t.Fatalf("delete: %d\n%s", status, body)
	}
	if users, _ := a.store.Users(context.Background()); len(users) != 0 {
		t.Fatal("user still exists")
	}
	if _, body = a.get(t, "/"); !strings.Contains(body, "Connect Spotify") {
		t.Fatal("still signed in after deleting the account")
	}
}

func TestRevokedBanner(t *testing.T) {
	a, _ := newApp(t)
	a.get(t, "/auth/login")
	ctx := context.Background()
	users, _ := a.store.Users(ctx)
	revoked := time.Now()
	if err := a.store.MarkRevoked(ctx, users[0].ID, revoked); err != nil {
		t.Fatal(err)
	}
	_, body := a.get(t, "/")
	deletes := revoked.Add(store.RevokedRetention).Format("Monday, January 2")
	if !strings.Contains(body, "Spotify access was removed") || !strings.Contains(body, deletes) || !strings.Contains(body, `href="/export.csv"`) {
		t.Fatalf("revoked dashboard missing banner\n%s", body)
	}
}

func TestQuotaPauseShownOnDashboard(t *testing.T) {
	a, fake := newApp(t)
	a.get(t, "/auth/login")
	fake.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/api/token") {
			fmt.Fprint(w, `{"access_token":"at-2","expires_in":3600}`)
			return
		}
		w.Header().Set("Retry-After", "7200")
		w.WriteHeader(http.StatusTooManyRequests)
		fmt.Fprint(w, `{"error":{"status":429,"message":"Too many requests","reason":"QUOTA_EXCEEDED"}}`)
	})
	a.poller.PollAll(context.Background())
	_, body := a.get(t, "/")
	if !strings.Contains(body, "Spotify syncing is paused until") || !strings.Contains(body, "request limit") {
		t.Fatalf("dashboard does not show the quota pause\n%s", body)
	}
}

func TestSignInFromLocalhostAlias(t *testing.T) {
	a, _ := newApp(t)
	alias := strings.Replace(a.url, "127.0.0.1", "localhost", 1)

	resp, err := a.client.Get(alias + "/auth/login")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.Request.URL.Host != strings.TrimPrefix(a.url, "http://") || !strings.Contains(string(b), "Sign out") {
		t.Fatalf("sign-in started on localhost ended at %s:\n%s", resp.Request.URL, b)
	}

	resp, err = a.client.Get(alias + "/?range=7d")
	if err != nil {
		t.Fatal(err)
	}
	b, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if strings.Contains(string(b), "Connect Spotify") || resp.Request.URL.String() != a.url+"/?range=7d" {
		t.Fatalf("localhost home page was not sent to the signed-in host: %s", resp.Request.URL)
	}

	status, body := a.get(t, "/auth/callback?code=good-code&state=stale")
	if status != 200 || strings.Contains(body, "Sign-in expired") || !strings.Contains(body, "Sign out") {
		t.Fatalf("stale callback while signed in: %d", status)
	}

	resp, err = a.client.Post(alias+"/apis/listenbrainz/1/validate-token", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.Request.URL.Host == strings.TrimPrefix(a.url, "http://") {
		t.Fatal("API requests on localhost were redirected")
	}
}

func TestStaticAssetsAreFingerprinted(t *testing.T) {
	a, _ := newApp(t)
	_, body := a.get(t, "/")
	m := regexp.MustCompile(`href="(/static/app\.css\?v=([0-9a-f]+))"`).FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("stylesheet link is not fingerprinted:\n%s", body)
	}
	resp, err := a.client.Get(a.url + m[1])
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if cc := resp.Header.Get("Cache-Control"); resp.StatusCode != 200 || !strings.Contains(cc, "immutable") {
		t.Fatalf("fingerprinted asset: %d %q", resp.StatusCode, cc)
	}

	req, _ := http.NewRequest("GET", a.url+"/static/app.css", nil)
	req.Header.Set("If-None-Match", `"`+m[2]+`"`)
	resp, err = a.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotModified || resp.Header.Get("Cache-Control") != "no-cache" {
		t.Fatalf("unversioned asset revalidation: %d %q", resp.StatusCode, resp.Header.Get("Cache-Control"))
	}
}

func TestAddPlay(t *testing.T) {
	a, fake := newApp(t)
	ctx := context.Background()
	if _, body := a.get(t, "/add"); !strings.Contains(body, "Connect Spotify") {
		t.Fatal("Add a play is reachable without signing in")
	}
	a.get(t, "/auth/login")
	a.poller.PollAll(ctx)
	users, _ := a.store.Users(ctx)
	u := users[0]
	if err := a.store.SetTimezone(ctx, u.ID, "America/New_York", true); err != nil {
		t.Fatal(err)
	}

	search := func(q string) searchResponse {
		t.Helper()
		resp, err := a.client.Get(a.url + "/add/search?q=" + url.QueryEscape(q))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out searchResponse
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	res := search("teen")
	if len(res.History) != 1 || res.History[0].Track != "Teen Age Riot" || res.History[0].Plays != 1 {
		t.Fatalf("history results = %+v", res.History)
	}
	if len(res.Spotify) != 1 || res.Spotify[0].Artist != "Nirvana" || res.Spotify[0].ImageURL != "https://i.scdn.co/image/nevermind" {
		t.Fatalf("spotify results = %+v", res.Spotify)
	}
	search("  TEEN ")
	if n := fake.searches.Load(); n != 1 {
		t.Fatalf("Spotify searched %d times, want 1 with the repeat served from cache", n)
	}
	if res := search("t"); len(res.History)+len(res.Spotify) != 0 || fake.searches.Load() != 1 {
		t.Fatal("a one-letter query searched")
	}

	picked := url.Values{
		"artist": {"Nirvana"}, "track": {"Smells Like Teen Spirit"}, "album": {"Nevermind"},
		"spotify_id": {"4CeeEOM32jQcH3eN9Q2dGj"}, "artist_spotify_id": {"6olE6TJLqED3rqDCT0FyPh"}, "album_spotify_id": {"2guirTSEqLizK7j9i1MTTZ"},
		"image_url": {"https://i.scdn.co/image/nevermind"}, "duration_ms": {"301920"}, "when": {"now"},
	}
	status, body := a.post(t, "/add", picked)
	if status != 200 || !strings.Contains(body, "Added “Smells Like Teen Spirit” by Nirvana.") {
		t.Fatalf("add picked song: %d\n%s", status, body)
	}
	recent, _ := a.store.RecentPlays(ctx, u.ID, 1)
	if r := recent[0]; r.Track != "Smells Like Teen Spirit" || r.Source != store.SourceManual ||
		r.TrackSpotifyURL != "https://open.spotify.com/track/4CeeEOM32jQcH3eN9Q2dGj" || r.ImageURL != "https://i.scdn.co/image/nevermind" ||
		time.Since(r.StartedAt) > time.Minute {
		t.Fatalf("stored play = %+v", r)
	}
	if status, body := a.post(t, "/add", picked); status != 400 || !strings.Contains(body, "is already saved") {
		t.Fatalf("duplicate add: %d", status)
	}

	status, _ = a.post(t, "/add", url.Values{
		"artist": {"  Broadcast "}, "track": {"Pendulum"}, "when": {"earlier"}, "at": {"2026-01-15T21:30"},
		"spotify_id": {"../../evil"}, "image_url": {"https://evil.example/x.png"}, "duration_ms": {"-5"},
	})
	if status != 200 {
		t.Fatalf("add typed song: %d", status)
	}
	recent, _ = a.store.RecentPlays(ctx, u.ID, 10)
	var typed *store.RecentPlay
	for i := range recent {
		if recent[i].Track == "Pendulum" {
			typed = &recent[i]
		}
	}
	nyc, _ := time.LoadLocation("America/New_York")
	if typed == nil || typed.Artist != "Broadcast" || typed.ImageURL != "" || typed.TrackSpotifyURL != "" ||
		!typed.StartedAt.Equal(time.Date(2026, 1, 15, 21, 30, 0, 0, nyc)) {
		t.Fatalf("typed play = %+v", typed)
	}

	for form, want := range map[string]string{
		"artist=&track=Pendulum&when=now":                                  "Enter an artist and a track",
		"artist=Broadcast&track=Pendulum&when=earlier&at=2999-01-01T00:00": "That time is in the future",
		"artist=Broadcast&track=Pendulum&when=earlier&at=yesterday":        "Enter when you listened",
	} {
		values, _ := url.ParseQuery(form)
		if status, body := a.post(t, "/add", values); status != 400 || !strings.Contains(body, want) {
			t.Errorf("%s: %d, want 400 with %q", form, status, want)
		}
	}

	fake.quotaHit.Store(true)
	if res := search("nevermind"); !strings.Contains(res.Note, "isn't working") || len(res.Spotify) != 0 {
		t.Fatalf("quota response note = %q", res.Note)
	}
	before := fake.searches.Load()
	if res := search("in utero"); !strings.Contains(res.Note, "paused until") || fake.searches.Load() != before {
		t.Fatalf("searched Spotify while paused: note %q", res.Note)
	}
}

func TestSpotifyNowPlaying(t *testing.T) {
	a, fake := newApp(t)
	ctx := context.Background()
	a.get(t, "/auth/login")
	if scope := fake.scope.Load(); scope != "user-read-recently-played" {
		t.Fatalf("first sign-in asked for %q", scope)
	}
	if _, body := a.get(t, "/settings"); !strings.Contains(body, "Show what I'm playing on Spotify") || !strings.Contains(body, "every minute") {
		t.Fatal("settings does not offer Spotify now playing")
	}

	status, body := a.post(t, "/settings/now-playing", url.Values{"on": {"1"}})
	if status != 200 || !strings.Contains(body, "Reprise will show what you") || !strings.Contains(body, "Stop checking Spotify") {
		t.Fatalf("turning on: %d\n%s", status, body)
	}
	if scope := fake.scope.Load(); scope != "user-read-recently-played user-read-currently-playing" {
		t.Fatalf("turning on asked Spotify for %q", scope)
	}

	a.poller.PollNowPlaying(ctx)
	_, body = a.get(t, "/")
	if !strings.Contains(body, "Playing now: </span><a href=\"https://open.spotify.com/track/6ZFbXIJkuI1dVNWvzJzown\">Nina &#43; Field of Cops</a>") {
		t.Fatalf("dashboard does not show the playing track:\n%s", body)
	}
	if _, frag := a.get(t, "/now-playing"); !strings.Contains(frag, "Field of Cops") || strings.Contains(frag, "<html") {
		t.Fatalf("fragment = %s", frag)
	}

	a.get(t, "/auth/login")
	if scope := fake.scope.Load(); scope != "user-read-recently-played user-read-currently-playing" {
		t.Fatalf("signing in again dropped the permission: %q", scope)
	}

	if status, body := a.post(t, "/settings/now-playing", url.Values{"on": {"0"}}); status != 200 || !strings.Contains(body, "no longer checks") {
		t.Fatalf("turning off: %d", status)
	}
	if _, frag := a.get(t, "/now-playing"); strings.Contains(frag, "Nina") || !strings.Contains(frag, "hidden") {
		t.Fatalf("turning off left the track showing: %s", frag)
	}
}
