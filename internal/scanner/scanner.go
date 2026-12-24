package scanner

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dhowden/tag"

	"go-music-player/internal/store"
)

var audioExt = map[string]bool{
	".mp3": true, ".flac": true, ".m4a": true, ".mp4": true, ".aac": true,
	".ogg": true, ".oga": true, ".opus": true, ".wav": true, ".wma": true,
	".aiff": true, ".aif": true, ".webm": true,
}

var skipDirs = map[string]bool{
	".git": true, "node_modules": true, "@eaDir": true,
	"System Volume Information": true, "$RECYCLE.BIN": true,
}

type Progress struct {
	Running    bool     `json:"running"`
	Dirs       []string `json:"dirs"`
	Total      int      `json:"total"`
	Done       int      `json:"done"`
	Added      int      `json:"added"`
	Updated    int      `json:"updated"`
	Skipped    int      `json:"skipped"`
	Errors     int      `json:"errors"`
	Removed    int      `json:"removed"`
	Current    string   `json:"current"`
	Error      string   `json:"error"`
	StartedAt  string   `json:"started_at"`
	FinishedAt string   `json:"finished_at"`
}

type Scanner struct {
	Store   *store.Store
	Dirs    []string
	Workers int
	FFprobe string

	writeMu sync.Mutex
}

func (s *Scanner) Run(ctx context.Context, progress func(Progress)) (Progress, error) {
	if s.Workers <= 0 {
		s.Workers = 4
	}
	if s.FFprobe == "" {
		s.FFprobe, _ = exec.LookPath("ffprobe")
	}

	if len(s.Dirs) == 0 {
		p := Progress{Running: false, Error: "nenhum diretório configurado", FinishedAt: time.Now().Format(time.RFC3339)}
		emitProgress(progress, p)
		return p, errors.New(p.Error)
	}

	p := Progress{Dirs: s.Dirs, Running: true, StartedAt: time.Now().Format(time.RFC3339)}
	emit := func() {
		emitProgress(progress, p)
	}

	seen := make(map[string]bool)
	var files []string
	for _, dir := range s.Dirs {
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() {
			p.Running = false
			p.Error = fmt.Sprintf("diretório inválido: %s", dir)
			p.FinishedAt = time.Now().Format(time.RFC3339)
			emit()
			return p, errors.New(p.Error)
		}
		found, err := collect(dir)
		if err != nil {
			p.Running = false
			p.Error = err.Error()
			p.FinishedAt = time.Now().Format(time.RFC3339)
			emit()
			return p, err
		}
		for _, f := range found {
			if !seen[f] {
				seen[f] = true
				files = append(files, f)
			}
		}
	}
	p.Total = len(files)
	emit()

	existing, err := s.Store.AllTrackMeta()
	if err != nil {
		p.Running = false
		p.Error = err.Error()
		p.FinishedAt = time.Now().Format(time.RFC3339)
		emit()
		return p, err
	}

	type scanResult struct {
		path           string
		track          store.Track
		added, updated bool
		err            error
	}

	jobs := make(chan string)
	results := make(chan scanResult, s.Workers*4)

	var wg sync.WaitGroup
	for i := 0; i < s.Workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for path := range jobs {
				select {
				case <-ctx.Done():
					return
				default:
				}
				t, added, updated, err := s.prepareFileSafe(ctx, path, existing)
				results <- scanResult{path: path, track: t, added: added, updated: updated, err: err}
			}
		}()
	}

	go func() {
		defer close(jobs)
		for _, f := range files {
			select {
			case <-ctx.Done():
				return
			case jobs <- f:
			}
		}
	}()

	go func() {
		wg.Wait()
		close(results)
	}()

	batch := make([]store.Track, 0, 128)
	flush := func() {
		if len(batch) == 0 {
			return
		}
		s.writeMu.Lock()
		err := s.Store.UpsertTracks(batch)
		s.writeMu.Unlock()
		if err != nil {
			p.Errors += len(batch)
		}
		batch = batch[:0]
	}

	for r := range results {
		p.Done++
		switch {
		case r.err != nil:
			p.Errors++
		case r.added:
			p.Added++
			batch = append(batch, r.track)
		case r.updated:
			p.Updated++
			batch = append(batch, r.track)
		default:
			p.Skipped++
		}
		if len(batch) >= 128 {
			flush()
		}
		p.Current = r.path
		emit()
	}
	flush()

	if ctx.Err() != nil {
		p.Running = false
		p.Error = "cancelado"
		p.FinishedAt = time.Now().Format(time.RFC3339)
		emit()
		return p, ctx.Err()
	}

	var orphans []string
	for path, m := range existing {
		if seen[path] || !underAnyRoot(path, s.Dirs) {
			continue
		}
		orphans = append(orphans, m.ID)
	}
	if len(orphans) > 0 {
		if err := s.Store.DeleteTracks(orphans); err == nil {
			p.Removed = len(orphans)
		}
	}

	p.Running = false
	p.Current = ""
	p.FinishedAt = time.Now().Format(time.RFC3339)
	emit()
	return p, nil
}

func underAnyRoot(path string, roots []string) bool {
	for _, root := range roots {
		root = filepath.Clean(root)
		if path == root || strings.HasPrefix(path, root+string(os.PathSeparator)) {
			return true
		}
	}
	return false
}

