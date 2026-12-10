package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"
	"time"
)

type User struct {
	ID          int64
	Username    string
	SpotifyID   string
	DisplayName string
	APIToken    string
	Timezone    string
	// TimezoneChosen is false until the user saves a time zone in Settings.
	// Until then the browser's zone is adopted automatically.
	TimezoneChosen bool
}

func (u User) Location() *time.Location {
	loc, err := time.LoadLocation(u.Timezone)
	if err != nil {
		return time.UTC
	}
	return loc
}

type SpotifyToken struct {
	AccessToken  string
	RefreshToken string
	ExpiresAt    time.Time
	// Scope is the space-separated permissions Spotify granted.
	Scope string
}

// HasScope reports whether Spotify granted the permission.
func (t SpotifyToken) HasScope(scope string) bool {
	for _, s := range strings.Fields(t.Scope) {
		if s == scope {
			return true
		}
	}
	return false
}

type SpotifyAccount struct {
	UserID       int64
	Token        SpotifyToken
	LastPolledAt time.Time
	LastError    string
	RevokedAt    time.Time
	// NowPlaying is set when the user asked Reprise to show what they are
	// playing on Spotify.
	NowPlaying bool
}

func randomToken(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

const userColumns = `id, username, COALESCE(spotify_id, ''), display_name, api_token, timezone, timezone_chosen`

func scanUser(row interface{ Scan(...any) error }) (User, error) {
	var u User
	err := row.Scan(&u.ID, &u.Username, &u.SpotifyID, &u.DisplayName, &u.APIToken, &u.Timezone, &u.TimezoneChosen)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, ErrNotFound
	}
	return u, err
}

func (s *Store) UpsertSpotifyUser(ctx context.Context, spotifyID, displayName string, tok SpotifyToken) (User, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return User{}, err
	}
	defer tx.Rollback()

	_, err = tx.ExecContext(ctx, `
		INSERT INTO users (username, spotify_id, display_name, api_token, created_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (spotify_id) DO UPDATE SET display_name = excluded.display_name`,
		spotifyID, spotifyID, displayName, randomToken(24), time.Now().Unix())
	if err != nil {
		return User{}, err
	}
	u, err := scanUser(tx.QueryRowContext(ctx, `SELECT `+userColumns+` FROM users WHERE spotify_id = ?`, spotifyID))
	if err != nil {
		return User{}, err
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO spotify_auth (user_id, access_token, refresh_token, expires_at, scope)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (user_id) DO UPDATE SET
			access_token = excluded.access_token,
			refresh_token = excluded.refresh_token,
			expires_at = excluded.expires_at,
			scope = excluded.scope,
			last_error = '',
			revoked_at = NULL`,
		u.ID, tok.AccessToken, tok.RefreshToken, tok.ExpiresAt.Unix(), tok.Scope)
	if err != nil {
		return User{}, err
	}
	return u, tx.Commit()
}

func (s *Store) UserByID(ctx context.Context, id int64) (User, error) {
	return scanUser(s.db.QueryRowContext(ctx, `SELECT `+userColumns+` FROM users WHERE id = ?`, id))
}

func (s *Store) UserByUsername(ctx context.Context, username string) (User, error) {
	return scanUser(s.db.QueryRowContext(ctx, `SELECT `+userColumns+` FROM users WHERE username = ?`, username))
}

func (s *Store) UserByAPIToken(ctx context.Context, token string) (User, error) {
	if token == "" {
		return User{}, ErrNotFound
	}
	return scanUser(s.db.QueryRowContext(ctx, `SELECT `+userColumns+` FROM users WHERE api_token = ?`, token))
}

func (s *Store) Users(ctx context.Context) ([]User, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+userColumns+` FROM users ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var users []User
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		users = append(users, u)
	}
	return users, rows.Err()
}

func (s *Store) RotateAPIToken(ctx context.Context, userID int64) (string, error) {
	token := randomToken(24)
	_, err := s.db.ExecContext(ctx, `UPDATE users SET api_token = ? WHERE id = ?`, token, userID)
	return token, err
}

func (s *Store) SetTimezone(ctx context.Context, userID int64, tz string, chosen bool) error {
	_, err := s.db.ExecContext(ctx, `UPDATE users SET timezone = ?, timezone_chosen = ? WHERE id = ?`, tz, chosen, userID)
	return err
}

func (s *Store) CreateSession(ctx context.Context, userID int64, ttl time.Duration) (string, error) {
	token := randomToken(32)
	_, err := s.db.ExecContext(ctx, `INSERT INTO sessions (token_hash, user_id, expires_at) VALUES (?, ?, ?)`,
		hashToken(token), userID, time.Now().Add(ttl).Unix())
	return token, err
}

