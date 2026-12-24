package server

import (
	"bytes"
	"compress/gzip"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"io/fs"
	"log"
	"mime"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "image/gif"
	_ "image/png"

	"go-music-player/internal/config"
	"go-music-player/internal/scanner"
	"go-music-player/internal/store"
)

//go:embed web
var webFS embed.FS

const (
	coverCacheMax = 96
	// Teto por bytes: 96 capas de até 8 MiB dariam centenas de MB de RSS.
	coverCacheBytesMax  = 32 << 20 // 32 MiB de capas originais
	resizeCacheBytesMax = 32 << 20 // 32 MiB de miniaturas JPEG
)

type coverEntry struct {
	data  []byte
	mime  string
	mtime int64
}

type Server struct {
	Store      *store.Store
	ConfigPath string
	FFprobe    string

	cfgMu sync.Mutex
	cfg   config.Config

	libMu    sync.Mutex
	libCache []byte
	libReady bool

	coverMu    sync.Mutex
	coverCache map[string]coverEntry
	coverOrder []string
	coverBytes int64

	resizeCache map[string][]byte
	resizeOrder []string
	resizeBytes int64

	mu       sync.Mutex
	scanning bool
	progress scanner.Progress
	cancel   context.CancelFunc

	// ui rastreia as abas do navegador (ver presence.go).
	ui     *uiPresence
	uiOnce sync.Once
}

func New(st *store.Store, cfg config.Config, configPath string) *Server {
	return &Server{
		Store:       st,
		ConfigPath:  configPath,
		FFprobe:     resolveFFprobe(cfg.FFprobe),
		cfg:         cfg,
		coverCache:  make(map[string]coverEntry),
		resizeCache: make(map[string][]byte),
		progress: scanner.Progress{
			Dirs: cfg.Dirs,
		},
	}
}

func resolveFFprobe(v string) string {
	switch v {
	case "", "auto":
		p, _ := exec.LookPath("ffprobe")
		return p
	case "off", "none", "false":
		return ""
	}
	return v
}

func (s *Server) configSnapshot() config.Config {
	s.cfgMu.Lock()
	defer s.cfgMu.Unlock()
	cfg := s.cfg
	cfg.Dirs = append([]string(nil), cfg.Dirs...)
	return cfg
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/status", s.handleStatus)
	mux.HandleFunc("GET /api/library", s.handleLibrary)
	mux.HandleFunc("GET /api/tracks", s.handleTracks)
	mux.HandleFunc("GET /api/tracks/{id}", s.handleTrack)
	mux.HandleFunc("POST /api/open/{id}", s.handleOpenTrack)
	mux.HandleFunc("GET /api/stream/{id}", s.handleStream)
	mux.HandleFunc("GET /api/cover/{id}", s.handleCover)
	mux.HandleFunc("POST /api/scan", s.handleScanStart)
	mux.HandleFunc("GET /api/scan", s.handleScanStatus)
	mux.HandleFunc("POST /api/scan/cancel", s.handleScanCancel)
	mux.HandleFunc("GET /api/config", s.handleConfigGet)
	mux.HandleFunc("PUT /api/config", s.handleConfigUpdate)
	mux.HandleFunc("GET /api/autostart", s.handleAutostartGet)
	mux.HandleFunc("POST /api/autostart", s.handleAutostartSet)
	mux.HandleFunc("GET /api/browse", s.handleBrowse)

	// Presença das abas: evita abrir uma segunda aba duplicada.
	mux.HandleFunc("POST /api/ui/ping", s.handleUIPing)
	mux.HandleFunc("POST /api/ui/leave", s.handleUILeave)
	mux.HandleFunc("GET /api/ui/state", s.handleUIState)
	mux.HandleFunc("POST /api/ui/focus", s.handleUIFocus)
	mux.HandleFunc("GET /api/ui/focus-wait", s.handleUIFocusWait)
	mux.HandleFunc("GET /api/ui/open-intent", s.handleUIOpenIntent)

	sub, _ := fs.Sub(webFS, "web")
	staticFS := http.StripPrefix("/static/", http.FileServer(http.FS(sub)))
	mux.HandleFunc("GET /static/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		staticFS.ServeHTTP(w, r)
	})
	mux.HandleFunc("GET /", s.handleIndex)
	return gzipMiddleware(logRequests(mux))
}

func shouldGzip(r *http.Request) bool {
	if !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		return false
	}
	p := r.URL.Path
	if !strings.HasPrefix(p, "/api/") {
		return false
	}
	return !strings.HasPrefix(p, "/api/stream/") && !strings.HasPrefix(p, "/api/cover/")
}

