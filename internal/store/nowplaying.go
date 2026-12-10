package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// NowPlaying is a track a user is listening to right now, reported by
// Spotify or by a player through the scrobble API. It stops showing at
// ExpiresAt, shortly after the track would have ended.
type NowPlaying struct {
	Song
	Source    string
	StartedAt time.Time
	ExpiresAt time.Time
}

// clearWindow is how long before a now-playing track started a submitted
// play may begin and still count as the end of that same listen.
const clearWindow = 10 * time.Minute

func (s *Store) SetNowPlaying(ctx context.Context, userID int64, np NowPlaying) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO now_playing (user_id, artist, track, album, image_url, duration_ms, spotify_id, artist_spotify_id,
			album_spotify_id, source, started_at, expires_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (user_id) DO UPDATE SET
			artist = excluded.artist, track = excluded.track, album = excluded.album, image_url = excluded.image_url,
			duration_ms = excluded.duration_ms, spotify_id = excluded.spotify_id,
			artist_spotify_id = excluded.artist_spotify_id, album_spotify_id = excluded.album_spotify_id,
			source = excluded.source, started_at = excluded.started_at, expires_at = excluded.expires_at`,
		userID, np.Artist, np.Track, np.Album, np.ImageURL, np.DurationMs, np.SpotifyID, np.ArtistSpotifyID,
		np.AlbumSpotifyID, np.Source, np.StartedAt.Unix(), np.ExpiresAt.Unix())
	return err
}

// CurrentlyPlaying returns the user's now-playing track, if one has not
// expired.
func (s *Store) CurrentlyPlaying(ctx context.Context, userID int64, now time.Time) (NowPlaying, bool, error) {
	var np NowPlaying
	var started, expires int64
	err := s.db.QueryRowContext(ctx, `
		SELECT artist, track, album, image_url, duration_ms, spotify_id, artist_spotify_id, album_spotify_id,
			source, started_at, expires_at
		FROM now_playing WHERE user_id = ? AND expires_at > ?`, userID, now.Unix()).
		Scan(&np.Artist, &np.Track, &np.Album, &np.ImageURL, &np.DurationMs, &np.SpotifyID, &np.ArtistSpotifyID,
			&np.AlbumSpotifyID, &np.Source, &started, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return NowPlaying{}, false, nil
	}
	if err != nil {
		return NowPlaying{}, false, err
	}
	np.StartedAt, np.ExpiresAt = time.Unix(started, 0), time.Unix(expires, 0)
	return np, true, nil
}

// ClearNowPlaying removes the user's now-playing track if it came from
// source, so one player going quiet doesn't hide what another is playing.
func (s *Store) ClearNowPlaying(ctx context.Context, userID int64, source string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM now_playing WHERE user_id = ? AND source = ?`, userID, source)
	return err
}

// finishNowPlaying clears the now-playing track once a play of it arrives,
// so the same listen isn't shown as both playing and played.
func finishNowPlaying(ctx context.Context, tx *sql.Tx, userID int64, plays []Play) error {
	var artist, track string
	var started int64
	err := tx.QueryRowContext(ctx, `SELECT artist, track, started_at FROM now_playing WHERE user_id = ?`, userID).
		Scan(&artist, &track, &started)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	since := time.Unix(started, 0).Add(-clearWindow)
	for _, p := range plays {
		if Key(p.Artist) == Key(artist) && Key(p.Track) == Key(track) && !p.StartedAt.Before(since) {
			_, err := tx.ExecContext(ctx, `DELETE FROM now_playing WHERE user_id = ?`, userID)
			return err
		}
	}
	return nil
}

func (s *Store) SetSpotifyNowPlaying(ctx context.Context, userID int64, on bool) error {
	_, err := s.db.ExecContext(ctx, `UPDATE spotify_auth SET now_playing = ? WHERE user_id = ?`, on, userID)
	return err
}
