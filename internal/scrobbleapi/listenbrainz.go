// Package scrobbleapi accepts plays from other players using the
// ListenBrainz and Last.fm (Audioscrobbler 2.0) submission protocols.
package scrobbleapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/joshfinnie/reprise/internal/store"
)

const (
	ListenBrainzPrefix  = "/apis/listenbrainz"
	AudioscrobblerPath  = "/apis/audioscrobbler/2.0/"
	maxListensPerSubmit = 1000
	maxBodyBytes        = 10 << 20
)

type API struct {
	Store *store.Store
	Log   *slog.Logger
}

func (a *API) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET "+ListenBrainzPrefix+"/1/validate-token", a.lbValidateToken)
	mux.HandleFunc("POST "+ListenBrainzPrefix+"/1/submit-listens", a.lbSubmitListens)
	mux.HandleFunc(AudioscrobblerPath, a.audioscrobbler)
	mux.HandleFunc(strings.TrimSuffix(AudioscrobblerPath, "/"), a.audioscrobbler)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func lbError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"code": status, "error": msg})
}

func (a *API) lbUser(r *http.Request) (store.User, error) {
	token := r.URL.Query().Get("token")
	if h := r.Header.Get("Authorization"); h != "" {
		scheme, value, _ := strings.Cut(h, " ")
		if strings.EqualFold(scheme, "Token") || strings.EqualFold(scheme, "Bearer") {
			token = strings.TrimSpace(value)
		}
	}
	return a.Store.UserByAPIToken(r.Context(), token)
}

func (a *API) lbValidateToken(w http.ResponseWriter, r *http.Request) {
	u, err := a.lbUser(r)
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusOK, map[string]any{"code": 200, "message": "Token invalid.", "valid": false})
		return
	}
	if err != nil {
		lbError(w, http.StatusInternalServerError, "could not validate token")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"code": 200, "message": "Token valid.", "valid": true, "user_name": u.Username})
}

type lbSubmission struct {
	ListenType string `json:"listen_type"`
	Payload    []struct {
		ListenedAt    *int64 `json:"listened_at"`
		TrackMetadata struct {
			ArtistName     string         `json:"artist_name"`
			TrackName      string         `json:"track_name"`
			ReleaseName    string         `json:"release_name"`
			AdditionalInfo map[string]any `json:"additional_info"`
		} `json:"track_metadata"`
	} `json:"payload"`
}

func (a *API) lbSubmitListens(w http.ResponseWriter, r *http.Request) {
	u, err := a.lbUser(r)
	if err != nil {
		lbError(w, http.StatusUnauthorized, "Invalid authorization token.")
		return
	}
	var sub lbSubmission
	if err := json.NewDecoder(io.LimitReader(r.Body, maxBodyBytes)).Decode(&sub); err != nil {
		lbError(w, http.StatusBadRequest, "Invalid JSON document submitted.")
		return
	}
	switch sub.ListenType {
	case "playing_now":
		if len(sub.Payload) != 1 {
			lbError(w, http.StatusBadRequest, "playing_now must contain exactly one listen.")
			return
		}
		md := sub.Payload[0].TrackMetadata
		np := nowPlaying(store.Song{
			Artist:     md.ArtistName,
			Track:      md.TrackName,
			Album:      md.ReleaseName,
			DurationMs: durationMs(md.AdditionalInfo),
			SpotifyID:  spotifyID(md.AdditionalInfo),
		}, store.SourceListenBrainz)
		if np.Artist == "" || np.Track == "" {
			lbError(w, http.StatusBadRequest, "playing_now needs artist_name and track_name.")
			return
		}
		if err := a.Store.SetNowPlaying(r.Context(), u.ID, np); err != nil {
			a.Log.Error("listenbrainz playing now", "user", u.ID, "err", err)
			lbError(w, http.StatusInternalServerError, "Could not store the playing track.")
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
		return
	case "single", "import":
	default:
		lbError(w, http.StatusBadRequest, "JSON document must contain listen_type: single, import, or playing_now.")
		return
	}
	if len(sub.Payload) == 0 || len(sub.Payload) > maxListensPerSubmit {
		lbError(w, http.StatusBadRequest, fmt.Sprintf("payload must contain between 1 and %d listens.", maxListensPerSubmit))
		return
	}
	plays := make([]store.Play, 0, len(sub.Payload))
	for i, l := range sub.Payload {
		if l.ListenedAt == nil {
			lbError(w, http.StatusBadRequest, fmt.Sprintf("listen %d is missing listened_at.", i))
			return
		}
		md := l.TrackMetadata
		p := store.Play{
			Artist:     md.ArtistName,
			Track:      md.TrackName,
			Album:      md.ReleaseName,
			StartedAt:  time.Unix(*l.ListenedAt, 0),
			DurationMs: durationMs(md.AdditionalInfo),
			SpotifyID:  spotifyID(md.AdditionalInfo),
			Source:     store.SourceListenBrainz,
		}
		if err := p.Validate(); err != nil {
			lbError(w, http.StatusBadRequest, fmt.Sprintf("listen %d: %s.", i, err))
			return
		}
		plays = append(plays, p)
	}
	added, err := a.Store.AddPlays(r.Context(), u.ID, plays)
	if err != nil {
		a.Log.Error("listenbrainz submit", "user", u.ID, "err", err)
		lbError(w, http.StatusInternalServerError, "Could not store listens.")
		return
	}
	a.Log.Info("listenbrainz submit", "user", u.ID, "received", len(plays), "added", added)
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func durationMs(info map[string]any) int64 {
	if v, ok := info["duration_ms"].(float64); ok && v > 0 {
		return int64(v)
	}
	if v, ok := info["duration"].(float64); ok && v > 0 {
		return int64(v * 1000)
	}
	return 0
}

func spotifyID(info map[string]any) string {
	v, _ := info["spotify_id"].(string)
	if i := strings.LastIndex(v, "/track/"); i >= 0 {
		v = v[i+len("/track/"):]
	}
	v, _, _ = strings.Cut(v, "?")
	return strings.TrimPrefix(v, "spotify:track:")
}

// defaultNowPlaying is how long a track reported without a length keeps
// showing as playing.
const defaultNowPlaying = 10 * time.Minute

// nowPlaying turns a player's "playing now" report into a now-playing track
// that expires shortly after the song would end.
func nowPlaying(song store.Song, source string) store.NowPlaying {
	song.Artist = strings.TrimSpace(song.Artist)
	song.Track = strings.TrimSpace(song.Track)
	if !spotifyIDPattern.MatchString(song.SpotifyID) {
		song.SpotifyID = ""
	}
	now := time.Now()
	length := defaultNowPlaying
	if song.DurationMs > 0 && song.DurationMs < int64(3*time.Hour/time.Millisecond) {
		length = time.Duration(song.DurationMs)*time.Millisecond + 30*time.Second
	}
	return store.NowPlaying{Song: song, Source: source, StartedAt: now, ExpiresAt: now.Add(length)}
}

var spotifyIDPattern = regexp.MustCompile(`^[0-9A-Za-z]{22}$`)