type gzipResponseWriter struct {
	http.ResponseWriter
	gz *gzip.Writer
}

func (w *gzipResponseWriter) Write(b []byte) (int, error) { return w.gz.Write(b) }

func (w *gzipResponseWriter) Flush() {
	_ = w.gz.Flush()
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func gzipMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !shouldGzip(r) {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Add("Vary", "Accept-Encoding")
		gz := gzip.NewWriter(w)
		defer gz.Close()
		next.ServeHTTP(&gzipResponseWriter{ResponseWriter: w, gz: gz}, r)
	})
}

func (s *Server) invalidateLibrary() {
	s.libMu.Lock()
	s.libReady = false
	s.libCache = nil
	s.libMu.Unlock()
}

func (s *Server) invalidateCovers() {
	s.coverMu.Lock()
	s.coverCache = make(map[string]coverEntry)
	s.coverOrder = nil
	s.coverBytes = 0
	s.resizeCache = make(map[string][]byte)
	s.resizeOrder = nil
	s.resizeBytes = 0
	s.coverMu.Unlock()
}

func logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// /api/stream é uma requisição (ou várias, com Range) por faixa/seek:
		// registrar cada uma só polui o log.
		if strings.HasPrefix(r.URL.Path, "/api/stream/") {
			next.ServeHTTP(w, r)
			return
		}
		start := time.Now()
		next.ServeHTTP(w, r)
		if strings.HasPrefix(r.URL.Path, "/api/") && !strings.HasPrefix(r.URL.Path, "/api/ui/") {
			log.Printf("%s %s (%s)", r.Method, r.URL.Path, time.Since(start).Round(time.Millisecond))
		}
	})
}

func noStore(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
	w.Header().Set("Pragma", "no-cache")
	w.Header().Set("Expires", "0")
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	noStore(w)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	data, err := webFS.ReadFile("web/index.html")
	if err != nil {
		http.Error(w, "index não encontrado", http.StatusInternalServerError)
		return
	}
	noStore(w)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(data)
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	st, err := s.Store.Stats()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"dirs":  s.configSnapshot().Dirs,
		"stats": st,
		"scan":  s.scanSnapshot(),
	})
}

func (s *Server) handleLibrary(w http.ResponseWriter, r *http.Request) {
	s.libMu.Lock()
	cached := s.libCache
	ready := s.libReady
	s.libMu.Unlock()

	if ready {
		noStore(w)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(cached)
		return
	}

	artists, err := s.Store.ListArtists()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	albums, err := s.Store.ListAlbums()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	data, err := json.Marshal(map[string]any{"artists": artists, "albums": albums})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	s.libMu.Lock()
	s.libCache = data
	s.libReady = true
	s.libMu.Unlock()

	noStore(w)
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(data)
}

func (s *Server) handleTracks(w http.ResponseWriter, r *http.Request) {
	q := store.TrackFilter{
		Query:  r.URL.Query().Get("q"),
		Field:  r.URL.Query().Get("field"),
		Artist: r.URL.Query().Get("artist"),
		Album:  r.URL.Query().Get("album"),
	}
	q.Limit, _ = strconv.Atoi(r.URL.Query().Get("limit"))
	q.Offset, _ = strconv.Atoi(r.URL.Query().Get("offset"))
	tracks, err := s.Store.ListTracks(q)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"tracks": tracks,
		"count":  len(tracks),
	})
}

func (s *Server) handleTrack(w http.ResponseWriter, r *http.Request) {
	t, err := s.Store.GetTrack(r.PathValue("id"))
	if errors.Is(err, os.ErrNotExist) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "faixa não encontrada"})
		return
	}
	if err != nil {
		if strings.Contains(err.Error(), "no rows") {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "faixa não encontrada"})
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, t)
}

func (s *Server) handleOpenTrack(w http.ResponseWriter, r *http.Request) {
	t, err := s.Store.GetTrack(r.PathValue("id"))
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "faixa não encontrada"})
		return
	}
	if _, err := os.Stat(t.Path); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "arquivo indisponível"})
		return
	}
	if err := revealInFileManager(t.Path); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// revealInFileManager abre o gerenciador de arquivos com o arquivo selecionado.
