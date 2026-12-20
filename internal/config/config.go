package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

// Config guarda as opções que costumam ser passadas por linha de comando.
type Config struct {
	Addr    string   `json:"addr"`
	DB      string   `json:"db"`
	Dirs    []string `json:"dirs"`
	FFprobe string   `json:"ffprobe"`
}

// Default devolve a configuração usada quando não existe arquivo.
func Default() Config {
	home, err := os.UserHomeDir()
	dir := "."
	if err == nil {
		dir = filepath.Join(home, "Músicas")
	}
	return Config{
		Addr:    "127.0.0.1:7080",
		DB:      "./go-music-player.db",
		Dirs:    []string{dir},
		FFprobe: "auto",
	}
}

// Load lê o arquivo JSON. Se ele não existir, devolve os padrões e exists=false.
func Load(path string) (cfg Config, exists bool, err error) {
	cfg = Default()
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return cfg, false, nil
	}
	if err != nil {
		return cfg, false, err
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return Default(), true, err
	}
	cfg.applyDefaults()
	cfg.expandDirs()
	cfg.resolvePaths(filepath.Dir(path))
	return cfg, true, nil
}

// resolvePaths resolve caminhos relativos em relação à pasta do config.
func (c *Config) resolvePaths(base string) {
	if base == "" {
		base = "."
	}
	if abs, err := filepath.Abs(base); err == nil {
		base = abs
	}
	if c.DB != "" && !filepath.IsAbs(c.DB) {
		c.DB = filepath.Join(base, c.DB)
	}
	for i, d := range c.Dirs {
		if d != "" && !filepath.IsAbs(d) {
			c.Dirs[i] = filepath.Join(base, d)
		}
	}
}

// expandDirs troca "~" pelo diretório home do usuário.
func (c *Config) expandDirs() {
	for i, d := range c.Dirs {
		c.Dirs[i] = ExpandDir(d)
	}
}

// WriteDefault cria um arquivo de configuração com os valores padrão.
func WriteDefault(path string) error {
	return Save(path, Default())
}

// Save grava a configuração no arquivo informado.
func Save(path string, cfg Config) error {
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return os.WriteFile(path, data, 0o644)
}

// ExpandDir troca "~" pelo diretório home do usuário.
func ExpandDir(d string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		return d
	}
	if d == "~" {
		return home
	}
	if len(d) > 2 && d[:2] == "~/" {
		return filepath.Join(home, d[2:])
	}
	return d
}

func (c *Config) applyDefaults() {
	d := Default()
	if c.Addr == "" {
		c.Addr = d.Addr
	}
	if c.DB == "" {
		c.DB = d.DB
	}
	if c.FFprobe == "" {
		c.FFprobe = d.FFprobe
	}
	if len(c.Dirs) == 0 {
		c.Dirs = d.Dirs
	}
}
