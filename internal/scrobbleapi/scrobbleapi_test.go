package scrobbleapi

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/joshfinnie/reprise/internal/store"
)

func setup(t *testing.T) (*httptest.Server, *store.Store, store.User) {
	t.Helper()
	ctx := context.Background()
	s, err := store.Open(ctx, filepath.Join(t.TempDir(), "api.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	u, err := s.UpsertSpotifyUser(ctx, "listener", "Listener", store.SpotifyToken{AccessToken: "a", RefreshToken: "r", ExpiresAt: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	(&API{Store: s, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}).Register(mux)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, s, u
}

func count(t *testing.T, s *store.Store, u store.User) int {
	n, err := s.PlayCount(context.Background(), u.ID, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestListenBrainz(t *testing.T) {
	srv, s, u := setup(t)

	req, _ := http.NewRequest("GET", srv.URL+ListenBrainzPrefix+"/1/validate-token", nil)
	req.Header.Set("Authorization", "Token "+u.APIToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var v map[string]any
	json.NewDecoder(resp.Body).Decode(&v)
	resp.Body.Close()
	if v["valid"] != true || v["user_name"] != "listener" {
		t.Fatalf("validate-token = %v", v)
	}

	ts := time.Now().Add(-time.Hour).Unix()
	body := `{"listen_type":"import","payload":[
		{"listened_at":` + itoa(ts) + `,"track_metadata":{"artist_name":"Slowdive","track_name":"Alison","release_name":"Souvlaki","additional_info":{"duration_ms":231000,"spotify_id":"https://open.spotify.com/track/xyz"}}},
		{"listened_at":` + itoa(ts+300) + `,"track_metadata":{"artist_name":"Slowdive","track_name":"Machine Gun"}}]}`
	for range 2 {
		status := post(t, srv.URL+ListenBrainzPrefix+"/1/submit-listens", "Token "+u.APIToken, "application/json", body)
		if status != http.StatusOK {
			t.Fatalf("submit-listens status %d", status)
		}
	}
	if n := count(t, s, u); n != 2 {
		t.Fatalf("stored %d plays after duplicate submits, want 2", n)
	}

	if status := post(t, srv.URL+ListenBrainzPrefix+"/1/submit-listens", "Token wrong", "application/json", body); status != http.StatusUnauthorized {
		t.Fatalf("bad token status %d, want 401", status)
	}
	if status := post(t, srv.URL+ListenBrainzPrefix+"/1/submit-listens", "Token "+u.APIToken, "application/json",
		`{"listen_type":"playing_now","payload":[{"track_metadata":{"artist_name":"a","track_name":"b"}}]}`); status != http.StatusOK {
		t.Fatalf("playing_now status %d", status)
	}
	if status := post(t, srv.URL+ListenBrainzPrefix+"/1/submit-listens", "Token "+u.APIToken, "application/json",
		`{"listen_type":"single","payload":[{"listened_at":1,"track_metadata":{"artist_name":"","track_name":"b"}}]}`); status != http.StatusBadRequest {
		t.Fatalf("invalid listen status %d, want 400", status)
	}
}

func TestAudioscrobbler(t *testing.T) {
	srv, s, u := setup(t)
	endpoint := srv.URL + AudioscrobblerPath

	form := func(v url.Values) (int, string) {
		resp, err := http.PostForm(endpoint, v)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}

	status, body := form(url.Values{"method": {"auth.getMobileSession"}, "username": {"listener"}, "password": {u.APIToken}, "format": {"json"}})
	if status != 200 || !strings.Contains(body, `"key":"`+u.APIToken+`"`) {
		t.Fatalf("getMobileSession: %d %s", status, body)
	}
	authToken := md5hex("listener" + md5hex(u.APIToken))
	status, body = form(url.Values{"method": {"auth.getMobileSession"}, "username": {"listener"}, "authToken": {authToken}})
	if status != 200 || !strings.Contains(body, "<key>"+u.APIToken+"</key>") {
		t.Fatalf("getMobileSession authToken XML: %d %s", status, body)
	}
	status, body = form(url.Values{"method": {"auth.getMobileSession"}, "username": {"listener"}, "password": {"nope"}})
	if status != 403 || !strings.Contains(body, `code="4"`) {
		t.Fatalf("bad password: %d %s", status, body)
	}

	ts := time.Now().Add(-2 * time.Hour).Unix()
	status, body = form(url.Values{
		"method": {"track.scrobble"}, "sk": {u.APIToken}, "format": {"json"},
		"artist[0]": {"Cocteau Twins"}, "track[0]": {"Heaven or Las Vegas"}, "timestamp[0]": {itoa(ts)}, "duration[0]": {"296"},
		"artist[1]": {"Cocteau Twins"}, "track[1]": {"Cherry-coloured Funk"}, "timestamp[1]": {itoa(ts + 300)},
		"artist[2]": {"Cocteau Twins"}, "track[2]": {""}, "timestamp[2]": {itoa(ts + 600)},
	})
	if status != 200 || !strings.Contains(body, `"accepted":2`) || !strings.Contains(body, `"ignored":1`) {
		t.Fatalf("batch scrobble: %d %s", status, body)
	}
	status, body = form(url.Values{"method": {"track.scrobble"}, "sk": {u.APIToken},
		"artist": {"Lush"}, "track": {"Sweetness and Light"}, "timestamp": {itoa(ts + 900)}})
	if status != 200 || !strings.Contains(body, `<scrobbles accepted="1" ignored="0">`) {
		t.Fatalf("single scrobble XML: %d %s", status, body)
	}
	if n := count(t, s, u); n != 3 {
		t.Fatalf("stored %d plays, want 3", n)
	}

	status, body = form(url.Values{"method": {"track.updateNowPlaying"}, "sk": {u.APIToken}, "artist": {"Lush"}, "track": {"De-Luxe"}})
	if status != 200 || !strings.Contains(body, `status="ok"`) {
		t.Fatalf("updateNowPlaying: %d %s", status, body)
	}
	status, body = form(url.Values{"method": {"track.scrobble"}, "sk": {"bad"}, "artist": {"x"}, "track": {"y"}, "timestamp": {itoa(ts)}})
	if status != 403 || !strings.Contains(body, `code="9"`) {
		t.Fatalf("bad session: %d %s", status, body)
	}
	status, _ = form(url.Values{"method": {"user.getInfo"}})
	if status != 400 {
		t.Fatalf("unknown method status %d", status)
	}
}

func post(t *testing.T, u, auth, contentType, body string) int {
	t.Helper()
	req, _ := http.NewRequest("POST", u, strings.NewReader(body))
	req.Header.Set("Authorization", auth)
	req.Header.Set("Content-Type", contentType)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func TestNowPlayingReports(t *testing.T) {
	srv, s, u := setup(t)
	ctx := context.Background()
	lb := func(body string) int {
		return post(t, srv.URL+ListenBrainzPrefix+"/1/submit-listens", "Token "+u.APIToken, "application/json", body)
	}
	playing := func() (store.NowPlaying, bool) {
		np, ok, err := s.CurrentlyPlaying(ctx, u.ID, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		return np, ok
	}

	if status := lb(`{"listen_type":"playing_now","payload":[{"track_metadata":{"artist_name":"Slowdive","track_name":"Alison","release_name":"Souvlaki","additional_info":{"duration_ms":231000,"spotify_id":"https://open.spotify.com/track/6tQaUYJfMuEkgrGPg1OVcv"}}}]}`); status != 200 {
		t.Fatalf("playing_now status %d", status)
	}
	np, ok := playing()
	if !ok || np.Track != "Alison" || np.Album != "Souvlaki" || np.SpotifyID != "6tQaUYJfMuEkgrGPg1OVcv" || np.Source != store.SourceListenBrainz ||
		np.ExpiresAt.Sub(np.StartedAt) != 231*time.Second+30*time.Second {
		t.Fatalf("now playing = %+v, %v", np, ok)
	}
	if status := lb(`{"listen_type":"playing_now","payload":[{"track_metadata":{"artist_name":"","track_name":"Alison"}}]}`); status != 400 {
		t.Fatalf("playing_now without artist: %d", status)
	}
	if status := lb(`{"listen_type":"single","payload":[{"listened_at":` + itoa(time.Now().Unix()) + `,"track_metadata":{"artist_name":"Slowdive","track_name":"Alison"}}]}`); status != 200 {
		t.Fatalf("single status %d", status)
	}
	if _, ok := playing(); ok {
		t.Fatal("scrobbling the playing track did not clear it")
	}

	resp, err := http.PostForm(srv.URL+AudioscrobblerPath, url.Values{"method": {"track.updateNowPlaying"}, "sk": {u.APIToken},
		"artist": {"Lush"}, "track": {"De-Luxe"}, "album": {"Gala"}, "duration": {"200"}})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if np, ok := playing(); !ok || np.Track != "De-Luxe" || np.Source != store.SourceAudioscrobble || np.ExpiresAt.Sub(np.StartedAt) != 230*time.Second {
		t.Fatalf("updateNowPlaying stored %+v, %v", np, ok)
	}
}