func revealInFileManager(path string) error {
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = path
	}
	uri := fileURI(abs)

	if dbus, err := exec.LookPath("dbus-send"); err == nil {
		// Timeout curto: se o FileManager1 travar, o handler responde com
		// fallback em vez de segurar a requisição indefinidamente.
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		cmd := exec.CommandContext(ctx, dbus, "--session",
			"--dest=org.freedesktop.FileManager1",
			"--type=method_call",
			"--print-reply",
			"/org/freedesktop/FileManager1",
			"org.freedesktop.FileManager1.ShowItems",
			"array:string:"+uri,
			"string:")
		err = cmd.Run()
		cancel()
		if err == nil {
			return nil
		}
	}

	// Sem seleção: ao menos abre a pasta da faixa.
	return launchFileManager(filepath.Dir(abs))
}

// fileURI monta a URI file:// do caminho pronto para o FileManager1.
//
// O Thunar 4.18 trata cada URI recebida no ShowItems como lista separada por
// vírgulas. Uma vírgula no nome do arquivo (comum em "Artista A, Artista B")
// faz o handler dividir a URI e cair com segfault, então escapamos a vírgula.
func fileURI(abs string) string {
	uri := (&url.URL{Scheme: "file", Path: abs}).String()
	return strings.ReplaceAll(uri, ",", "%2C")
}

// launchFileManager abre a pasta no gerenciador de arquivos padrão.
func launchFileManager(dir string) error {
	if thunar, err := exec.LookPath("thunar"); err == nil {
		cmd := exec.Command(thunar, dir)
		if err := cmd.Start(); err == nil {
			go func() { _ = cmd.Wait() }()
			return nil
		}
	}
	if xdg, err := exec.LookPath("xdg-open"); err == nil {
		cmd := exec.Command(xdg, dir)
		if err := cmd.Start(); err == nil {
			go func() { _ = cmd.Wait() }()
			return nil
		}
	}
	return errors.New("gerenciador de arquivos não disponível")
}

func (s *Server) handleStream(w http.ResponseWriter, r *http.Request) {
	t, err := s.Store.GetTrack(r.PathValue("id"))
	if err != nil {
		http.Error(w, "faixa não encontrada", http.StatusNotFound)
		return
	}
	f, err := os.Open(t.Path)
	if err != nil {
		http.Error(w, "arquivo indisponível", http.StatusNotFound)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		http.Error(w, "arquivo indisponível", http.StatusInternalServerError)
		return
	}
	ct := contentType(t.Path)
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Accept-Ranges", "bytes")
	http.ServeContent(w, r, filepath.Base(t.Path), info.ModTime(), f)
}

func (s *Server) cachedCover(id string) (coverEntry, bool) {
	s.coverMu.Lock()
	defer s.coverMu.Unlock()
	e, ok := s.coverCache[id]
	return e, ok
}

func (s *Server) storeCover(id string, e coverEntry) {
	// Capa sozinha maior que o teto não entra: guardá-la despejaria o cache
	// inteiro (e é servida do disco a cada request, sem prejuízo funcional).
	if int64(len(e.data)) > coverCacheBytesMax {
		return
	}
	s.coverMu.Lock()
	defer s.coverMu.Unlock()
	if old, exists := s.coverCache[id]; exists {
		s.coverBytes -= int64(len(old.data))
	} else {
		s.coverOrder = append(s.coverOrder, id)
	}
	// Despeja as mais antigas até caber na contagem e no teto de bytes.
	for len(s.coverOrder) > coverCacheMax ||
		(s.coverBytes+int64(len(e.data)) > coverCacheBytesMax && len(s.coverOrder) > 1) {
		old := s.coverOrder[0]
		s.coverOrder = s.coverOrder[1:]
		if oe, ok := s.coverCache[old]; ok {
			s.coverBytes -= int64(len(oe.data))
			delete(s.coverCache, old)
		}
	}
	s.coverCache[id] = e
	s.coverBytes += int64(len(e.data))
}

const coverThumbSize = 128

// makeResized reduz a capa para no máximo `max` px e reencoda em JPEG,
// diminuindo o custo de decodificar imagens grandes no navegador.
func makeResized(data []byte, maxSize int) ([]byte, bool) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return nil, false
	}
	if cfg.Width*cfg.Height > 40_000_000 {
		return nil, false
	}
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, false
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w == 0 || h == 0 {
		return nil, false
	}
	scale := float64(maxSize) / float64(max(w, h))
	if scale > 1 {
		scale = 1
	}
	nw, nh := int(float64(w)*scale), int(float64(h)*scale)
	if nw < 1 {
		nw = 1
	}
	if nh < 1 {
		nh = 1
	}
	dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
	for y := 0; y < nh; y++ {
		sy := b.Min.Y + y*h/nh
		for x := 0; x < nw; x++ {
			sx := b.Min.X + x*w/nw
			dst.Set(x, y, src.At(sx, sy))
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: 82}); err != nil {
		return nil, false
	}
	return buf.Bytes(), true
}

