package web

import (
	"context"
	"net/http"
	"time"

	"github.com/joshfinnie/reprise/internal/spotify"
	"github.com/joshfinnie/reprise/internal/store"
)

// nowRow is the "playing now" line above the recently played list.
type nowRow struct {
	Track, Artist, Album          string
	TrackURL, ArtistURL, AlbumURL string
}

func openSpotify(kind, id string) string {
	if id == "" {
		return ""
	}
	return "https://open.spotify.com/" + kind + "/" + id
}

func (s *Server) nowPlaying(ctx context.Context, userID int64) *nowRow {
	np, ok, err := s.store.CurrentlyPlaying(ctx, userID, time.Now())
	if err != nil {
		s.log.Error("load now playing", "user", userID, "err", err)
		return nil
	}
	if !ok {
		return nil
	}
	return &nowRow{
		Track:     np.Track,
		Artist:    np.Artist,
		Album:     np.Album,
		TrackURL:  openSpotify("track", np.SpotifyID),
		ArtistURL: openSpotify("artist", np.ArtistSpotifyID),
		AlbumURL:  openSpotify("album", np.AlbumSpotifyID),
	}
}

// nowPlayingFragment returns just the "playing now" line, which the
// dashboard swaps in every so often so it stays current without a reload.
func (s *Server) nowPlayingFragment(w http.ResponseWriter, r *http.Request, u store.User) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if err := s.pages["dashboard"].ExecuteTemplate(w, "now-playing", s.nowPlaying(r.Context(), u.ID)); err != nil {
		s.log.Error("render now playing", "err", err)
	}
}

// setSpotifyNowPlaying turns showing what's playing on Spotify on or off.
// Turning it on without Spotify's permission sends the listener through
// Spotify sign-in to grant it; the setting stays on, waiting for it.
func (s *Server) setSpotifyNowPlaying(w http.ResponseWriter, r *http.Request, u store.User) {
	on := r.FormValue("on") == "1"
	acct, err := s.store.SpotifyAccount(r.Context(), u.ID)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if err := s.store.SetSpotifyNowPlaying(r.Context(), u.ID, on); err != nil {
		s.serverError(w, r, err)
		return
	}
	if !on {
		if err := s.store.ClearNowPlaying(r.Context(), u.ID, store.SourceSpotify); err != nil {
			s.serverError(w, r, err)
			return
		}
		http.Redirect(w, r, "/settings?saved=now-playing-off#now-playing", http.StatusSeeOther)
		return
	}
	if !acct.Token.HasScope(spotify.ScopeCurrentlyPlaying) {
		http.Redirect(w, r, "/auth/login?scope=now-playing", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/settings?saved=now-playing#now-playing", http.StatusSeeOther)
}