func emitProgress(progress func(Progress), p Progress) {
	if progress != nil {
		progress(p)
	}
}

func collect(root string) ([]string, error) {
	var files []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			name := d.Name()
			if path != root && (skipDirs[name] || strings.HasPrefix(name, ".Trash")) {
				return filepath.SkipDir
			}
			return nil
		}
		if audioExt[strings.ToLower(filepath.Ext(path))] {
			files = append(files, path)
		}
		return nil
	})
	return files, err
}

func (s *Scanner) prepareFile(ctx context.Context, path string, existing map[string]store.TrackMeta) (track store.Track, added, updated bool, err error) {
	info, statErr := os.Stat(path)
	if statErr != nil {
		return track, false, false, statErr
	}
	mtime := info.ModTime().Unix()
	size := info.Size()

	meta := existing[path]
	if meta.ID != "" && meta.MTime == mtime && meta.Size == size {
		return track, false, false, nil
	}

	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(path), "."))
	title := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	t := store.Track{
		ID:     store.TrackID(path),
		Path:   path,
		Title:  title,
		Format: ext,
		Size:   size,
		MTime:  mtime,
	}

	if m, cover, mime, tagErr := readTags(path); tagErr == nil && m != nil {
		if v := strings.TrimSpace(m.Title()); v != "" {
			t.Title = v
		}
		t.Artist = strings.TrimSpace(m.Artist())
		t.Album = strings.TrimSpace(m.Album())
		t.AlbumArtist = strings.TrimSpace(m.AlbumArtist())
		t.Genre = strings.TrimSpace(m.Genre())
		t.Year = m.Year()
		if n, _ := m.Track(); n > 0 {
			t.TrackNo = n
		}
		if n, _ := m.Disc(); n > 0 {
			t.DiscNo = n
		}
		t.Cover = cover
		t.CoverMime = mime
	}

	t.DurationMS = s.probeDuration(ctx, path)
	t.Bitrate = bitrateBps(t.Size, t.DurationMS)

	updated = meta.ID != ""
	added = !updated
	return t, added, updated, nil
}

// prepareFileSafe isola panics de um arquivo (tag/duração corrompida) para que
// um único item não derrube o processo: vira erro do scan.
func (s *Scanner) prepareFileSafe(ctx context.Context, path string, existing map[string]store.TrackMeta) (t store.Track, added, updated bool, err error) {
	defer func() {
		if r := recover(); r != nil {
			t, added, updated, err = store.Track{}, false, false, fmt.Errorf("arquivo ignorado após panic: %v", r)
		}
	}()
	return s.prepareFile(ctx, path, existing)
}

// bitrateBps calcula o bitrate em bits/s. Duração abaixo de 1 s (jingle,
// clique, interlúdio) resultava em divisão inteira por zero e derrubava o
// processo; aqui devolve 0 nesse caso.
func bitrateBps(size int64, durationMS int64) int {
	secs := durationMS / 1000
	if secs <= 0 || size <= 0 {
		return 0
	}
	return int(size * 8 / secs)
}

func readTags(path string) (meta tag.Metadata, cover []byte, mime string, err error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, "", err
	}
	defer f.Close()

	defer func() {
		if r := recover(); r != nil {
			meta, cover, mime = nil, nil, ""
			err = fmt.Errorf("panic lendo tags: %v", r)
		}
	}()

	meta, err = tag.ReadFrom(f)
	if err != nil {
		return nil, nil, "", err
	}
	pic := meta.Picture()
	if pic != nil && len(pic.Data) > 0 && len(pic.Data) <= 8<<20 {
		cover = pic.Data
		mime = pic.MIMEType
		if mime == "" {
			mime = mimeByExt(pic.Ext)
		}
	}
	return meta, cover, mime, nil
}

func mimeByExt(ext string) string {
	switch strings.ToLower(strings.TrimPrefix(ext, ".")) {
	case "jpg", "jpeg":
		return "image/jpeg"
	case "png":
		return "image/png"
	case "webp":
		return "image/webp"
	case "gif":
		return "image/gif"
	}
	return "application/octet-stream"
}

func (s *Scanner) probeDuration(ctx context.Context, path string) int64 {
	if s.FFprobe == "" {
		return 0
	}
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(cctx, s.FFprobe, "-v", "error",
		"-show_entries", "format=duration", "-of", "default=noprint_wrappers=1:nokey=1", path).Output()
	if err != nil {
		return 0
	}
	secs, err := strconv.ParseFloat(strings.TrimSpace(string(out)), 64)
	if err != nil || secs <= 0 {
		return 0
	}
	return int64(secs * 1000)
}

// LogProgress prints a scan progress callback suitable for the CLI.
func LogProgress(p Progress) {
	if p.Running && p.Done > 0 && p.Done%50 != 0 && p.Done != p.Total {
		return
	}
	if p.Running {
		log.Printf("scan %d/%d  +%d ~%d =%d erros=%d", p.Done, p.Total, p.Added, p.Updated, p.Skipped, p.Errors)
		return
	}
	log.Printf("scan concluído: %d arquivos, +%d novos, ~%d atualizados, =%d ignorados, -%d removidos, %d erros",
		p.Total, p.Added, p.Updated, p.Skipped, p.Removed, p.Errors)
}
