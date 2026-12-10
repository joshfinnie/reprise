package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/joshfinnie/reprise/internal/poller"
	"github.com/joshfinnie/reprise/internal/store"
)

const (
	searchLimit    = 8
	searchCacheTTL = 10 * time.Minute
	searchCacheMax = 256
	maxFieldLength = 300
	timeInputValue = "2006-01-02T15:04"
)

var spotifyIDPattern = regexp.MustCompile(`^[0-9A-Za-z]{22}$`)

// searchCache keeps recent Spotify search results, which are the same for
// every user, so retyping or backspacing does not spend Spotify quota.
type searchCache struct {
	mu      sync.Mutex
	entries map[string]cachedSearch
}

type cachedSearch struct {
	at    time.Time
	songs []store.Song
}

func (c *searchCache) get(key string, now time.Time) ([]store.Song, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[key]
	if !ok || now.Sub(e.at) > searchCacheTTL {
		return nil, false
	}
	return e.songs, true
}

func (c *searchCache) put(key string, songs []store.Song, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = map[string]cachedSearch{}
	}
	if len(c.entries) >= searchCacheMax {
		oldest := ""
		for k, e := range c.entries {
			if oldest == "" || e.at.Before(c.entries[oldest].at) {
				oldest = k
			}
		}
		delete(c.entries, oldest)
	}
	c.entries[key] = cachedSearch{at: now, songs: songs}
}

type songJSON struct {
	Artist          string `json:"artist"`
	Track           string `json:"track"`
	Album           string `json:"album"`
	ImageURL        string `json:"image_url"`
	DurationMs      int64  `json:"duration_ms"`
	SpotifyID       string `json:"spotify_id"`
	ArtistSpotifyID string `json:"artist_spotify_id"`
	AlbumSpotifyID  string `json:"album_spotify_id"`
	Plays           int    `json:"plays"`
}

type searchResponse struct {
	History []songJSON `json:"history"`
	Spotify []songJSON `json:"spotify"`
	Note    string     `json:"note,omitempty"`
}

func toJSON(songs []store.Song) []songJSON {
	out := make([]songJSON, 0, len(songs))
	for _, s := range songs {
		out = append(out, songJSON(s))
	}
	return out
}

// searchSongs answers the Add a play search box: matches from the user's own
// history first, which are free, then Spotify's catalog.
func (s *Server) searchSongs(w http.ResponseWriter, r *http.Request, u store.User) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	resp := searchResponse{History: []songJSON{}, Spotify: []songJSON{}}
	if len([]rune(q)) >= 2 && len(q) <= maxFieldLength {
		history, err := s.store.SearchHistory(r.Context(), u.ID, q, searchLimit)
		if err != nil {
			s.log.Error("search history", "err", err)
		}
		resp.History = toJSON(history)
		catalog, note := s.searchSpotify(r.Context(), u.ID, q)
		resp.Spotify, resp.Note = toJSON(catalog), note
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "private, max-age=60")
	json.NewEncoder(w).Encode(resp)
}

func (s *Server) searchSpotify(ctx context.Context, userID int64, q string) ([]store.Song, string) {
	key := store.Key(q)
	now := time.Now()
	if songs, ok := s.searches.get(key, now); ok {
		return songs, ""
	}
	var songs []store.Song
	err := s.poller.WithToken(ctx, userID, func(token string) error {
		var err error
		songs, err = s.spotify.SearchTracks(ctx, token, q, searchLimit)
		return err
	})
	switch {
	case err == nil:
		s.searches.put(key, songs, now)
		return songs, ""
	case errors.Is(err, poller.ErrPaused):
		return nil, "Spotify search is paused until " + s.poller.BlockedUntil().Format("3:04 PM") + " because this app reached Spotify's request limit. You can still type the details yourself."
	case ctx.Err() != nil:
		return nil, ""
	}
	s.log.Warn("spotify search", "err", err)
	return nil, "Spotify search isn't working right now. You can still type the details yourself."
}

type addData struct {
	Form       addForm
	Now        string
	Notice     string
	Error      string
	Recent     []recentRow
	NowPlaying *nowRow
}