// resizeFor devolve a capa redimensionada, usando cache em memória.
func (s *Server) resizeFor(id string, size int, e coverEntry) ([]byte, bool) {
	key := fmt.Sprintf("%s@%d", id, size)
	s.coverMu.Lock()
	if out, ok := s.resizeCache[key]; ok {
		s.coverMu.Unlock()
		return out, true
	}
	s.coverMu.Unlock()

	out, ok := makeResized(e.data, size)
	if !ok {
		return nil, false
	}

	s.coverMu.Lock()
	if old, exists := s.resizeCache[key]; exists {
		s.resizeBytes -= int64(len(old))
	} else {
		s.resizeOrder = append(s.resizeOrder, key)
	}
	for len(s.resizeOrder) > coverCacheMax ||
		(s.resizeBytes+int64(len(out)) > resizeCacheBytesMax && len(s.resizeOrder) > 1) {
		old := s.resizeOrder[0]
		s.resizeOrder = s.resizeOrder[1:]
		if oe, ok := s.resizeCache[old]; ok {
			s.resizeBytes -= int64(len(oe))
			delete(s.resizeCache, old)
		}
	}
	s.resizeCache[key] = out
	s.resizeBytes += int64(len(out))
	s.coverMu.Unlock()
	return out, true
}

func (s *Server) handleCover(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	e, ok := s.cachedCover(id)
	if !ok {
		data, mimeType, mtime, err := s.Store.GetCover(id)
		if err != nil || len(data) == 0 {
			http.NotFound(w, r)
			return
		}
		e = coverEntry{data: data, mime: mimeType, mtime: mtime}
		s.storeCover(id, e)
	}

	size := 0
	if r.URL.Query().Get("thumb") != "" {
		size = coverThumbSize
	}
	if v := r.URL.Query().Get("size"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 32 && n <= 1024 {
			size = n
		}
	}

	if size > 0 {
		if out, ok := s.resizeFor(id, size, e); ok {
			etag := fmt.Sprintf(`"cover-%s-%d-%d"`, id, e.mtime, size)
			w.Header().Set("Content-Type", "image/jpeg")
			w.Header().Set("Cache-Control", "public, max-age=86400")
			w.Header().Set("ETag", etag)
			if r.Header.Get("If-None-Match") == etag {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			_, _ = w.Write(out)
			return
		}
	}

	if e.mime == "" {
		e.mime = http.DetectContentType(e.data)
	}
	etag := fmt.Sprintf(`"cover-%s-%d"`, id, e.mtime)
	w.Header().Set("Content-Type", e.mime)
	w.Header().Set("Cache-Control", "public, max-age=86400")
	w.Header().Set("ETag", etag)
	if match := r.Header.Get("If-None-Match"); match == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	_, _ = w.Write(e.data)
}

func (s *Server) handleScanStart(w http.ResponseWriter, r *http.Request) {
	dirs := s.configSnapshot().Dirs
	if d := r.URL.Query().Get("dir"); d != "" {
		dirs = []string{d}
	}

	s.mu.Lock()
	if s.scanning {
		s.mu.Unlock()
		writeJSON(w, http.StatusConflict, map[string]string{"error": "scan já em andamento"})
		return
	}
	s.scanning = true
	s.progress = scanner.Progress{Dirs: dirs, Running: true, StartedAt: time.Now().Format(time.RFC3339)}
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	s.mu.Unlock()

	go s.runScan(ctx, dirs, s.ffprobeSetting())
	writeJSON(w, http.StatusAccepted, map[string]any{"started": true, "dirs": dirs})
}

// handleScanCancel interrompe um scan em andamento (botão "Parar" da UI).
func (s *Server) handleScanCancel(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	running := s.scanning
	cancel := s.cancel
	s.mu.Unlock()
	if !running || cancel == nil {
		writeJSON(w, http.StatusConflict, map[string]any{"canceled": false, "error": "nenhum scan em andamento"})
		return
	}
	cancel()
	writeJSON(w, http.StatusAccepted, map[string]any{"canceled": true})
}

// handleBrowse lista subpastas de um caminho para o seletor de pastas do app.
func (s *Server) handleBrowse(w http.ResponseWriter, r *http.Request) {
	home, _ := os.UserHomeDir()
	path := strings.TrimSpace(r.URL.Query().Get("path"))
	if path == "" {
		path = home
	}
	path = config.ExpandDir(path)
	if !filepath.IsAbs(path) {
		if abs, err := filepath.Abs(path); err == nil {
			path = abs
		}
	}
	path = filepath.Clean(path)

	info, err := os.Stat(path)
	if err != nil || !info.IsDir() {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "pasta inválida: " + path})
		return
	}

	entries, err := os.ReadDir(path)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	type dirEntry struct {
		Name string `json:"name"`
		Path string `json:"path"`
	}
	dirs := make([]dirEntry, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		dirs = append(dirs, dirEntry{Name: e.Name(), Path: filepath.Join(path, e.Name())})
	}
	sort.Slice(dirs, func(i, j int) bool {
		return strings.ToLower(dirs[i].Name) < strings.ToLower(dirs[j].Name)
	})

	parent := filepath.Dir(path)
	if parent == path {
		parent = ""
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"path":   path,
		"parent": parent,
		"home":   home,
		"dirs":   dirs,
	})
}

