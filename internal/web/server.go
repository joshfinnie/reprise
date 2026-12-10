// Package web serves the Reprise UI: Spotify sign-in, listening stats,
// settings, and history import.
package web

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"html/template"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/joshfinnie/reprise/internal/config"
	"github.com/joshfinnie/reprise/internal/scrobbleapi"
	"github.com/joshfinnie/reprise/internal/spotify"
	"github.com/joshfinnie/reprise/internal/store"
)

//go:embed templates/*.html
var templateFS embed.FS

//go:embed static
var staticFS embed.FS

const (
	sessionCookie = "reprise_session"
	stateCookie   = "reprise_oauth_state"
	sessionTTL    = 90 * 24 * time.Hour
)

type Poller interface {
	Trigger()
	BlockedUntil() time.Time
	WithToken(ctx context.Context, userID int64, fn func(accessToken string) error) error
}

type Server struct {
	cfg      config.Config
	store    *store.Store
	spotify  *spotify.Client
	poller   Poller
	log      *slog.Logger
	pages    map[string]*template.Template
	assets   map[string]string
	searches searchCache
}

func New(cfg config.Config, s *store.Store, sp *spotify.Client, p Poller, log *slog.Logger) (*Server, error) {
	assets, err := hashAssets()
	if err != nil {
		return nil, err
	}
	pages, err := parseTemplates(assets)
	if err != nil {
		return nil, err
	}
	return &Server{cfg: cfg, store: s, spotify: sp, poller: p, log: log, pages: pages, assets: assets}, nil
}

// hashAssets fingerprints every static file so pages can link to
// /static/name?v=hash. A new build changes the URL of any file that changed,
// so browsers never pair new HTML with an old stylesheet or script.
func hashAssets() (map[string]string, error) {
	assets := map[string]string{}
	err := fs.WalkDir(staticFS, "static", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(staticFS, name)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(b)
		assets[strings.TrimPrefix(name, "static/")] = hex.EncodeToString(sum[:6])
		return nil
	})
	return assets, err
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	static, _ := fs.Sub(staticFS, "static")
	mux.Handle("GET /static/", s.cacheAssets(http.StripPrefix("/static/", http.FileServerFS(static))))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok")) })

	mux.HandleFunc("GET /{$}", s.home)
	mux.HandleFunc("GET /auth/login", s.login)
	mux.HandleFunc("GET /auth/callback", s.callback)
	mux.HandleFunc("POST /auth/logout", s.logout)
	mux.HandleFunc("GET /add", s.requireUser(s.addPage))
	mux.HandleFunc("GET /add/search", s.requireUser(s.searchSongs))
	mux.HandleFunc("POST /add", s.requireUser(s.addPlay))
	mux.HandleFunc("GET /now-playing", s.requireUser(s.nowPlayingFragment))
	mux.HandleFunc("POST /settings/now-playing", s.requireUser(s.setSpotifyNowPlaying))
	mux.HandleFunc("GET /settings", s.requireUser(s.settings))
	mux.HandleFunc("POST /settings/token", s.requireUser(s.rotateToken))
	mux.HandleFunc("POST /settings/timezone", s.requireUser(s.setTimezone))
	mux.HandleFunc("POST /import", s.requireUser(s.importHistory))
	mux.HandleFunc("GET /export.csv", s.requireUser(s.exportCSV))
	mux.HandleFunc("POST /account/delete", s.requireUser(s.deleteAccount))

	api := &scrobbleapi.API{Store: s.store, Log: s.log}
	api.Register(mux)

	return securityHeaders(logRequests(s.log, s.canonicalLoopback(http.NewCrossOriginProtection().Handler(mux))))
}

// canonicalLoopback sends browsers that reach a loopback server under another
// loopback name (localhost instead of 127.0.0.1) to the configured one.
// Cookies are per host and Spotify only returns to the configured redirect
// URI, so signing in from the other name would always fail.
func (s *Server) canonicalLoopback(h http.Handler) http.Handler {
	base := s.cfg.BaseURL
	if !isLoopback(base.Hostname()) {
		return h
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.Host)
		if err != nil {
			host = r.Host
		}
		page := r.Method == http.MethodGet && !strings.HasPrefix(r.URL.Path, "/apis/") && r.URL.Path != "/healthz"
		if page && isLoopback(host) && !strings.EqualFold(host, base.Hostname()) {
			target := *base
			target.Path = r.URL.Path
			target.RawQuery = r.URL.RawQuery
			http.Redirect(w, r, target.String(), http.StatusFound)
			return
		}
		h.ServeHTTP(w, r)
	})
}

func isLoopback(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// cacheAssets lets browsers keep a fingerprinted URL forever and makes them
// revalidate anything else, using the content hash as the ETag.
func (s *Server) cacheAssets(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hash, ok := s.assets[strings.TrimPrefix(r.URL.Path, "/static/")]
		switch {
		case !ok:
		case r.URL.Query().Get("v") == hash:
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		default:
			w.Header().Set("Cache-Control", "no-cache")
			w.Header().Set("ETag", `"`+hash+`"`)
		}
		h.ServeHTTP(w, r)
	})
}

func securityHeaders(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hdr := w.Header()
		hdr.Set("X-Content-Type-Options", "nosniff")
		hdr.Set("Referrer-Policy", "same-origin")
		hdr.Set("X-Frame-Options", "DENY")
		hdr.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' https://i.scdn.co data:; style-src 'self'; style-src-attr 'unsafe-inline'; script-src 'self'; frame-ancestors 'none'")
		h.ServeHTTP(w, r)
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

func logRequests(log *slog.Logger, h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		h.ServeHTTP(rec, r)
		log.Debug("request", "method", r.Method, "path", r.URL.Path, "status", rec.status, "took", time.Since(start))
	})
}

