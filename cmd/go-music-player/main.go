package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"go-music-player/internal/config"
	"go-music-player/internal/scanner"
	"go-music-player/internal/server"
	"go-music-player/internal/store"
	"go-music-player/internal/tray"
)

const version = "0.1.0"

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	switch os.Args[1] {
	case "serve":
		cmdServe(os.Args[2:])
	case "scan":
		cmdScan(os.Args[2:])
	case "version", "-v", "--version":
		fmt.Println("go-music-player " + version)
	case "help", "-h", "--help":
		usage()
	default:
		fmt.Fprintf(os.Stderr, "comando desconhecido: %s\n\n", os.Args[1])
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Print(`go-music-player — servidor de música em Go

Uso:
  go-music-player serve [-config ./config.json] [-addr ...] [-db ...] [-dir ...] [-ffprobe ...] [-tray=false]
  go-music-player scan  [-config ./config.json] [-db ...] [-dir ...] [-ffprobe ...]
  go-music-player version

As pastas e demais opções ficam no config.json (criado automaticamente).
Flags passadas na linha de comando sobrepõem os valores do config.

A UI fica em http://127.0.0.1:7080 e é servida pelo próprio binário.
O áudio é decodificado pelo navegador; o processo Go só faz streaming.
`)
}

// loadConfig lê o arquivo de configuração e cria um padrão se ele não existir.
func loadConfig(path string) config.Config {
	cfg, exists, err := config.Load(path)
	if err != nil {
		log.Fatalf("lendo config %s: %v", path, err)
	}
	if !exists {
		if werr := config.WriteDefault(path); werr != nil {
			log.Printf("aviso: não foi possível criar %s: %v", path, werr)
		} else {
			log.Printf("config padrão criado em %s (edite as pastas em \"dirs\")", path)
		}
	}
	return cfg
}

func resolveDirs(flagDir string, cfg config.Config) []string {
	if flagDir != "" {
		return []string{flagDir}
	}
	return cfg.Dirs
}

func firstNonEmpty(flagValue, cfgValue string) string {
	if flagValue != "" {
		return flagValue
	}
	return cfgValue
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

func openStore(dbPath string) *store.Store {
	if dir := filepath.Dir(dbPath); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			log.Fatalf("criando diretório do banco: %v", err)
		}
	}
	st, err := store.Open(dbPath)
	if err != nil {
		log.Fatalf("abrindo banco %s: %v", dbPath, err)
	}
	return st
}

