CREATE TABLE now_playing (
    user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    artist TEXT NOT NULL,
    track TEXT NOT NULL,
    album TEXT NOT NULL DEFAULT '',
    image_url TEXT NOT NULL DEFAULT '',
    duration_ms INTEGER NOT NULL DEFAULT 0,
    spotify_id TEXT NOT NULL DEFAULT '',
    artist_spotify_id TEXT NOT NULL DEFAULT '',
    album_spotify_id TEXT NOT NULL DEFAULT '',
    source TEXT NOT NULL,
    started_at INTEGER NOT NULL,
    expires_at INTEGER NOT NULL
);

ALTER TABLE spotify_auth ADD COLUMN scope TEXT NOT NULL DEFAULT 'user-read-recently-played';
ALTER TABLE spotify_auth ADD COLUMN now_playing INTEGER NOT NULL DEFAULT 0;