func (s *Server) currentUser(r *http.Request) (store.User, bool) {
	c, err := r.Cookie(sessionCookie)
	if err != nil || c.Value == "" {
		return store.User{}, false
	}
	u, err := s.store.UserBySession(r.Context(), c.Value)
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			s.log.Error("load session", "err", err)
		}
		return store.User{}, false
	}
	return u, true
}

func (s *Server) requireUser(next func(http.ResponseWriter, *http.Request, store.User)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u, ok := s.currentUser(r)
		if !ok {
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
		next(w, r, u)
	}
}

func (s *Server) setCookie(w http.ResponseWriter, name, value string, maxAge time.Duration) {
	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Value:    value,
		Path:     "/",
		MaxAge:   int(maxAge.Seconds()),
		HttpOnly: true,
		Secure:   s.cfg.SecureCookies(),
		SameSite: http.SameSiteLaxMode,
	})
}

func (s *Server) clearCookie(w http.ResponseWriter, name string) {
	s.setCookie(w, name, "", -time.Second)
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	b := make([]byte, 24)
	rand.Read(b)
	state := base64.RawURLEncoding.EncodeToString(b)
	var extra []string
	purpose := ""
	if r.URL.Query().Get("scope") == "now-playing" {
		purpose = "now-playing"
		extra = append(extra, spotify.ScopeCurrentlyPlaying)
	} else if u, ok := s.currentUser(r); ok {
		if acct, err := s.store.SpotifyAccount(r.Context(), u.ID); err == nil && acct.NowPlaying {
			extra = append(extra, spotify.ScopeCurrentlyPlaying)
		}
	}
	s.setCookie(w, stateCookie, state+"."+purpose, 10*time.Minute)
	http.Redirect(w, r, s.spotify.AuthCodeURL(state, extra...), http.StatusSeeOther)
}

func (s *Server) callback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	c, err := r.Cookie(stateCookie)
	s.clearCookie(w, stateCookie)
	var state, purpose string
	if err == nil {
		state, purpose, _ = strings.Cut(c.Value, ".")
	}
	if err != nil || q.Get("state") == "" || subtle.ConstantTimeCompare([]byte(state), []byte(q.Get("state"))) != 1 {
		if _, ok := s.currentUser(r); ok {
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
		s.renderError(w, r, http.StatusBadRequest, "Sign-in expired", "The sign-in link is no longer valid. Start again from the home page.")
		return
	}
	if e := q.Get("error"); e != "" {
		if _, ok := s.currentUser(r); ok && purpose == "now-playing" {
			http.Redirect(w, r, "/settings?saved=now-playing-cancelled#now-playing", http.StatusSeeOther)
			return
		}
		s.renderError(w, r, http.StatusBadRequest, "Spotify sign-in was cancelled", "Spotify returned “"+e+"”. Start again from the home page to connect your account.")
		return
	}
	tok, err := s.spotify.Exchange(r.Context(), q.Get("code"))
	if err != nil {
		s.log.Error("spotify exchange", "err", err)
		s.renderError(w, r, http.StatusBadGateway, "Spotify sign-in failed", "Spotify did not accept the sign-in. Check that the redirect URI in your Spotify app is exactly "+s.cfg.RedirectURL()+".")
		return
	}
	profile, err := s.spotify.Me(r.Context(), tok.AccessToken)
	if err != nil {
		s.log.Error("spotify profile", "err", err)
		s.renderError(w, r, http.StatusBadGateway, "Spotify sign-in failed", signInFailure(err))
		return
	}
	if len(s.cfg.AllowedUsers) > 0 && !s.cfg.AllowedUsers[profile.ID] {
		s.renderError(w, r, http.StatusForbidden, "This server is private", "The Spotify account “"+profile.ID+"” is not on this server's allowed list.")
		return
	}
	name := profile.DisplayName
	if name == "" {
		name = profile.ID
	}
	u, err := s.store.UpsertSpotifyUser(r.Context(), profile.ID, name, tok)
	if err != nil {
		s.log.Error("save user", "err", err)
		s.renderError(w, r, http.StatusInternalServerError, "Could not save your account", "The database rejected the update. Check the server logs.")
		return
	}
	session, err := s.store.CreateSession(r.Context(), u.ID, sessionTTL)
	if err != nil {
		s.log.Error("create session", "err", err)
		s.renderError(w, r, http.StatusInternalServerError, "Could not sign you in", "The database rejected the session. Check the server logs.")
		return
	}
	s.setCookie(w, sessionCookie, session, sessionTTL)
	s.poller.Trigger()
	if purpose == "now-playing" {
		http.Redirect(w, r, "/settings?saved=now-playing#now-playing", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		if err := s.store.DeleteSession(r.Context(), c.Value); err != nil {
			s.log.Error("delete session", "err", err)
		}
	}
	s.clearCookie(w, sessionCookie)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// signInFailure explains why Spotify refused the profile request that
// confirms a new sign-in. Spotify checks its allowlist on API calls, not
// during authorization, so this is where an unlisted account shows up.
func signInFailure(err error) string {
	var apiErr *spotify.APIError
	if errors.As(err, &apiErr) {
		switch {
		case apiErr.Status == http.StatusForbidden:
			return "Spotify refused access for this account. Personal Spotify apps only work for the app owner " +
				"and up to five people added under User Management in the Spotify developer dashboard, and the app " +
				"owner needs Spotify Premium. Ask whoever runs this server to add the email address of your " +
				"Spotify account, then try again."
		case apiErr.Status == http.StatusTooManyRequests:
			return "Spotify sign-in is temporarily unavailable because this app has reached its Spotify request limit. Try again later."
		}
	}
	return spotify.Describe(err)
}
