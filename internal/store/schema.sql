PRAGMA journal_mode=WAL;

CREATE TABLE IF NOT EXISTS tracks (
  id           TEXT PRIMARY KEY,
  path         TEXT NOT NULL UNIQUE,
  title        TEXT NOT NULL,
  artist       TEXT NOT NULL DEFAULT '',
  album        TEXT NOT NULL DEFAULT '',
  album_artist TEXT NOT NULL DEFAULT '',
  genre        TEXT NOT NULL DEFAULT '',
  track_no     INTEGER NOT NULL DEFAULT 0,
  disc_no      INTEGER NOT NULL DEFAULT 0,
  year         INTEGER NOT NULL DEFAULT 0,
  duration_ms  INTEGER NOT NULL DEFAULT 0,
  format       TEXT NOT NULL DEFAULT '',
  bitrate      INTEGER NOT NULL DEFAULT 0,
  sample_rate  INTEGER NOT NULL DEFAULT 0,
  size         INTEGER NOT NULL DEFAULT 0,
  mtime        INTEGER NOT NULL DEFAULT 0,
  has_cover    INTEGER NOT NULL DEFAULT 0,
  added_at     TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS covers (
  track_id TEXT PRIMARY KEY,
  mime     TEXT NOT NULL DEFAULT '',
  data     BLOB NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_tracks_artist ON tracks(artist);
CREATE INDEX IF NOT EXISTS idx_tracks_album ON tracks(album);
CREATE INDEX IF NOT EXISTS idx_tracks_path ON tracks(path);
CREATE INDEX IF NOT EXISTS idx_tracks_album_artist ON tracks(album_artist, album);
