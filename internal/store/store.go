package store

import (
	"crypto/sha1"
	"database/sql"
	"embed"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

//go:embed schema.sql
var schemaFS embed.FS

const TimeLayout = time.RFC3339Nano

type Store struct {
	db *sql.DB
}

type Track struct {
	ID          string    `json:"id"`
	Path        string    `json:"-"`
	Title       string    `json:"title"`
	Artist      string    `json:"artist"`
	Album       string    `json:"album"`
	AlbumArtist string    `json:"album_artist"`
	Genre       string    `json:"genre"`
	TrackNo     int       `json:"track_no"`
	DiscNo      int       `json:"disc_no"`
	Year        int       `json:"year"`
	DurationMS  int64     `json:"duration_ms"`
	Format      string    `json:"format"`
	Bitrate     int       `json:"bitrate"`
	SampleRate  int       `json:"sample_rate"`
	Size        int64     `json:"size"`
	MTime       int64     `json:"mtime"`
	HasCover    bool      `json:"has_cover"`
	AddedAt     time.Time `json:"added_at"`

	Cover     []byte `json:"-"`
	CoverMime string `json:"-"`
}

type TrackMeta struct {
	ID    string
	MTime int64
	Size  int64
}

type ArtistCount struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

type AlbumCount struct {
	Name    string `json:"name"`
	Artist  string `json:"artist"`
	Count   int    `json:"count"`
	CoverID string `json:"cover_id"`
}

type Stats struct {
	Tracks     int   `json:"tracks"`
	Artists    int   `json:"artists"`
	Albums     int   `json:"albums"`
	DurationMS int64 `json:"duration_ms"`
}

type TrackFilter struct {
	Query  string
	Field  string
	Artist string
	Album  string
	Limit  int
	Offset int
}

func Open(path string) (*Store, error) {
	dsn := fmt.Sprintf("file:%s?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=synchronous(NORMAL)", path)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(4)
	schema, err := schemaFS.ReadFile("schema.sql")
	if err != nil {
		db.Close()
		return nil, err
	}
	if _, err := db.Exec(string(schema)); err != nil {
		db.Close()
		return nil, err
	}
	migrated, err := migrateCovers(db)
	if err != nil {
		db.Close()
		return nil, err
	}
	if err := ensureFTS(db, migrated); err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db: db}, nil
}

// ensureFTS cria a tabela full-text e os gatilhos de sincronização.
// forceRebuild é usado após reconstruir a tabela tracks.
func ensureFTS(db *sql.DB, forceRebuild bool) error {
	stmts := []string{
		`CREATE VIRTUAL TABLE IF NOT EXISTS tracks_fts USING fts5(
			title, artist, album, album_artist,
			content='tracks', content_rowid='rowid')`,
		`CREATE TRIGGER IF NOT EXISTS tracks_ai AFTER INSERT ON tracks BEGIN
			INSERT INTO tracks_fts(rowid, title, artist, album, album_artist)
			VALUES (new.rowid, new.title, new.artist, new.album, new.album_artist);
		END`,
		`CREATE TRIGGER IF NOT EXISTS tracks_ad AFTER DELETE ON tracks BEGIN
			INSERT INTO tracks_fts(tracks_fts, rowid, title, artist, album, album_artist)
			VALUES ('delete', old.rowid, old.title, old.artist, old.album, old.album_artist);
		END`,
		`CREATE TRIGGER IF NOT EXISTS tracks_au AFTER UPDATE ON tracks BEGIN
			INSERT INTO tracks_fts(tracks_fts, rowid, title, artist, album, album_artist)
			VALUES ('delete', old.rowid, old.title, old.artist, old.album, old.album_artist);
			INSERT INTO tracks_fts(rowid, title, artist, album, album_artist)
			VALUES (new.rowid, new.title, new.artist, new.album, new.album_artist);
		END`,
	}
	for _, stmt := range stmts {
		if _, err := db.Exec(stmt); err != nil {
			return fmt.Errorf("criando FTS: %w", err)
		}
	}

	rebuild := forceRebuild
	if !rebuild {
		var ftsCount, trackCount int
		_ = db.QueryRow(`SELECT count(*) FROM tracks_fts`).Scan(&ftsCount)
		_ = db.QueryRow(`SELECT count(*) FROM tracks`).Scan(&trackCount)
		rebuild = trackCount > 0 && ftsCount == 0
	}
	if rebuild {
		if _, err := db.Exec(`INSERT INTO tracks_fts(tracks_fts) VALUES('rebuild')`); err != nil {
			return fmt.Errorf("indexando FTS: %w", err)
		}
	}
	return nil
}

