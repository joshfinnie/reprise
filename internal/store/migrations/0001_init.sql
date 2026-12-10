CREATE TABLE users (
    id INTEGER PRIMARY KEY,
    username TEXT NOT NULL UNIQUE,
    spotify_id TEXT UNIQUE,
    display_name TEXT NOT NULL DEFAULT '',
    api_token TEXT NOT NULL UNIQUE,
    timezone TEXT NOT NULL DEFAULT 'UTC',
    created_at INTEGER NOT NULL
);

CREATE TABLE spotify_auth (
    user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    access_token TEXT NOT NULL,
    refresh_token TEXT NOT NULL,
    expires_at INTEGER NOT NULL,
    last_polled_at INTEGER,
    last_error TEXT NOT NULL DEFAULT ''
);

CREATE TABLE sessions (
    token_hash TEXT PRIMARY KEY,
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    expires_at INTEGER NOT NULL
);

CREATE TABLE artists (
    id INTEGER PRIMARY KEY,
    name TEXT NOT NULL,
    name_key TEXT NOT NULL UNIQUE
);

CREATE TABLE albums (
    id INTEGER PRIMARY KEY,
    artist_id INTEGER NOT NULL REFERENCES artists(id),
    title TEXT NOT NULL,
    title_key TEXT NOT NULL,
    image_url TEXT NOT NULL DEFAULT '',
    UNIQUE (artist_id, title_key)
);

CREATE TABLE tracks (
    id INTEGER PRIMARY KEY,
    artist_id INTEGER NOT NULL REFERENCES artists(id),
    title TEXT NOT NULL,
    title_key TEXT NOT NULL,
    duration_ms INTEGER,
    spotify_id TEXT,
    UNIQUE (artist_id, title_key)
);

CREATE TABLE plays (
    id INTEGER PRIMARY KEY,
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    track_id INTEGER NOT NULL REFERENCES tracks(id),
    album_id INTEGER REFERENCES albums(id),
    played_at INTEGER NOT NULL,
    ms_played INTEGER,
    source TEXT NOT NULL,
    UNIQUE (user_id, track_id, played_at)
);

CREATE INDEX plays_user_time ON plays (user_id, played_at);
CREATE INDEX plays_user_track_time ON plays (user_id, track_id, played_at);
