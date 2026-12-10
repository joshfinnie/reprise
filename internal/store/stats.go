package store

import (
	"context"
	"database/sql"
	"encoding/csv"
	"io"
	"strconv"
	"time"
)

// Ranked is a top artist, album, or track. SpotifyURL and ArtistSpotifyURL
// are empty when the item did not come from Spotify.
type Ranked struct {
	Name             string
	Artist           string
	ImageURL         string
	Plays            int
	SpotifyURL       string
	ArtistSpotifyURL string
}

type RecentPlay struct {
	Artist           string
	Track            string
	Album            string
	ImageURL         string
	StartedAt        time.Time
	Source           string
	TrackSpotifyURL  string
	ArtistSpotifyURL string
	AlbumSpotifyURL  string
}

func spotifyURL(kind string, id sql.NullString) string {
	if !id.Valid || id.String == "" {
		return ""
	}
	return "https://open.spotify.com/" + kind + "/" + id.String
}

func (s *Store) PlayCount(ctx context.Context, userID int64, since time.Time) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM plays WHERE user_id = ? AND played_at >= ?`,
		userID, since.Unix()).Scan(&n)
	return n, err
}

func (s *Store) FirstPlay(ctx context.Context, userID int64) (time.Time, error) {
	var ts int64
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MIN(played_at), 0) FROM plays WHERE user_id = ?`, userID).Scan(&ts)
	if err != nil || ts == 0 {
		return time.Time{}, err
	}
	return time.Unix(ts, 0), nil
}

func (s *Store) ranked(ctx context.Context, kind, query string, args ...any) ([]Ranked, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Ranked
	for rows.Next() {
		var r Ranked
		var id, artistID sql.NullString
		if err := rows.Scan(&r.Name, &r.Artist, &r.ImageURL, &r.Plays, &id, &artistID); err != nil {
			return nil, err
		}
		r.SpotifyURL = spotifyURL(kind, id)
		r.ArtistSpotifyURL = spotifyURL("artist", artistID)
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) TopArtists(ctx context.Context, userID int64, since time.Time, limit int) ([]Ranked, error) {
	return s.ranked(ctx, "artist", `
		SELECT a.name, '', '', COUNT(*) AS n, a.spotify_id, NULL
		FROM plays p
		JOIN tracks t ON t.id = p.track_id
		JOIN artists a ON a.id = t.artist_id
		WHERE p.user_id = ? AND p.played_at >= ?
		GROUP BY a.id ORDER BY n DESC, a.name LIMIT ?`, userID, since.Unix(), limit)
}

func (s *Store) TopAlbums(ctx context.Context, userID int64, since time.Time, limit int) ([]Ranked, error) {
	return s.ranked(ctx, "album", `
		SELECT al.title, a.name, al.image_url, COUNT(*) AS n, al.spotify_id, a.spotify_id
		FROM plays p
		JOIN albums al ON al.id = p.album_id
		JOIN artists a ON a.id = al.artist_id
		WHERE p.user_id = ? AND p.played_at >= ?
		GROUP BY al.id ORDER BY n DESC, al.title LIMIT ?`, userID, since.Unix(), limit)
}

func (s *Store) TopTracks(ctx context.Context, userID int64, since time.Time, limit int) ([]Ranked, error) {
	return s.ranked(ctx, "track", `
		SELECT t.title, a.name, '', COUNT(*) AS n, t.spotify_id, a.spotify_id
		FROM plays p
		JOIN tracks t ON t.id = p.track_id
		JOIN artists a ON a.id = t.artist_id
		WHERE p.user_id = ? AND p.played_at >= ?
		GROUP BY t.id ORDER BY n DESC, t.title LIMIT ?`, userID, since.Unix(), limit)
}

func (s *Store) RecentPlays(ctx context.Context, userID int64, limit int) ([]RecentPlay, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT a.name, t.title, COALESCE(al.title, ''), COALESCE(al.image_url, ''), p.played_at, p.source,
			t.spotify_id, a.spotify_id, al.spotify_id
		FROM plays p
		JOIN tracks t ON t.id = p.track_id
		JOIN artists a ON a.id = t.artist_id
		LEFT JOIN albums al ON al.id = p.album_id
		WHERE p.user_id = ?
		ORDER BY p.played_at DESC LIMIT ?`, userID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RecentPlay
	for rows.Next() {
		var r RecentPlay
		var ts int64
		var trackID, artistID, albumID sql.NullString
		if err := rows.Scan(&r.Artist, &r.Track, &r.Album, &r.ImageURL, &ts, &r.Source, &trackID, &artistID, &albumID); err != nil {
			return nil, err
		}
		r.StartedAt = time.Unix(ts, 0)
		r.TrackSpotifyURL = spotifyURL("track", trackID)
		r.ArtistSpotifyURL = spotifyURL("artist", artistID)
		r.AlbumSpotifyURL = spotifyURL("album", albumID)
		out = append(out, r)
	}
	return out, rows.Err()
}

// PlayTimes returns the start time of every play since the given time, in
// ascending order, so callers can bucket them in the user's time zone.
func (s *Store) PlayTimes(ctx context.Context, userID int64, since time.Time) ([]time.Time, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT played_at FROM plays WHERE user_id = ? AND played_at >= ? ORDER BY played_at`, userID, since.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []time.Time
	for rows.Next() {
		var ts int64
		if err := rows.Scan(&ts); err != nil {
			return nil, err
		}
		out = append(out, time.Unix(ts, 0))
	}
	return out, rows.Err()
}

// ExportCSV writes every play for the user in the lastfm.ghan.nl CSV layout,
// which the importer reads back, oldest first.
func (s *Store) ExportCSV(ctx context.Context, userID int64, w io.Writer) error {
	rows, err := s.db.QueryContext(ctx, `
		SELECT p.played_at, a.name, COALESCE(al.title, ''), t.title
		FROM plays p
		JOIN tracks t ON t.id = p.track_id
		JOIN artists a ON a.id = t.artist_id
		LEFT JOIN albums al ON al.id = p.album_id
		WHERE p.user_id = ?
		ORDER BY p.played_at`, userID)
	if err != nil {
		return err
	}
	defer rows.Close()
	cw := csv.NewWriter(w)
	if err := cw.Write([]string{"uts", "utc_time", "artist", "artist_mbid", "album", "album_mbid", "track", "track_mbid"}); err != nil {
		return err
	}
	for rows.Next() {
		var ts int64
		var artist, album, track string
		if err := rows.Scan(&ts, &artist, &album, &track); err != nil {
			return err
		}
		utc := time.Unix(ts, 0).UTC().Format("02 Jan 2006, 15:04")
		if err := cw.Write([]string{strconv.FormatInt(ts, 10), utc, artist, "", album, "", track, ""}); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	cw.Flush()
	return cw.Error()
}
