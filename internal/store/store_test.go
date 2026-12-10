package store

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newTestStore(t *testing.T) (*Store, User) {
	t.Helper()
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	u, err := s.UpsertSpotifyUser(ctx, "listener", "Listener", SpotifyToken{
		AccessToken: "a", RefreshToken: "r", ExpiresAt: time.Now().Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	return s, u
}

func TestOpenIsIdempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	for range 2 {
		s, err := Open(context.Background(), path)
		if err != nil {
			t.Fatal(err)
		}
		s.Close()
	}
}

func TestAddPlaysDeduplicatesAcrossSources(t *testing.T) {
	ctx := context.Background()
	s, u := newTestStore(t)
	start := time.Date(2025, 3, 1, 12, 0, 0, 0, time.UTC)

	added, err := s.AddPlays(ctx, u.ID, []Play{{
		Artist: "Boards of Canada", Track: "Roygbiv", Album: "Music Has the Right to Children",
		StartedAt: start, DurationMs: 151_000, Source: SourceSpotify,
	}})
	if err != nil || added != 1 {
		t.Fatalf("first add: added=%d err=%v", added, err)
	}

	cases := []struct {
		name string
		play Play
		want int
	}{
		{"same play from an export, seconds apart, different case", Play{
			Artist: "boards of canada", Track: "ROYGBIV", StartedAt: start.Add(4 * time.Second), Source: SourceSpotifyExport,
		}, 0},
		{"same play from Last.fm, rounded to the minute", Play{
			Artist: "Boards  of Canada", Track: "Roygbiv", StartedAt: start.Truncate(time.Minute).Add(-30 * time.Second), Source: SourceLastfmExport,
		}, 0},
		{"a repeat one track length later", Play{
			Artist: "Boards of Canada", Track: "Roygbiv", StartedAt: start.Add(151 * time.Second), Source: SourceSpotify,
		}, 1},
		{"a different track at the same time", Play{
			Artist: "Boards of Canada", Track: "Turquoise Hexagon Sun", StartedAt: start, Source: SourceSpotify,
		}, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			added, err := s.AddPlays(ctx, u.ID, []Play{tc.play})
			if err != nil {
				t.Fatal(err)
			}
			if added != tc.want {
				t.Fatalf("added %d, want %d", added, tc.want)
			}
		})
	}

	n, err := s.PlayCount(ctx, u.ID, time.Time{})
	if err != nil || n != 3 {
		t.Fatalf("PlayCount = %d, %v; want 3", n, err)
	}
}

func TestAddPlaysRejectsInvalid(t *testing.T) {
	ctx := context.Background()
	s, u := newTestStore(t)
	bad := []Play{
		{Track: "x", StartedAt: time.Now()},
		{Artist: "x", StartedAt: time.Now()},
		{Artist: "x", Track: "y"},
		{Artist: "x", Track: "y", StartedAt: time.Now().Add(time.Hour)},
	}
	for _, p := range bad {
		if _, err := s.AddPlays(ctx, u.ID, []Play{p}); err == nil {
			t.Errorf("AddPlays(%+v) succeeded, want error", p)
		}
	}
}