func tableColumns(db *sql.DB, table string) (map[string]bool, error) {
	rows, err := db.Query(fmt.Sprintf("PRAGMA table_info(%s)", table))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols := map[string]bool{}
	for rows.Next() {
		var cid, notNull, pk int
		var name, ctype string
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &ctype, &notNull, &dflt, &pk); err != nil {
			return nil, err
		}
		cols[name] = true
	}
	return cols, rows.Err()
}

// migrateCovers move as capas da tabela tracks (formato antigo) para a tabela
// covers e reconstrói tracks sem os BLOBs, que inflavam as consultas.
func migrateCovers(db *sql.DB) (bool, error) {
	cols, err := tableColumns(db, "tracks")
	if err != nil {
		return false, err
	}
	if !cols["cover"] {
		return false, nil
	}

	tx, err := db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()

	stmts := []string{
		`CREATE TABLE IF NOT EXISTS covers (
			track_id TEXT PRIMARY KEY,
			mime     TEXT NOT NULL DEFAULT '',
			data     BLOB NOT NULL
		)`,
		`INSERT OR IGNORE INTO covers(track_id, mime, data)
			SELECT id, COALESCE(cover_mime, ''), cover FROM tracks WHERE cover IS NOT NULL`,
		`CREATE TABLE tracks_new (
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
		)`,
		`INSERT INTO tracks_new (id, path, title, artist, album, album_artist, genre,
			track_no, disc_no, year, duration_ms, format, bitrate, sample_rate, size,
			mtime, has_cover, added_at)
			SELECT id, path, title, artist, album, album_artist, genre,
			track_no, disc_no, year, duration_ms, format, bitrate, sample_rate, size,
			mtime, CASE WHEN cover IS NOT NULL THEN 1 ELSE 0 END, added_at FROM tracks`,
		`DROP TABLE tracks`,
		`ALTER TABLE tracks_new RENAME TO tracks`,
		`CREATE INDEX IF NOT EXISTS idx_tracks_artist ON tracks(artist)`,
		`CREATE INDEX IF NOT EXISTS idx_tracks_album ON tracks(album)`,
		`CREATE INDEX IF NOT EXISTS idx_tracks_path ON tracks(path)`,
		`CREATE INDEX IF NOT EXISTS idx_tracks_album_artist ON tracks(album_artist, album)`,
	}
	for _, stmt := range stmts {
		if _, err := tx.Exec(stmt); err != nil {
			return false, fmt.Errorf("migrando capas: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	_, _ = db.Exec(`VACUUM`)
	return true, nil
}

func (s *Store) Close() error { return s.db.Close() }

func now() time.Time { return time.Now().UTC() }

func TrackID(path string) string {
	sum := sha1.Sum([]byte(path))
	return "trk_" + hex.EncodeToString(sum[:])[:16]
}

func (s *Store) GetTrackMeta(path string) (TrackMeta, error) {
	var m TrackMeta
	err := s.db.QueryRow(`SELECT id, mtime, size FROM tracks WHERE path = ?`, path).
		Scan(&m.ID, &m.MTime, &m.Size)
	if err == sql.ErrNoRows {
		return m, nil
	}
	return m, err
}

func (s *Store) UpsertTrack(t Track) error {
	return s.UpsertTracks([]Track{t})
}

// UpsertTracks grava várias faixas numa única transação (scan em lote).
func (s *Store) UpsertTracks(tracks []Track) error {
	if len(tracks) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	trackStmt, err := tx.Prepare(`INSERT INTO tracks (
		id, path, title, artist, album, album_artist, genre, track_no, disc_no, year,
		duration_ms, format, bitrate, sample_rate, size, mtime, has_cover, added_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(path) DO UPDATE SET
			title=excluded.title, artist=excluded.artist, album=excluded.album,
			album_artist=excluded.album_artist, genre=excluded.genre,
			track_no=excluded.track_no, disc_no=excluded.disc_no, year=excluded.year,
			duration_ms=excluded.duration_ms, format=excluded.format,
			bitrate=excluded.bitrate, sample_rate=excluded.sample_rate,
			size=excluded.size, mtime=excluded.mtime,
			has_cover=CASE WHEN tracks.has_cover > excluded.has_cover
				THEN tracks.has_cover ELSE excluded.has_cover END`)
	if err != nil {
		return err
	}
	defer trackStmt.Close()

	coverStmt, err := tx.Prepare(`INSERT INTO covers (track_id, mime, data) VALUES (?, ?, ?)
		ON CONFLICT(track_id) DO UPDATE SET mime=excluded.mime, data=excluded.data`)
	if err != nil {
		return err
	}
	defer coverStmt.Close()

	for _, t := range tracks {
		if t.ID == "" {
			t.ID = TrackID(t.Path)
		}
		if t.AddedAt.IsZero() {
			t.AddedAt = now()
		}
		hasCover := 0
		if len(t.Cover) > 0 {
			hasCover = 1
		}
		if _, err := trackStmt.Exec(
			t.ID, t.Path, t.Title, t.Artist, t.Album, t.AlbumArtist, t.Genre,
			t.TrackNo, t.DiscNo, t.Year, t.DurationMS, t.Format, t.Bitrate, t.SampleRate,
			t.Size, t.MTime, hasCover, t.AddedAt.Format(TimeLayout)); err != nil {
			return err
		}
		if len(t.Cover) > 0 {
			if _, err := coverStmt.Exec(t.ID, t.CoverMime, t.Cover); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

// DeleteTracks remove faixas (e suas capas) por id.
func (s *Store) DeleteTracks(ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	delTrack, err := tx.Prepare(`DELETE FROM tracks WHERE id = ?`)
	if err != nil {
		return err
	}
	defer delTrack.Close()
	delCover, err := tx.Prepare(`DELETE FROM covers WHERE track_id = ?`)
	if err != nil {
		return err
	}
	defer delCover.Close()
	for _, id := range ids {
		if _, err := delTrack.Exec(id); err != nil {
			return err
		}
		if _, err := delCover.Exec(id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// AllTrackMeta devolve um mapa path -> metadados de todas as faixas.
func (s *Store) AllTrackMeta() (map[string]TrackMeta, error) {
	rows, err := s.db.Query(`SELECT path, id, mtime, size FROM tracks`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]TrackMeta)
	for rows.Next() {
		var path string
		var m TrackMeta
		if err := rows.Scan(&path, &m.ID, &m.MTime, &m.Size); err != nil {
			return nil, err
		}
		out[path] = m
	}
	return out, rows.Err()
}

func (s *Store) GetTrack(id string) (Track, error) {
	var t Track
	var added string
	err := s.db.QueryRow(`SELECT id, path, title, artist, album, album_artist, genre,
		track_no, disc_no, year, duration_ms, format, bitrate, sample_rate, size, mtime,
		has_cover, added_at FROM tracks WHERE id = ?`, id).
		Scan(&t.ID, &t.Path, &t.Title, &t.Artist, &t.Album, &t.AlbumArtist, &t.Genre,
			&t.TrackNo, &t.DiscNo, &t.Year, &t.DurationMS, &t.Format, &t.Bitrate, &t.SampleRate,
			&t.Size, &t.MTime, &t.HasCover, &added)
	if err != nil {
		return t, err
	}
	t.AddedAt, _ = time.Parse(TimeLayout, added)
	return t, nil
}

func (s *Store) GetCover(id string) ([]byte, string, int64, error) {
	var data []byte
	var mime string
	var mtime int64
	err := s.db.QueryRow(`SELECT c.data, c.mime, t.mtime
		FROM covers c JOIN tracks t ON t.id = c.track_id
		WHERE c.track_id = ?`, id).Scan(&data, &mime, &mtime)
	if err != nil {
		return nil, "", 0, err
	}
	return data, mime, mtime, nil
}

// ftsQuery transforma a busca do usuário numa expressão FTS5 segura
// (cada termo entre aspas, com prefixo), opcionalmente restrita a um campo.
func ftsQuery(field, s string) string {
	terms := strings.Fields(s)
	parts := make([]string, 0, len(terms))
	for _, term := range terms {
		term = strings.ReplaceAll(term, `"`, `""`)
		t := `"` + term + `"*`
		switch field {
		case "title", "album":
			parts = append(parts, field+":"+t)
		case "artist":
			parts = append(parts, "(artist:"+t+` OR album_artist:`+t+")")
		default:
			parts = append(parts, t)
		}
	}
	return strings.Join(parts, " ")
}

func (s *Store) ListTracks(f TrackFilter) ([]Track, error) {
	var where []string
	var args []any
	if q := strings.TrimSpace(f.Query); q != "" {
		where = append(where, `tracks.rowid IN (SELECT rowid FROM tracks_fts WHERE tracks_fts MATCH ?)`)
		args = append(args, ftsQuery(f.Field, q))
	}
	if f.Artist != "" {
		where = append(where, `artist = ?`)
		args = append(args, f.Artist)
	}
	if f.Album != "" {
		where = append(where, `album = ?`)
		args = append(args, f.Album)
	}
	q := `SELECT id, path, title, artist, album, album_artist, genre, track_no, disc_no, year,
		duration_ms, format, bitrate, sample_rate, size, mtime, has_cover, added_at
		FROM tracks`
	if len(where) > 0 {
		q += " WHERE " + strings.Join(where, " AND ")
	}
	q += ` ORDER BY artist COLLATE NOCASE, album COLLATE NOCASE, disc_no, track_no, title COLLATE NOCASE`
	limit := f.Limit
	if limit <= 0 || limit > 5000 {
		limit = 5000
	}
	q += " LIMIT ? OFFSET ?"
	args = append(args, limit, f.Offset)

	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Track, 0, 64)
	for rows.Next() {
		var t Track
		var added string
		if err := rows.Scan(&t.ID, &t.Path, &t.Title, &t.Artist, &t.Album, &t.AlbumArtist,
			&t.Genre, &t.TrackNo, &t.DiscNo, &t.Year, &t.DurationMS, &t.Format, &t.Bitrate,
			&t.SampleRate, &t.Size, &t.MTime, &t.HasCover, &added); err != nil {
			return nil, err
		}
		t.AddedAt, _ = time.Parse(TimeLayout, added)
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) ListArtists() ([]ArtistCount, error) {
	rows, err := s.db.Query(`SELECT artist, COUNT(*) FROM tracks WHERE artist <> ''
		GROUP BY artist ORDER BY artist COLLATE NOCASE`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ArtistCount{}
	for rows.Next() {
		var a ArtistCount
		if err := rows.Scan(&a.Name, &a.Count); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) ListAlbums() ([]AlbumCount, error) {
	rows, err := s.db.Query(`SELECT album, album_artist, COUNT(*),
		COALESCE(MAX(CASE WHEN has_cover = 1 THEN id END), '')
		FROM tracks WHERE album <> ''
		GROUP BY album, album_artist ORDER BY album COLLATE NOCASE`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AlbumCount{}
	for rows.Next() {
		var a AlbumCount
		if err := rows.Scan(&a.Name, &a.Artist, &a.Count, &a.CoverID); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) Stats() (Stats, error) {
	var st Stats
	err := s.db.QueryRow(`SELECT COUNT(*),
		COUNT(DISTINCT CASE WHEN artist <> '' THEN artist END),
		COUNT(DISTINCT CASE WHEN album <> '' THEN album END),
		COALESCE(SUM(duration_ms), 0) FROM tracks`).
		Scan(&st.Tracks, &st.Artists, &st.Albums, &st.DurationMS)
	return st, err
}
