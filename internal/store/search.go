package store

import (
	"context"
	"database/sql"
	"strings"
)

// Song describes a track well enough to record a play of it. Plays is how
// often the user has played it, and is zero for search results from Spotify.
type Song struct {
	Artist          string
	Track           string
	Album           string
	ImageURL        string
	DurationMs      int64
	SpotifyID       string
	ArtistSpotifyID string
	AlbumSpotifyID  string
	Plays           int
}

// SearchHistory finds tracks the user has played whose title or artist
// contains every word of the query, most played first. Each result carries
// the album of its latest play.
func (s *Store) SearchHistory(ctx context.Context, userID int64, query string, limit int) ([]Song, error) {
	words := strings.Fields(Key(query))
	if len(words) == 0 {
		return nil, nil
	}
	where := ""
	args := []any{userID}
	for _, w := range words {
		where += ` AND (t.title_key || ' ' || a.name_key) LIKE ? ESCAPE '\'`
		args = append(args, "%"+escapeLike(w)+"%")
	}
	args = append(args, userID, limit)
	rows, err := s.db.QueryContext(ctx, `
		WITH matches AS (
			SELECT p.track_id, COUNT(*) AS plays, MAX(p.played_at) AS last_played
			FROM plays p
			JOIN tracks t ON t.id = p.track_id
			JOIN artists a ON a.id = t.artist_id
			WHERE p.user_id = ?`+where+`
			GROUP BY p.track_id
		)
		SELECT a.name, t.title, COALESCE(al.title, ''), COALESCE(al.image_url, ''), COALESCE(t.duration_ms, 0),
			t.spotify_id, a.spotify_id, al.spotify_id, m.plays
		FROM matches m
		JOIN tracks t ON t.id = m.track_id
		JOIN artists a ON a.id = t.artist_id
		LEFT JOIN albums al ON al.id = (
			SELECT p.album_id FROM plays p
			WHERE p.user_id = ? AND p.track_id = m.track_id AND p.album_id IS NOT NULL
			ORDER BY p.played_at DESC LIMIT 1)
		ORDER BY m.plays DESC, m.last_played DESC
		LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Song
	for rows.Next() {
		var song Song
		var trackID, artistID, albumID sql.NullString
		if err := rows.Scan(&song.Artist, &song.Track, &song.Album, &song.ImageURL, &song.DurationMs,
			&trackID, &artistID, &albumID, &song.Plays); err != nil {
			return nil, err
		}
		song.SpotifyID, song.ArtistSpotifyID, song.AlbumSpotifyID = trackID.String, artistID.String, albumID.String
		out = append(out, song)
	}
	return out, rows.Err()
}

func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}
