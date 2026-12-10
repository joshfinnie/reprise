package scrobbleapi

import (
	"crypto/md5"
	"crypto/subtle"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/joshfinnie/reprise/internal/store"
)

// Last.fm API error codes.
const (
	errInvalidMethod     = 3
	errAuthFailed        = 4
	errInvalidParameters = 6
	errInvalidSession    = 9
	errServiceOffline    = 11
	maxScrobblesPerBatch = 50
)

type lfmError struct {
	code    int
	message string
}

// audioscrobbler implements the subset of the Last.fm 2.0 API that
// scrobbling clients use. The session key is the user's API token, and
// request signatures are not checked because the shared secret is public
// in every client that supports custom servers.
func (a *API) audioscrobbler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost && r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET, POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	asJSON := r.Form.Get("format") == "json"

	var (
		body any
		e    *lfmError
	)
	switch r.Form.Get("method") {
	case "auth.getMobileSession":
		body, e = a.lfmMobileSession(r)
	case "track.scrobble":
		body, e = a.lfmScrobble(r)
	case "track.updateNowPlaying":
		body, e = a.lfmNowPlaying(r)
	default:
		e = &lfmError{errInvalidMethod, "Invalid Method - No method with that name in this package"}
	}
	if e != nil {
		writeLfmError(w, asJSON, e)
		return
	}
	writeLfm(w, asJSON, body)
}

func (a *API) lfmMobileSession(r *http.Request) (any, *lfmError) {
	username := r.Form.Get("username")
	u, err := a.Store.UserByUsername(r.Context(), username)
	if errors.Is(err, store.ErrNotFound) {
		return nil, &lfmError{errAuthFailed, "Authentication Failed - You do not have permissions to access the service"}
	}
	if err != nil {
		return nil, &lfmError{errServiceOffline, "Service Offline"}
	}
	if !checkMobileCredentials(u, r.Form.Get("password"), r.Form.Get("authToken")) {
		return nil, &lfmError{errAuthFailed, "Authentication Failed - You do not have permissions to access the service"}
	}
	return lfmSession{Name: u.Username, Key: u.APIToken, Subscriber: 0}, nil
}

func checkMobileCredentials(u store.User, password, authToken string) bool {
	if password != "" {
		return subtle.ConstantTimeCompare([]byte(password), []byte(u.APIToken)) == 1
	}
	if authToken != "" {
		want := md5hex(u.Username + md5hex(u.APIToken))
		return subtle.ConstantTimeCompare([]byte(strings.ToLower(authToken)), []byte(want)) == 1
	}
	return false
}

func md5hex(s string) string {
	sum := md5.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}

func (a *API) lfmUser(r *http.Request) (store.User, *lfmError) {
	u, err := a.Store.UserByAPIToken(r.Context(), r.Form.Get("sk"))
	if errors.Is(err, store.ErrNotFound) {
		return store.User{}, &lfmError{errInvalidSession, "Invalid session key - Please re-authenticate"}
	}
	if err != nil {
		return store.User{}, &lfmError{errServiceOffline, "Service Offline"}
	}
	return u, nil
}

func (a *API) lfmScrobble(r *http.Request) (any, *lfmError) {
	u, e := a.lfmUser(r)
	if e != nil {
		return nil, e
	}
	var plays []store.Play
	ignored := 0
	for i := 0; i < maxScrobblesPerBatch; i++ {
		suffix := fmt.Sprintf("[%d]", i)
		if i == 0 && r.Form.Get("artist[0]") == "" {
			suffix = ""
		}
		artist := r.Form.Get("artist" + suffix)
		if artist == "" {
			break
		}
		ts, err := strconv.ParseInt(r.Form.Get("timestamp"+suffix), 10, 64)
		if err != nil {
			return nil, &lfmError{errInvalidParameters, "Invalid parameters - timestamp" + suffix + " is required"}
		}
		duration, _ := strconv.ParseInt(r.Form.Get("duration"+suffix), 10, 64)
		p := store.Play{
			Artist:     artist,
			Track:      r.Form.Get("track" + suffix),
			Album:      r.Form.Get("album" + suffix),
			StartedAt:  time.Unix(ts, 0),
			DurationMs: duration * 1000,
			Source:     store.SourceAudioscrobble,
		}
		if p.Validate() != nil {
			ignored++
			continue
		}
		plays = append(plays, p)
		if suffix == "" {
			break
		}
	}
	if len(plays) == 0 && ignored == 0 {
		return nil, &lfmError{errInvalidParameters, "Invalid parameters - artist, track and timestamp are required"}
	}
	if _, err := a.Store.AddPlays(r.Context(), u.ID, plays); err != nil {
		a.Log.Error("audioscrobbler scrobble", "user", u.ID, "err", err)
		return nil, &lfmError{errServiceOffline, "Service Offline"}
	}
	return lfmScrobbles{Accepted: len(plays), Ignored: ignored}, nil
}

