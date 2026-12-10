ALTER TABLE artists ADD COLUMN spotify_id TEXT;
ALTER TABLE albums ADD COLUMN spotify_id TEXT;
ALTER TABLE spotify_auth ADD COLUMN revoked_at INTEGER;
