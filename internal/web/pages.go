package web

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/joshfinnie/reprise/internal/importer"
	"github.com/joshfinnie/reprise/internal/scrobbleapi"
	"github.com/joshfinnie/reprise/internal/spotify"
	"github.com/joshfinnie/reprise/internal/store"
)

const maxUploadBytes = 1 << 30

func parseTemplates(assets map[string]string) (map[string]*template.Template, error) {
	funcs := template.FuncMap{
		"asset": func(name string) (string, error) {
			hash, ok := assets[name]
			if !ok {
				return "", fmt.Errorf("unknown static file %q", name)
			}
			return "/static/" + name + "?v=" + hash, nil
		},
		"num":    formatInt,
		"plural": plural,
		"since":  since,
		"pct": func(n, total int) float64 {
			if total == 0 {
				return 0
			}
			return float64(n) / float64(total) * 100
		},
		"inc": func(i int) int { return i + 1 },
		"peak": func(list []store.Ranked) int {
			if len(list) == 0 {
				return 0
			}
			return list[0].Plays
		},
		"pctf": func(f float64) string { return strconv.FormatFloat(f, 'f', 2, 64) },
	}
	pages := map[string]*template.Template{}
	for _, name := range []string{"landing", "dashboard", "add", "settings", "error", "deleted"} {
		t, err := template.New("layout.html").Funcs(funcs).ParseFS(templateFS, "templates/layout.html", "templates/"+name+".html")
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", name, err)
		}
		pages[name] = t
	}
	return pages, nil
}

type page struct {
	Title string
	User  *store.User
	Data  any
}