func (a *API) lfmNowPlaying(r *http.Request) (any, *lfmError) {
	u, e := a.lfmUser(r)
	if e != nil {
		return nil, e
	}
	duration, _ := strconv.ParseInt(r.Form.Get("duration"), 10, 64)
	np := nowPlaying(store.Song{
		Artist:     r.Form.Get("artist"),
		Track:      r.Form.Get("track"),
		Album:      r.Form.Get("album"),
		DurationMs: duration * 1000,
	}, store.SourceAudioscrobble)
	if np.Artist == "" || np.Track == "" {
		return nil, &lfmError{errInvalidParameters, "Invalid parameters - artist and track are required"}
	}
	if err := a.Store.SetNowPlaying(r.Context(), u.ID, np); err != nil {
		a.Log.Error("audioscrobbler now playing", "user", u.ID, "err", err)
		return nil, &lfmError{errServiceOffline, "Service Offline"}
	}
	return lfmNowPlaying{
		Artist: r.Form.Get("artist"),
		Track:  r.Form.Get("track"),
		Album:  r.Form.Get("album"),
	}, nil
}

type lfmSession struct {
	XMLName    xml.Name `xml:"session" json:"-"`
	Name       string   `xml:"name" json:"name"`
	Key        string   `xml:"key" json:"key"`
	Subscriber int      `xml:"subscriber" json:"subscriber"`
}

type lfmScrobbles struct {
	XMLName  xml.Name `xml:"scrobbles"`
	Accepted int      `xml:"accepted,attr"`
	Ignored  int      `xml:"ignored,attr"`
}

type lfmNowPlaying struct {
	XMLName xml.Name `xml:"nowplaying" json:"-"`
	Artist  string   `xml:"artist" json:"artist"`
	Track   string   `xml:"track" json:"track"`
	Album   string   `xml:"album" json:"album"`
}

func writeLfm(w http.ResponseWriter, asJSON bool, body any) {
	if asJSON {
		var payload any
		switch b := body.(type) {
		case lfmSession:
			payload = map[string]any{"session": b}
		case lfmScrobbles:
			payload = map[string]any{"scrobbles": map[string]any{
				"@attr": map[string]int{"accepted": b.Accepted, "ignored": b.Ignored},
			}}
		case lfmNowPlaying:
			payload = map[string]any{"nowplaying": b}
		}
		writeJSON(w, http.StatusOK, payload)
		return
	}
	w.Header().Set("Content-Type", "text/xml; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	fmt.Fprint(w, xml.Header)
	xml.NewEncoder(w).Encode(struct {
		XMLName xml.Name `xml:"lfm"`
		Status  string   `xml:"status,attr"`
		Body    any
	}{Status: "ok", Body: body})
}

func writeLfmError(w http.ResponseWriter, asJSON bool, e *lfmError) {
	status := http.StatusBadRequest
	switch e.code {
	case errAuthFailed, errInvalidSession:
		status = http.StatusForbidden
	case errServiceOffline:
		status = http.StatusServiceUnavailable
	}
	if asJSON {
		writeJSON(w, status, map[string]any{"error": e.code, "message": e.message})
		return
	}
	w.Header().Set("Content-Type", "text/xml; charset=utf-8")
	w.WriteHeader(status)
	fmt.Fprint(w, xml.Header)
	xml.NewEncoder(w).Encode(lfmFailure{Status: "failed", Error: lfmErrorBody{Code: e.code, Message: e.message}})
}

type lfmErrorBody struct {
	Code    int    `xml:"code,attr"`
	Message string `xml:",chardata"`
}

type lfmFailure struct {
	XMLName xml.Name     `xml:"lfm"`
	Status  string       `xml:"status,attr"`
	Error   lfmErrorBody `xml:"error"`
}