type addForm struct {
	Artist          string
	Track           string
	Album           string
	ImageURL        string
	DurationMs      int64
	SpotifyID       string
	ArtistSpotifyID string
	AlbumSpotifyID  string
	When            string
	At              string
}

func (s *Server) addPage(w http.ResponseWriter, r *http.Request, u store.User) {
	d := addData{Form: addForm{When: "now"}}
	if track, artist := r.URL.Query().Get("added"), r.URL.Query().Get("by"); track != "" && artist != "" {
		d.Notice = "Added “" + track + "” by " + artist + "."
	}
	s.renderAdd(w, r, u, http.StatusOK, d)
}

func (s *Server) renderAdd(w http.ResponseWriter, r *http.Request, u store.User, status int, d addData) {
	loc := u.Location()
	d.Now = time.Now().In(loc).Format(timeInputValue)
	if d.Form.At == "" {
		d.Form.At = d.Now
	}
	recent, err := s.recentRows(r.Context(), u, 8)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	d.Recent = recent
	d.NowPlaying = s.nowPlaying(r.Context(), u.ID)
	s.render(w, status, "add", page{Title: "Add a play", User: &u, Data: d})
}

// addPlay records a play the user enters by hand. Details picked from search
// arrive in hidden fields; anything that doesn't look like real Spotify data
// is dropped rather than stored.
func (s *Server) addPlay(w http.ResponseWriter, r *http.Request, u store.User) {
	f := addForm{
		Artist:          field(r, "artist"),
		Track:           field(r, "track"),
		Album:           field(r, "album"),
		SpotifyID:       spotifyID(r.FormValue("spotify_id")),
		ArtistSpotifyID: spotifyID(r.FormValue("artist_spotify_id")),
		AlbumSpotifyID:  spotifyID(r.FormValue("album_spotify_id")),
		When:            r.FormValue("when"),
		At:              r.FormValue("at"),
	}
	if img := r.FormValue("image_url"); strings.HasPrefix(img, "https://i.scdn.co/image/") && len(img) < 200 {
		f.ImageURL = img
	}
	if ms, err := strconv.ParseInt(r.FormValue("duration_ms"), 10, 64); err == nil && ms > 0 && ms < int64(6*time.Hour/time.Millisecond) {
		f.DurationMs = ms
	}
	if f.When != "earlier" {
		f.When = "now"
	}
	fail := func(msg string) {
		s.renderAdd(w, r, u, http.StatusBadRequest, addData{Form: f, Error: msg})
	}
	if f.Artist == "" || f.Track == "" {
		fail("Enter an artist and a track, or pick a song from the search results.")
		return
	}
	loc := u.Location()
	now := time.Now()
	started := now
	if f.When == "earlier" {
		at, err := time.ParseInLocation(timeInputValue, f.At, loc)
		if err != nil {
			fail("Enter when you listened, as a date and time.")
			return
		}
		if at.After(now.Add(time.Minute)) {
			fail("That time is in the future. Pick a time you already listened.")
			return
		}
		started = at
	}
	added, err := s.store.AddPlays(r.Context(), u.ID, []store.Play{{
		Artist:          f.Artist,
		Track:           f.Track,
		Album:           f.Album,
		StartedAt:       started,
		DurationMs:      f.DurationMs,
		SpotifyID:       f.SpotifyID,
		ArtistSpotifyID: f.ArtistSpotifyID,
		AlbumSpotifyID:  f.AlbumSpotifyID,
		ImageURL:        f.ImageURL,
		Source:          store.SourceManual,
	}})
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if added == 0 {
		fail("“" + f.Track + "” is already saved at " + started.In(loc).Format("3:04 PM on Jan 2") + ".")
		return
	}
	http.Redirect(w, r, "/add?"+url.Values{"added": {f.Track}, "by": {f.Artist}}.Encode(), http.StatusSeeOther)
}

func field(r *http.Request, name string) string {
	v := strings.Join(strings.Fields(r.FormValue(name)), " ")
	if len(v) > maxFieldLength {
		v = v[:maxFieldLength]
	}
	return v
}

func spotifyID(v string) string {
	if spotifyIDPattern.MatchString(v) {
		return v
	}
	return ""
}