func (s *Store) UserBySession(ctx context.Context, token string) (User, error) {
	return scanUser(s.db.QueryRowContext(ctx, `
		SELECT u.id, u.username, COALESCE(u.spotify_id, ''), u.display_name, u.api_token, u.timezone, u.timezone_chosen
		FROM sessions s JOIN users u ON u.id = s.user_id
		WHERE s.token_hash = ? AND s.expires_at > ?`, hashToken(token), time.Now().Unix()))
}

func (s *Store) DeleteSession(ctx context.Context, token string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE token_hash = ?`, hashToken(token))
	return err
}

func (s *Store) DeleteExpiredSessions(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at <= ?`, time.Now().Unix())
	return err
}

const spotifyAccountQuery = `
	SELECT user_id, access_token, refresh_token, expires_at, scope, COALESCE(last_polled_at, 0), last_error,
		COALESCE(revoked_at, 0), now_playing
	FROM spotify_auth`

func scanSpotifyAccount(row interface{ Scan(...any) error }) (SpotifyAccount, error) {
	var a SpotifyAccount
	var expires, polled, revoked int64
	err := row.Scan(&a.UserID, &a.Token.AccessToken, &a.Token.RefreshToken, &expires, &a.Token.Scope, &polled, &a.LastError,
		&revoked, &a.NowPlaying)
	if errors.Is(err, sql.ErrNoRows) {
		return SpotifyAccount{}, ErrNotFound
	}
	if err != nil {
		return SpotifyAccount{}, err
	}
	a.Token.ExpiresAt = time.Unix(expires, 0)
	if polled > 0 {
		a.LastPolledAt = time.Unix(polled, 0)
	}
	if revoked > 0 {
		a.RevokedAt = time.Unix(revoked, 0)
	}
	return a, nil
}

func (s *Store) SpotifyAccounts(ctx context.Context) ([]SpotifyAccount, error) {
	rows, err := s.db.QueryContext(ctx, spotifyAccountQuery+` ORDER BY user_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SpotifyAccount
	for rows.Next() {
		a, err := scanSpotifyAccount(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) SpotifyAccount(ctx context.Context, userID int64) (SpotifyAccount, error) {
	return scanSpotifyAccount(s.db.QueryRowContext(ctx, spotifyAccountQuery+` WHERE user_id = ?`, userID))
}

func (s *Store) SaveSpotifyToken(ctx context.Context, userID int64, tok SpotifyToken) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE spotify_auth SET access_token = ?, refresh_token = ?, expires_at = ?, scope = ? WHERE user_id = ?`,
		tok.AccessToken, tok.RefreshToken, tok.ExpiresAt.Unix(), tok.Scope, userID)
	return err
}

// RecordPoll stores the outcome of a poll. message is empty on success and
// otherwise explains the failure to the listener.
func (s *Store) RecordPoll(ctx context.Context, userID int64, at time.Time, message string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE spotify_auth SET last_polled_at = ?, last_error = ? WHERE user_id = ?`,
		at.Unix(), message, userID)
	return err
}

// RevokedRetention is how long an account whose Spotify access was revoked
// is kept so the listener can reconnect. Spotify's Developer Terms require
// deleting their data within five days of disconnection.
const RevokedRetention = 4 * 24 * time.Hour

// MarkRevoked records that the listener withdrew this app's Spotify access.
// The account is deleted by PurgeRevoked unless they reconnect first.
func (s *Store) MarkRevoked(ctx context.Context, userID int64, at time.Time) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE spotify_auth SET revoked_at = COALESCE(revoked_at, ?), access_token = '', refresh_token = ''
		WHERE user_id = ?`, at.Unix(), userID)
	return err
}

// PurgeRevoked deletes every account whose Spotify access was revoked before
// the cutoff and returns how many were deleted.
func (s *Store) PurgeRevoked(ctx context.Context, cutoff time.Time) (int, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT user_id FROM spotify_auth WHERE revoked_at IS NOT NULL AND revoked_at < ?`, cutoff.Unix())
	if err != nil {
		return 0, err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	for _, id := range ids {
		if err := s.DeleteUser(ctx, id); err != nil {
			return 0, err
		}
	}
	return len(ids), nil
}

// DeleteUser removes an account with its plays, sessions, and Spotify tokens,
// then drops artists, albums, and tracks no other account still uses.
func (s *Store) DeleteUser(ctx context.Context, userID int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM users WHERE id = ?`, userID); err != nil {
		return err
	}
	for _, q := range []string{
		`DELETE FROM tracks WHERE NOT EXISTS (SELECT 1 FROM plays WHERE plays.track_id = tracks.id)`,
		`DELETE FROM albums WHERE NOT EXISTS (SELECT 1 FROM plays WHERE plays.album_id = albums.id)`,
		`DELETE FROM artists WHERE NOT EXISTS (SELECT 1 FROM tracks WHERE tracks.artist_id = artists.id)
			AND NOT EXISTS (SELECT 1 FROM albums WHERE albums.artist_id = artists.id)`,
	} {
		if _, err := tx.ExecContext(ctx, q); err != nil {
			return err
		}
	}
	return tx.Commit()
}
