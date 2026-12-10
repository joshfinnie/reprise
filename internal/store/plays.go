package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// Play is a single listen. StartedAt is when playback began, matching the
// Last.fm and ListenBrainz convention so plays from every source line up.
type Play struct {
	Artist     string
	Track      string
	Album      string
	StartedAt  time.Time
	MsPlayed   int64
	DurationMs int64
	SpotifyID  string
	ImageURL   string
	Source     string

	ArtistSpotifyID string
	AlbumSpotifyID  string
}

const (
	SourceSpotify       = "spotify"
	SourceSpotifyExport = "spotify-export"
	SourceLastfmExport  = "lastfm-export"
	SourceListenBrainz  = "listenbrainz"
	SourceAudioscrobble = "audioscrobbler"
	SourceManual        = "manual"
)

func (p Play) Validate() error {
	switch {
	case strings.TrimSpace(p.Artist) == "":
		return errors.New("missing artist")
	case strings.TrimSpace(p.Track) == "":
		return errors.New("missing track")
	case p.StartedAt.IsZero() || p.StartedAt.Unix() <= 0:
		return errors.New("missing timestamp")
	case p.StartedAt.After(time.Now().Add(10 * time.Minute)):
		return errors.New("timestamp is in the future")
	}
	return nil
}

// Key normalizes a name for matching: Unicode compatibility folding,
// case folding, and collapsed whitespace.
func Key(s string) string {
	s = norm.NFKC.String(s)
	s = strings.ToLower(s)
	return strings.Join(strings.FieldsFunc(s, unicode.IsSpace), " ")
}

// duplicateWindow is how far apart two plays of the same track may be and
// still count as the same listen. Different sources disagree on timestamps by
// a few seconds; a genuine repeat is at least a full track length apart.
func duplicateWindow(durationMs int64) int64 {
	const fallback = 90
	if durationMs <= 0 {
		return fallback
	}
	half := durationMs / 2000
	return max(min(half, 120), 10)
}

// PlayWriter inserts plays for one user inside a single transaction,
// skipping any play that duplicates one already stored.
type PlayWriter struct {
	tx      *sql.Tx
	userID  int64
	artists map[string]int64
	albums  map[string]int64
	tracks  map[string]trackRef
}

type trackRef struct {
	id         int64
	durationMs int64
}

func (s *Store) NewPlayWriter(ctx context.Context, userID int64) (*PlayWriter, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	return &PlayWriter{
		tx:      tx,
		userID:  userID,
		artists: map[string]int64{},
		albums:  map[string]int64{},
		tracks:  map[string]trackRef{},
	}, nil
}

func (w *PlayWriter) Commit() error   { return w.tx.Commit() }
func (w *PlayWriter) Rollback() error { return w.tx.Rollback() }

// Add stores p and reports whether it was new.
func (w *PlayWriter) Add(ctx context.Context, p Play) (bool, error) {
	if err := p.Validate(); err != nil {
		return false, err
	}
	artistID, err := w.artist(ctx, strings.TrimSpace(p.Artist), p.ArtistSpotifyID)
	if err != nil {
		return false, fmt.Errorf("artist: %w", err)
	}
	track, err := w.track(ctx, artistID, p)
	if err != nil {
		return false, fmt.Errorf("track: %w", err)
	}
	var albumID sql.NullInt64
	if strings.TrimSpace(p.Album) != "" {
		id, err := w.album(ctx, artistID, strings.TrimSpace(p.Album), p.ImageURL, p.AlbumSpotifyID)
		if err != nil {
			return false, fmt.Errorf("album: %w", err)
		}
		albumID = sql.NullInt64{Int64: id, Valid: true}
	}

	started := p.StartedAt.Unix()
	window := duplicateWindow(track.durationMs)
	var exists int
	err = w.tx.QueryRowContext(ctx, `
		SELECT EXISTS (SELECT 1 FROM plays WHERE user_id = ? AND track_id = ? AND played_at BETWEEN ? AND ?)`,
		w.userID, track.id, started-window, started+window).Scan(&exists)
	if err != nil {
		return false, err
	}
	if exists == 1 {
		return false, nil
	}

	var msPlayed sql.NullInt64
	if p.MsPlayed > 0 {
		msPlayed = sql.NullInt64{Int64: p.MsPlayed, Valid: true}
	}
	_, err = w.tx.ExecContext(ctx, `
		INSERT INTO plays (user_id, track_id, album_id, played_at, ms_played, source) VALUES (?, ?, ?, ?, ?, ?)`,
		w.userID, track.id, albumID, started, msPlayed, p.Source)
	if err != nil {
		return false, err
	}
	return true, nil
}