func (s *Server) handleConfigGet(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.configSnapshot())
}

func (s *Server) handleConfigUpdate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Dirs    []string `json:"dirs"`
		FFprobe *string  `json:"ffprobe"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "JSON inválido"})
		return
	}

	dirs := make([]string, 0, len(body.Dirs))
	seen := make(map[string]bool)
	for _, raw := range body.Dirs {
		d := strings.TrimSpace(raw)
		if d == "" {
			continue
		}
		if !filepath.IsAbs(d) {
			if abs, err := filepath.Abs(config.ExpandDir(d)); err == nil {
				d = abs
			}
		}
		d = config.ExpandDir(d)
		if seen[d] {
			continue
		}
		info, err := os.Stat(d)
		if err != nil || !info.IsDir() {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "pasta inválida: " + d})
			return
		}
		seen[d] = true
		dirs = append(dirs, d)
	}
	if len(dirs) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "informe pelo menos uma pasta válida"})
		return
	}

	s.cfgMu.Lock()
	effective := s.cfg
	effective.Dirs = dirs
	if body.FFprobe != nil {
		effective.FFprobe = strings.TrimSpace(*body.FFprobe)
	}

	toSave := effective
	if onDisk, exists, lerr := config.Load(s.ConfigPath); lerr == nil && exists {
		toSave = onDisk
		toSave.Dirs = dirs
		toSave.FFprobe = effective.FFprobe
	}
	if err := config.Save(s.ConfigPath, toSave); err != nil {
		s.cfgMu.Unlock()
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "salvando config: " + err.Error()})
		return
	}
	s.cfg = effective
	s.FFprobe = resolveFFprobe(effective.FFprobe)
	s.cfgMu.Unlock()

	s.invalidateLibrary()
	writeJSON(w, http.StatusOK, effective)
}

// ffprobeSetting lê o campo com o mesmo mutex usado na escrita (PUT /api/config).
func (s *Server) ffprobeSetting() string {
	s.cfgMu.Lock()
	defer s.cfgMu.Unlock()
	return s.FFprobe
}

func (s *Server) runScan(ctx context.Context, dirs []string, ffprobe string) {
	sc := &scanner.Scanner{Store: s.Store, Dirs: dirs, Workers: 4, FFprobe: ffprobe}
	p, err := sc.Run(ctx, func(p scanner.Progress) {
		s.mu.Lock()
		s.progress = p
		s.mu.Unlock()
	})
	if err != nil && p.Error == "" {
		if errors.Is(err, context.Canceled) {
			p.Error = "cancelado"
		} else {
			p.Error = err.Error()
		}
	}
	s.mu.Lock()
	s.progress = p
	s.scanning = false
	s.cancel = nil
	s.mu.Unlock()
	s.invalidateLibrary()
	s.invalidateCovers()
	log.Printf("scan finalizado: %d arquivos, +%d novos, ~%d atualizados, -%d removidos, %d erros",
		p.Total, p.Added, p.Updated, p.Removed, p.Errors)
}

func (s *Server) handleScanStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.scanSnapshot())
}

func (s *Server) scanSnapshot() scanner.Progress {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.progress
}

func contentType(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".opus", ".ogg", ".oga":
		return "audio/ogg"
	case ".flac":
		return "audio/flac"
	case ".m4a", ".mp4", ".aac":
		return "audio/mp4"
	case ".wav":
		return "audio/wav"
	case ".webm":
		return "audio/webm"
	case ".wma":
		return "audio/x-ms-wma"
	}
	if ct := mime.TypeByExtension(filepath.Ext(path)); ct != "" {
		return ct
	}
	return "application/octet-stream"
}