func TestStats(t *testing.T) {
	ctx := context.Background()
	s, u := newTestStore(t)
	base := time.Now().Add(-48 * time.Hour)
	var plays []Play
	for i := range 5 {
		plays = append(plays, Play{Artist: "Stereolab", Track: "French Disko", Album: "Transient Random-Noise Bursts",
			StartedAt: base.Add(time.Duration(i) * time.Hour), ImageURL: "https://i.scdn.co/image/x", Source: SourceSpotify})
	}
	plays = append(plays, Play{Artist: "Broadcast", Track: "Pendulum", StartedAt: base.Add(10 * time.Hour), Source: SourceSpotify})
	if _, err := s.AddPlays(ctx, u.ID, plays); err != nil {
		t.Fatal(err)
	}

	artists, err := s.TopArtists(ctx, u.ID, time.Time{}, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(artists) != 2 || artists[0].Name != "Stereolab" || artists[0].Plays != 5 {
		t.Fatalf("TopArtists = %+v", artists)
	}
	albums, err := s.TopAlbums(ctx, u.ID, time.Time{}, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(albums) != 1 || albums[0].ImageURL == "" || albums[0].Artist != "Stereolab" {
		t.Fatalf("TopAlbums = %+v", albums)
	}
	recent, err := s.RecentPlays(ctx, u.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(recent) != 1 || recent[0].Track != "Pendulum" {
		t.Fatalf("RecentPlays = %+v", recent)
	}
	times, err := s.PlayTimes(ctx, u.ID, base.Add(3*time.Hour))
	if err != nil || len(times) != 3 {
		t.Fatalf("PlayTimes = %d, %v; want 3", len(times), err)
	}
}

func TestSessions(t *testing.T) {
	ctx := context.Background()
	s, u := newTestStore(t)
	tok, err := s.CreateSession(ctx, u.ID, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.UserBySession(ctx, tok)
	if err != nil || got.ID != u.ID {
		t.Fatalf("UserBySession = %+v, %v", got, err)
	}
	if err := s.DeleteSession(ctx, tok); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UserBySession(ctx, tok); err != ErrNotFound {
		t.Fatalf("after delete: err = %v, want ErrNotFound", err)
	}
	expired, _ := s.CreateSession(ctx, u.ID, -time.Minute)
	if _, err := s.UserBySession(ctx, expired); err != ErrNotFound {
		t.Fatalf("expired session: err = %v, want ErrNotFound", err)
	}
}

func TestUpsertSpotifyUserKeepsToken(t *testing.T) {
	ctx := context.Background()
	s, u := newTestStore(t)
	again, err := s.UpsertSpotifyUser(ctx, "listener", "New Name", SpotifyToken{AccessToken: "b", RefreshToken: "r2", ExpiresAt: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if again.ID != u.ID || again.APIToken != u.APIToken || again.DisplayName != "New Name" {
		t.Fatalf("re-login changed identity: before %+v after %+v", u, again)
	}
	acct, err := s.SpotifyAccount(ctx, u.ID)
	if err != nil || acct.Token.RefreshToken != "r2" {
		t.Fatalf("SpotifyAccount = %+v, %v", acct, err)
	}
}

func TestDatabaseFileIsOwnerOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "perm.db")
	os.WriteFile(path, nil, 0o644)
	s, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("database mode = %o, want 600", perm)
	}
}

func TestDeleteUserKeepsSharedCatalog(t *testing.T) {
	ctx := context.Background()
	s, a := newTestStore(t)
	b, err := s.UpsertSpotifyUser(ctx, "other", "Other", SpotifyToken{AccessToken: "x", RefreshToken: "y", ExpiresAt: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	when := time.Now().Add(-time.Hour)
	shared := Play{Artist: "Can", Track: "Vitamin C", Album: "Ege Bamyasi", StartedAt: when, Source: SourceSpotify}
	only := Play{Artist: "Neu!", Track: "Hallogallo", Album: "Neu!", StartedAt: when.Add(10 * time.Minute), Source: SourceSpotify}
	if _, err := s.AddPlays(ctx, a.ID, []Play{shared, only}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddPlays(ctx, b.ID, []Play{shared}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateSession(ctx, a.ID, time.Hour); err != nil {
		t.Fatal(err)
	}

	if err := s.DeleteUser(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UserByID(ctx, a.ID); err != ErrNotFound {
		t.Fatalf("user still exists: %v", err)
	}
	if _, err := s.SpotifyAccount(ctx, a.ID); err != ErrNotFound {
		t.Fatalf("spotify tokens still exist: %v", err)
	}
	artists, _ := s.TopArtists(ctx, b.ID, time.Time{}, 10)
	if len(artists) != 1 || artists[0].Name != "Can" {
		t.Fatalf("other user's plays changed: %+v", artists)
	}
	var orphans int
	s.db.QueryRow(`SELECT COUNT(*) FROM artists WHERE name = 'Neu!'`).Scan(&orphans)
	if orphans != 0 {
		t.Fatal("artist used only by the deleted user was kept")
	}
	var sessions int
	s.db.QueryRow(`SELECT COUNT(*) FROM sessions`).Scan(&sessions)
	if sessions != 0 {
		t.Fatal("sessions were kept")
	}
}

func TestReconnectClearsRevocation(t *testing.T) {
	ctx := context.Background()
	s, u := newTestStore(t)
	if err := s.MarkRevoked(ctx, u.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	acct, _ := s.SpotifyAccount(ctx, u.ID)
	if acct.RevokedAt.IsZero() || acct.Token.AccessToken != "" {
		t.Fatalf("after revoke: %+v", acct)
	}
	if _, err := s.UpsertSpotifyUser(ctx, "listener", "Listener", SpotifyToken{AccessToken: "n", RefreshToken: "n", ExpiresAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	acct, _ = s.SpotifyAccount(ctx, u.ID)
	if !acct.RevokedAt.IsZero() {
		t.Fatal("reconnecting did not clear the revocation")
	}
	if n, _ := s.PurgeRevoked(ctx, time.Now().Add(time.Hour)); n != 0 {
		t.Fatal("purged a reconnected account")
	}
}

func TestSearchHistory(t *testing.T) {
	ctx := context.Background()
	s, u := newTestStore(t)
	when := time.Now().Add(-48 * time.Hour)
	var plays []Play
	for i := range 3 {
		plays = append(plays, Play{Artist: "Run The Jewels", Track: "Legend Has It", Album: "Run The Jewels 3", ImageURL: "https://i.scdn.co/image/rtj3",
			SpotifyID: "t-legend", ArtistSpotifyID: "a-rtj", AlbumSpotifyID: "al-rtj3", DurationMs: 205_000,
			StartedAt: when.Add(time.Duration(i) * time.Hour), Source: SourceSpotify})
	}
	plays = append(plays,
		Play{Artist: "Run The Jewels", Track: "Close Your Eyes", StartedAt: when, Source: SourceSpotify},
		Play{Artist: "Lana Del Rey", Track: "100% Legend_ary", StartedAt: when, Source: SourceSpotify},
	)
	if _, err := s.AddPlays(ctx, u.ID, plays); err != nil {
		t.Fatal(err)
	}
	other, _ := s.UpsertSpotifyUser(ctx, "other", "Other", SpotifyToken{AccessToken: "x", RefreshToken: "y", ExpiresAt: time.Now()})
	s.AddPlays(ctx, other.ID, []Play{{Artist: "Run The Jewels", Track: "Only Other Hears This", StartedAt: when, Source: SourceSpotify}})

	cases := map[string][]string{
		"run jewels":      {"Legend Has It", "Close Your Eyes"},
		"LEGEND":          {"Legend Has It", "100% Legend_ary"},
		"jewels legend":   {"Legend Has It"},
		"100%":            {"100% Legend_ary"},
		"_ary":            {"100% Legend_ary"},
		"%":               {"100% Legend_ary"},
		"nothing matches": nil,
		"   ":             nil,
	}
	for q, want := range cases {
		got, err := s.SearchHistory(ctx, u.ID, q, 10)
		if err != nil {
			t.Fatal(err)
		}
		var titles []string
		for _, song := range got {
			titles = append(titles, song.Track)
		}
		if strings.Join(titles, "|") != strings.Join(want, "|") {
			t.Errorf("SearchHistory(%q) = %v, want %v", q, titles, want)
		}
	}

	got, _ := s.SearchHistory(ctx, u.ID, "legend has", 10)
	want := Song{Artist: "Run The Jewels", Track: "Legend Has It", Album: "Run The Jewels 3", ImageURL: "https://i.scdn.co/image/rtj3",
		DurationMs: 205_000, SpotifyID: "t-legend", ArtistSpotifyID: "a-rtj", AlbumSpotifyID: "al-rtj3", Plays: 3}
	if len(got) != 1 || got[0] != want {
		t.Fatalf("result = %+v, want %+v", got, want)
	}
}

func TestNowPlaying(t *testing.T) {
	ctx := context.Background()
	s, u := newTestStore(t)
	now := time.Now()
	np := NowPlaying{
		Song:   Song{Artist: "Cameron Winter", Track: "Nina + Field of Cops", Album: "Live at Carnegie Hall", DurationMs: 240_000},
		Source: SourceSpotify, StartedAt: now.Add(-time.Minute), ExpiresAt: now.Add(3 * time.Minute),
	}
	if err := s.SetNowPlaying(ctx, u.ID, np); err != nil {
		t.Fatal(err)
	}
	got, ok, err := s.CurrentlyPlaying(ctx, u.ID, now)
	if err != nil || !ok || got.Track != np.Track || got.Source != SourceSpotify || !got.StartedAt.Equal(np.StartedAt.Truncate(time.Second)) {
		t.Fatalf("CurrentlyPlaying = %+v, %v, %v", got, ok, err)
	}
	if _, ok, _ := s.CurrentlyPlaying(ctx, u.ID, now.Add(4*time.Minute)); ok {
		t.Fatal("expired track still playing")
	}

	if err := s.ClearNowPlaying(ctx, u.ID, SourceListenBrainz); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.CurrentlyPlaying(ctx, u.ID, now); !ok {
		t.Fatal("clearing another source removed Spotify's track")
	}

	s.AddPlays(ctx, u.ID, []Play{{Artist: "cameron winter", Track: "Nina + Field of Cops", StartedAt: now.Add(-48 * time.Hour), Source: SourceLastfmExport}})
	if _, ok, _ := s.CurrentlyPlaying(ctx, u.ID, now); !ok {
		t.Fatal("an old play of the same track cleared now playing")
	}
	s.AddPlays(ctx, u.ID, []Play{{Artist: "Cameron Winter", Track: "Love Takes Miles", StartedAt: now.Add(-time.Minute), Source: SourceSpotify}})
	if _, ok, _ := s.CurrentlyPlaying(ctx, u.ID, now); !ok {
		t.Fatal("a different track cleared now playing")
	}
	s.AddPlays(ctx, u.ID, []Play{{Artist: "Cameron Winter", Track: "Nina + Field of Cops", StartedAt: now.Add(-time.Minute), Source: SourceSpotify}})
	if _, ok, _ := s.CurrentlyPlaying(ctx, u.ID, now); ok {
		t.Fatal("the finished play did not clear now playing")
	}
}

func TestSpotifyScopeAndNowPlayingFlag(t *testing.T) {
	ctx := context.Background()
	s, u := newTestStore(t)
	tok := SpotifyToken{AccessToken: "a", RefreshToken: "r", ExpiresAt: time.Now(), Scope: "user-read-recently-played user-read-currently-playing"}
	if err := s.SaveSpotifyToken(ctx, u.ID, tok); err != nil {
		t.Fatal(err)
	}
	if err := s.SetSpotifyNowPlaying(ctx, u.ID, true); err != nil {
		t.Fatal(err)
	}
	acct, _ := s.SpotifyAccount(ctx, u.ID)
	if !acct.NowPlaying || !acct.Token.HasScope("user-read-currently-playing") || acct.Token.HasScope("user-read") {
		t.Fatalf("account = %+v", acct)
	}
}

func TestBackup(t *testing.T) {
	ctx := context.Background()
	s, u := newTestStore(t)
	if _, err := s.AddPlays(ctx, u.ID, []Play{{Artist: "Low", Track: "Lullaby", StartedAt: time.Now().Add(-time.Hour), Source: SourceSpotify}}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "backup.db")
	if err := s.Backup(ctx, path); err != nil {
		t.Fatal(err)
	}
	if err := s.Backup(ctx, path); err == nil {
		t.Fatal("overwrote an existing backup")
	}
	info, _ := os.Stat(path)
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("backup mode = %o, want 600", info.Mode().Perm())
	}
	copy, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer copy.Close()
	if n, _ := copy.PlayCount(ctx, u.ID, time.Time{}); n != 1 {
		t.Fatalf("backup has %d plays, want 1", n)
	}
}