func cmdServe(args []string) {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	configPath := fs.String("config", "./config.json", "arquivo de configuração JSON")
	addr := fs.String("addr", "", "endereço HTTP (sobrepõe config)")
	dbPath := fs.String("db", "", "arquivo SQLite (sobrepõe config)")
	dir := fs.String("dir", "", "diretório único da biblioteca (sobrepõe config.dirs)")
	ffprobe := fs.String("ffprobe", "", "ffprobe: auto, off ou caminho (sobrepõe config)")
	useTray := fs.Bool("tray", true, "ícone na bandeja do sistema (use -tray=false para desligar)")
	_ = fs.Parse(args)

	cfg := loadConfig(*configPath)
	addrValue := firstNonEmpty(*addr, cfg.Addr)
	dbValue := firstNonEmpty(*dbPath, cfg.DB)
	ffprobeValue := firstNonEmpty(*ffprobe, cfg.FFprobe)
	dirs := resolveDirs(*dir, cfg)

	st := openStore(dbValue)
	defer st.Close()

	cfg.Addr = addrValue
	cfg.DB = dbValue
	cfg.Dirs = dirs
	cfg.FFprobe = ffprobeValue
	srv := server.New(st, cfg, *configPath)
	httpSrv := &http.Server{
		Addr:              addrValue,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	// Instância única: se a porta já está ocupada, sai sem derrubar nada.
	ln, err := net.Listen("tcp", addrValue)
	if err != nil {
		if isAddrInUse(err) {
			log.Printf("go-music-player já está rodando em http://%s — nada a fazer", addrValue)
			return
		}
		log.Fatalf("servidor: %v", err)
	}

	go func() {
		log.Printf("go-music-player %s ouvindo em http://%s (biblioteca: %s)", version, addrValue, strings.Join(dirs, ", "))
		if err := httpSrv.Serve(ln); err != nil && err != http.ErrServerClosed {
			log.Fatalf("servidor: %v", err)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)

	quitCh := make(chan struct{})
	var quitOnce sync.Once
	quit := func() { quitOnce.Do(func() { close(quitCh) }) }

	if *useTray {
		url := "http://" + addrValue
		tr, err := tray.Start(tray.Options{
			ID:      "go-music-player",
			Title:   "go-music-player",
			Tooltip: url,
			Menu: []tray.MenuItem{
				{ID: 1, Label: "Abrir no navegador"},
				{ID: 2, Separator: true},
				{ID: 3, Label: "Fechar go-music-player"},
			},
			OnActivate: func() { focusOrOpen(url, "go-music-player") },
			OnClick: func(id int32) {
				switch id {
				case 1:
					focusOrOpen(url, "go-music-player")
				case 3:
					log.Println("fechando pelo ícone da bandeja")
					quit()
				}
			},
		})
		if err != nil {
			log.Printf("bandeja: %v (use -tray=false para silenciar)", err)
		} else {
			defer tr.Stop()
		}
	}

	select {
	case <-stop:
	case <-quitCh:
	}

	// Fecha na hora. Um Shutdown gracioso esperaria as conexões SSE abertas
	// pelo navegador, fazendo o "Fechar" da bandeja parecer não funcionar.
	_ = httpSrv.Close()
	log.Println("encerrado")
}

// focusOrOpen foca a aba já aberta; se não houver nenhuma, abre o navegador.
func focusOrOpen(baseURL, windowTitle string) {
	// Se existe aba e conseguimos trazer a janela para frente, só foca. Se a
	// janela não for encontrada (título dinâmico, outro navegador etc.), abre
	// uma aba mesmo assim — antes o botão simplesmente não fazia nada.
	if focusTab(baseURL) && tray.FocusWindow(windowTitle) {
		return
	}
	openBrowser(baseURL)
}

// openBrowser abre a interface no navegador padrão (sem bloquear).
func openBrowser(url string) {
	if err := tray.OpenURL(url); err != nil {
		log.Printf("não foi possível abrir o navegador: %v", err)
	}
}

// focusTab sinaliza as abas abertas a focarem/piscarem o título.
func focusTab(baseURL string) bool {
	c := &http.Client{Timeout: 2 * time.Second}
	defer c.CloseIdleConnections()
	res, err := c.Post(baseURL+"/api/ui/focus", "application/json", nil)
	if err != nil {
		return false
	}
	defer res.Body.Close()
	var v struct {
		Delivered int `json:"delivered"`
	}
	if json.NewDecoder(res.Body).Decode(&v) != nil {
		return false
	}
	return v.Delivered > 0
}

func isAddrInUse(err error) bool {
	if errors.Is(err, syscall.EADDRINUSE) {
		return true
	}
	return strings.Contains(strings.ToLower(err.Error()), "address already in use")
}

func cmdScan(args []string) {
	fs := flag.NewFlagSet("scan", flag.ExitOnError)
	configPath := fs.String("config", "./config.json", "arquivo de configuração JSON")
	dbPath := fs.String("db", "", "arquivo SQLite (sobrepõe config)")
	dir := fs.String("dir", "", "diretório único da biblioteca (sobrepõe config.dirs)")
	ffprobe := fs.String("ffprobe", "", "ffprobe: auto, off ou caminho (sobrepõe config)")
	_ = fs.Parse(args)

	cfg := loadConfig(*configPath)
	dbValue := firstNonEmpty(*dbPath, cfg.DB)
	ffprobeValue := firstNonEmpty(*ffprobe, cfg.FFprobe)
	dirs := resolveDirs(*dir, cfg)

	st := openStore(dbValue)
	defer st.Close()

	sc := &scanner.Scanner{Store: st, Dirs: dirs, Workers: 4, FFprobe: resolveFFprobe(ffprobeValue)}
	start := time.Now()
	p, err := sc.Run(context.Background(), scanner.LogProgress)
	if err != nil {
		log.Fatalf("scan: %v", err)
	}
	log.Printf("tempo: %s", time.Since(start).Round(time.Millisecond))
	_ = p
}