func (s *Server) render(w http.ResponseWriter, status int, name string, p page) {
	var buf bytes.Buffer
	if err := s.pages[name].Execute(&buf, p); err != nil {
		s.log.Error("render", "page", name, "err", err)
		http.Error(w, "could not render page", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, private")
	w.WriteHeader(status)
	buf.WriteTo(w)
}

func (s *Server) renderError(w http.ResponseWriter, r *http.Request, status int, title, message string) {
	var user *store.User
	if u, ok := s.currentUser(r); ok {
		user = &u
	}
	s.render(w, status, "error", page{Title: title, User: user, Data: message})
}

// every describes an interval in words, like "every minute".
func every(d time.Duration) string {
	switch {
	case d <= 0 || d == time.Minute:
		return "every minute"
	case d < time.Minute:
		return fmt.Sprintf("every %d seconds", int(d.Seconds()))
	}
	return fmt.Sprintf("every %d minutes", int(d.Round(time.Minute).Minutes()))
}

func since(t time.Time) string {
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return plural(int(d.Minutes()), "minute") + " ago"
	case d < 24*time.Hour:
		return plural(int(d.Hours()), "hour") + " ago"
	case d < 7*24*time.Hour:
		return plural(int(d.Hours()/24), "day") + " ago"
	}
	return t.Format("Jan 2, 2006")
}

type dashboardData struct {
	Range      Range
	Ranges     []Range
	Total      int
	Chart      Chart
	Artists    []store.Ranked
	Albums     []store.Ranked
	Tracks     []store.Ranked
	Recent     []recentRow
	LastPolled time.Time
	PollError  string
	PausedTill time.Time
	DeletesOn  time.Time
	NowPlaying *nowRow
	// Since is set while the stored history is short, to explain why earlier
	// listening is missing.
	Since string
}

type recentRow struct {
	store.RecentPlay
	Local string
	Day   string
}

// recentRows returns the user's latest plays with local times and day
// headings.
func (s *Server) recentRows(ctx context.Context, u store.User, limit int) ([]recentRow, error) {
	recent, err := s.store.RecentPlays(ctx, u.ID, limit)
	if err != nil {
		return nil, err
	}
	loc := u.Location()
	now := time.Now().In(loc)
	today := now.Format("2006-01-02")
	yesterday := now.AddDate(0, 0, -1).Format("2006-01-02")
	rows := make([]recentRow, 0, len(recent))
	for _, p := range recent {
		t := p.StartedAt.In(loc)
		day := t.Format("Monday, January 2")
		switch t.Format("2006-01-02") {
		case today:
			day = "Today"
		case yesterday:
			day = "Yesterday"
		}
		rows = append(rows, recentRow{RecentPlay: p, Local: t.Format("3:04 PM"), Day: day})
	}
	return rows, nil
}

func (s *Server) home(w http.ResponseWriter, r *http.Request) {
	u, ok := s.currentUser(r)
	if !ok {
		s.render(w, http.StatusOK, "landing", page{Title: "Reprise", Data: s.cfg.RedirectURL()})
		return
	}
	ctx := r.Context()
	loc := u.Location()
	rg := rangeFor(r.URL.Query().Get("range"))
	now := time.Now()

	first, err := s.store.FirstPlay(ctx, u.ID)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	start := rangeStart(rg.Key, now, loc)
	times, err := s.store.PlayTimes(ctx, u.ID, start)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if rg.Key == "all" && !first.IsZero() {
		rg.Phrase = "since " + first.In(loc).Format("Jan 2, 2006")
	}
	d := dashboardData{Range: rg, Ranges: ranges, Total: len(times), Chart: buildChart(rg.Key, times, now, first, loc)}
	if !first.IsZero() && now.Sub(first) < 90*24*time.Hour {
		d.Since = first.In(loc).Format("January 2")
	}
	if d.Artists, err = s.store.TopArtists(ctx, u.ID, start, 10); err != nil {
		s.serverError(w, r, err)
		return
	}
	if d.Albums, err = s.store.TopAlbums(ctx, u.ID, start, 10); err != nil {
		s.serverError(w, r, err)
		return
	}
	if d.Tracks, err = s.store.TopTracks(ctx, u.ID, start, 10); err != nil {
		s.serverError(w, r, err)
		return
	}
	d.NowPlaying = s.nowPlaying(ctx, u.ID)
	if d.Recent, err = s.recentRows(ctx, u, 20); err != nil {
		s.serverError(w, r, err)
		return
	}
	if acct, err := s.store.SpotifyAccount(ctx, u.ID); err == nil {
		d.LastPolled, d.PollError = acct.LastPolledAt, acct.LastError
		if !acct.RevokedAt.IsZero() {
			d.DeletesOn = acct.RevokedAt.Add(store.RevokedRetention).In(loc)
		}
	}
	d.PausedTill = s.poller.BlockedUntil().In(loc)
	s.render(w, http.StatusOK, "dashboard", page{Title: "Your listening", User: &u, Data: d})
}

func (s *Server) serverError(w http.ResponseWriter, r *http.Request, err error) {
	s.log.Error("request failed", "path", r.URL.Path, "err", err)
	s.renderError(w, r, http.StatusInternalServerError, "Something broke", "The server hit an error loading this page. The details are in the server logs.")
}

type settingsData struct {
	BaseURL         string
	ListenBrainzURL string
	LastfmURL       string
	Timezone        string
	TimezoneChosen  bool
	Timezones       []string
	Notice          string
	ImportResult    *importSummary
	ImportError     string
	DeleteError     string
	// SpotifyNowPlaying is the listener's choice; NowPlayingAllowed is
	// whether Spotify granted the permission it needs.
	SpotifyNowPlaying bool
	NowPlayingAllowed bool
	CheckEvery        string
}

type importSummary struct {
	Files   []string
	Read    int
	Added   int
	Skipped int
}

func (s *Server) settingsPage(ctx context.Context, u store.User) settingsData {
	d := settingsData{
		BaseURL:         s.cfg.BaseURL.String(),
		ListenBrainzURL: s.cfg.BaseURL.String() + scrobbleapi.ListenBrainzPrefix,
		LastfmURL:       s.cfg.BaseURL.String() + scrobbleapi.AudioscrobblerPath,
		Timezone:        u.Timezone,
		TimezoneChosen:  u.TimezoneChosen,
		Timezones:       timezones,
		CheckEvery:      every(s.cfg.NowPlayingInterval),
	}
	if acct, err := s.store.SpotifyAccount(ctx, u.ID); err == nil {
		d.SpotifyNowPlaying = acct.NowPlaying
		d.NowPlayingAllowed = acct.Token.HasScope(spotify.ScopeCurrentlyPlaying)
	}
	return d
}

func (s *Server) settings(w http.ResponseWriter, r *http.Request, u store.User) {
	d := s.settingsPage(r.Context(), u)
	switch r.URL.Query().Get("saved") {
	case "token":
		d.Notice = "Created a new API token. Update it in every player that scrobbles here."
	case "timezone":
		d.Notice = "Saved your time zone."
	case "now-playing":
		if d.NowPlayingAllowed {
			d.Notice = "Reprise will show what you're playing on Spotify at the top of Recently played."
		}
	case "now-playing-off":
		d.Notice = "Reprise no longer checks what you're playing on Spotify."
	case "now-playing-cancelled":
		d.Notice = "Spotify sign-in was cancelled, so Reprise can't see what you're playing yet."
	}
	s.render(w, http.StatusOK, "settings", page{Title: "Settings", User: &u, Data: d})
}

func (s *Server) rotateToken(w http.ResponseWriter, r *http.Request, u store.User) {
	if _, err := s.store.RotateAPIToken(r.Context(), u.ID); err != nil {
		s.serverError(w, r, err)
		return
	}
	http.Redirect(w, r, "/settings?saved=token#token", http.StatusSeeOther)
}

func (s *Server) setTimezone(w http.ResponseWriter, r *http.Request, u store.User) {
	tz := strings.TrimSpace(r.FormValue("timezone"))
	if _, err := time.LoadLocation(tz); err != nil || tz == "" {
		s.renderError(w, r, http.StatusBadRequest, "Unknown time zone", "“"+tz+"” is not a recognized time zone name. Use a name like America/New_York.")
		return
	}
	if r.FormValue("detected") == "1" {
		if !u.TimezoneChosen {
			if err := s.store.SetTimezone(r.Context(), u.ID, tz, false); err != nil {
				s.serverError(w, r, err)
				return
			}
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if err := s.store.SetTimezone(r.Context(), u.ID, tz, true); err != nil {
		s.serverError(w, r, err)
		return
	}
	http.Redirect(w, r, "/settings?saved=timezone", http.StatusSeeOther)
}

func (s *Server) importHistory(w http.ResponseWriter, r *http.Request, u store.User) {
	d := s.settingsPage(r.Context(), u)
	fail := func(msg string) {
		d.ImportError = msg
		s.render(w, http.StatusBadRequest, "settings", page{Title: "Settings", User: &u, Data: d})
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxUploadBytes)
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		fail("The upload could not be read. Files must total less than 1 GB.")
		return
	}
	defer r.MultipartForm.RemoveAll()
	files := r.MultipartForm.File["files"]
	if len(files) == 0 {
		fail("Choose at least one export file to import.")
		return
	}

	var all importer.Result
	summary := &importSummary{}
	for _, fh := range files {
		f, err := fh.Open()
		if err != nil {
			fail("Could not open " + fh.Filename + ".")
			return
		}
		data, err := io.ReadAll(f)
		f.Close()
		if err != nil {
			fail("Could not read " + fh.Filename + ".")
			return
		}
		res, err := importer.Parse(path.Base(fh.Filename), data)
		if errors.Is(err, importer.ErrUnrecognized) {
			fail(fh.Filename + " is not a Spotify streaming history file or a Last.fm CSV export.")
			return
		}
		if err != nil {
			fail(fh.Filename + ": " + err.Error())
			return
		}
		all.Plays = append(all.Plays, res.Plays...)
		all.Skipped += res.Skipped
		summary.Files = append(summary.Files, fh.Filename)
	}
	added, err := s.store.AddPlays(r.Context(), u.ID, all.Plays)
	if err != nil {
		s.log.Error("import", "user", u.ID, "err", err)
		fail("The import stopped on a bad record: " + err.Error())
		return
	}
	summary.Read, summary.Added, summary.Skipped = len(all.Plays), added, all.Skipped
	s.log.Info("import", "user", u.ID, "files", len(files), "read", summary.Read, "added", added)
	d.ImportResult = summary
	s.render(w, http.StatusOK, "settings", page{Title: "Settings", User: &u, Data: d})
}

func (s *Server) exportCSV(w http.ResponseWriter, r *http.Request, u store.User) {
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="reprise-plays-`+time.Now().Format("2006-01-02")+`.csv"`)
	if err := s.store.ExportCSV(r.Context(), u.ID, w); err != nil {
		s.log.Error("export", "user", u.ID, "err", err)
	}
}

func (s *Server) deleteAccount(w http.ResponseWriter, r *http.Request, u store.User) {
	if r.FormValue("confirm") != "delete" {
		d := s.settingsPage(r.Context(), u)
		d.DeleteError = "Check the box to confirm that you want to delete your account and listening history."
		s.render(w, http.StatusBadRequest, "settings", page{Title: "Settings", User: &u, Data: d})
		return
	}
	if err := s.store.DeleteUser(r.Context(), u.ID); err != nil {
		s.serverError(w, r, err)
		return
	}
	s.log.Info("account deleted", "user", u.ID)
	s.clearCookie(w, sessionCookie)
	s.render(w, http.StatusOK, "deleted", page{Title: "Account deleted"})
}