func nullString(s string) sql.NullString {
	return sql.NullString{String: s, Valid: s != ""}
}

func (w *PlayWriter) artist(ctx context.Context, name, spotifyID string) (int64, error) {
	key := Key(name)
	if id, ok := w.artists[key]; ok && spotifyID == "" {
		return id, nil
	}
	var id int64
	err := w.tx.QueryRowContext(ctx, `
		INSERT INTO artists (name, name_key, spotify_id) VALUES (?, ?, ?)
		ON CONFLICT (name_key) DO UPDATE SET spotify_id = COALESCE(excluded.spotify_id, spotify_id)
		RETURNING id`, name, key, nullString(spotifyID)).Scan(&id)
	if err != nil {
		return 0, err
	}
	w.artists[key] = id
	return id, nil
}

func (w *PlayWriter) album(ctx context.Context, artistID int64, title, imageURL, spotifyID string) (int64, error) {
	key := fmt.Sprintf("%d\x1f%s", artistID, Key(title))
	if id, ok := w.albums[key]; ok && imageURL == "" && spotifyID == "" {
		return id, nil
	}
	var id int64
	err := w.tx.QueryRowContext(ctx, `
		INSERT INTO albums (artist_id, title, title_key, image_url, spotify_id) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (artist_id, title_key) DO UPDATE SET
			image_url = CASE WHEN excluded.image_url != '' THEN excluded.image_url ELSE image_url END,
			spotify_id = COALESCE(excluded.spotify_id, spotify_id)
		RETURNING id`, artistID, title, Key(title), imageURL, nullString(spotifyID)).Scan(&id)
	if err != nil {
		return 0, err
	}
	w.albums[key] = id
	return id, nil
}

func (w *PlayWriter) track(ctx context.Context, artistID int64, p Play) (trackRef, error) {
	title := strings.TrimSpace(p.Track)
	key := fmt.Sprintf("%d\x1f%s", artistID, Key(title))
	if ref, ok := w.tracks[key]; ok && p.DurationMs == 0 && p.SpotifyID == "" {
		return ref, nil
	}
	var duration sql.NullInt64
	if p.DurationMs > 0 {
		duration = sql.NullInt64{Int64: p.DurationMs, Valid: true}
	}
	spotifyID := nullString(p.SpotifyID)
	var ref trackRef
	var storedDuration sql.NullInt64
	err := w.tx.QueryRowContext(ctx, `
		INSERT INTO tracks (artist_id, title, title_key, duration_ms, spotify_id) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (artist_id, title_key) DO UPDATE SET
			duration_ms = COALESCE(excluded.duration_ms, duration_ms),
			spotify_id = COALESCE(excluded.spotify_id, spotify_id)
		RETURNING id, duration_ms`, artistID, title, Key(title), duration, spotifyID).Scan(&ref.id, &storedDuration)
	if err != nil {
		return trackRef{}, err
	}
	ref.durationMs = storedDuration.Int64
	w.tracks[key] = ref
	return ref, nil
}

// AddPlays writes plays in one transaction and returns how many were new.
func (s *Store) AddPlays(ctx context.Context, userID int64, plays []Play) (int, error) {
	w, err := s.NewPlayWriter(ctx, userID)
	if err != nil {
		return 0, err
	}
	defer w.Rollback()
	added := 0
	for _, p := range plays {
		ok, err := w.Add(ctx, p)
		if err != nil {
			return 0, fmt.Errorf("%s - %s: %w", p.Artist, p.Track, err)
		}
		if ok {
			added++
		}
	}
	if err := finishNowPlaying(ctx, w.tx, userID, plays); err != nil {
		return 0, err
	}
	return added, w.Commit()
}
