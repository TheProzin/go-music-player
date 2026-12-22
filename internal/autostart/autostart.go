// Package autostart gerencia a entrada .desktop que inicia o player junto
// com a sessão do usuário.
package autostart

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	appName  = "go-music-player"
	fileName = "go-music-player.desktop"
)

// autostartEnv marca no campo Exec que a inicialização veio do autostart do
// sistema. O launcher lê GO_MUSIC_PLAYER_AUTOSTART e, nesse caso, não abre a
// aba do navegador no login.
const autostartEnv = "env GO_MUSIC_PLAYER_AUTOSTART=1 "

// Status é o estado exibido pela API e pela UI.
type Status struct {
	Enabled   bool   `json:"enabled"`
	Available bool   `json:"available"`
	Path      string `json:"path"`
	Exec      string `json:"exec"`
	Error     string `json:"error,omitempty"`
}

// Dir devolve a pasta de autostart do usuário:
// ${XDG_CONFIG_HOME:-$HOME/.config}/autostart.
func Dir() string {
	base := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME"))
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			home = "."
		}
		base = filepath.Join(home, ".config")
	}
	return filepath.Join(base, "autostart")
}

// Path devolve o arquivo .desktop gerenciado.
func Path() string {
	return filepath.Join(Dir(), fileName)
}

// CurrentExec resolve o executável que deve ser gravado no campo Exec.
// APPIMAGE tem prioridade; caso contrário usa o próprio binário, resolvendo
// symlinks. Montagens temporárias de AppImage são recusadas.
func CurrentExec() (string, error) {
	exec := strings.TrimSpace(os.Getenv("APPIMAGE"))
	if exec == "" {
		p, err := os.Executable()
		if err != nil {
			return "", fmt.Errorf("descobrindo o executável: %w", err)
		}
		exec = p
		if resolved, err := filepath.EvalSymlinks(p); err == nil {
			exec = resolved
		}
	}
	if !filepath.IsAbs(exec) {
		if abs, err := filepath.Abs(exec); err == nil {
			exec = abs
		}
	}
	exec = filepath.Clean(exec)
	if isEphemeral(exec) {
		return "", &UnavailableError{Exec: exec}
	}
	return exec, nil
}

// UnavailableError indica que o executável atual vive numa montagem
// temporária e não serve para autostart.
type UnavailableError struct {
	Exec string
}

func (e *UnavailableError) Error() string {
	return fmt.Sprintf("executável em local temporário (%s); use um caminho permanente para habilitar a inicialização automática", e.Exec)
}

func isEphemeral(path string) bool {
	return strings.HasPrefix(path, "/tmp/.mount_") ||
		strings.HasPrefix(path, "/tmp/appimage_extracted_")
}

func entryContent(exec string) string {
	return "[Desktop Entry]\n" +
		"Type=Application\n" +
		"Name=" + appName + "\n" +
		"Comment=Player de música com servidor e interface web\n" +
		"Exec=" + autostartEnv + exec + "\n" +
		"Terminal=false\n" +
		"X-GNOME-Autostart-enabled=true\n" +
		"X-GNOME-Autostart-Delay=3\n"
}

// Enable cria (ou atualiza) a entrada de autostart. Se o conteúdo já for
// idêntico, o arquivo não é reescrito e o mtime é preservado.
func Enable() error {
	exec, err := CurrentExec()
	if err != nil {
		return err
	}
	path := Path()
	content := []byte(entryContent(exec))
	if current, err := os.ReadFile(path); err == nil && bytes.Equal(current, content) {
		return nil
	}
	if err := os.MkdirAll(Dir(), 0o755); err != nil {
		return fmt.Errorf("criando %s: %w", Dir(), err)
	}
	if err := os.WriteFile(path, content, 0o644); err != nil {
		return fmt.Errorf("gravando %s: %w", path, err)
	}
	return nil
}

// Disable remove a entrada de autostart. A ausência do arquivo não é erro.
func Disable() error {
	err := os.Remove(Path())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("removendo %s: %w", Path(), err)
	}
	return nil
}

// Snapshot monta o estado atual. Enabled só é true quando o arquivo existe e
// o Exec aponta para o executável atual.
func Snapshot() Status {
	path := Path()
	st := Status{Path: path}
	exec, err := CurrentExec()
	if err != nil {
		st.Error = err.Error()
		return st
	}
	st.Available = true
	st.Exec = exec
	st.Enabled = matchesExec(path, exec)
	// Quem já tinha autostart no formato antigo (Exec=<caminho>) continua com o
	// toggle ligado, mas migra para o formato com a variável de ambiente. Assim
	// deixa de abrir a aba no login sem precisar desligar e religar o toggle.
	if st.Enabled {
		migrateEntry(path, exec)
	}
	return st
}

// execValue devolve o valor do campo Exec do .desktop.
func execValue(path string) (string, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "Exec=") {
			return strings.TrimSpace(strings.TrimPrefix(line, "Exec=")), true
		}
	}
	return "", false
}

// execTarget extrai o caminho do valor de Exec, aceitando o formato atual
// ("env GO_MUSIC_PLAYER_AUTOSTART=1 <caminho>") e o antigo ("<caminho>").
func execTarget(value string) string {
	return strings.TrimSpace(strings.TrimPrefix(value, autostartEnv))
}

func matchesExec(path, exec string) bool {
	value, ok := execValue(path)
	if !ok {
		return false
	}
	return execTarget(value) == exec
}

// migrateEntry reescreve o .desktop no formato atual quando ele ainda usa o
// formato antigo. Erros de escrita são ignorados: a migração é best-effort e
// não pode invalidar um autostart que já está funcionando.
func migrateEntry(path, exec string) {
	value, ok := execValue(path)
	if !ok || strings.HasPrefix(value, autostartEnv) {
		return
	}
	_ = os.WriteFile(path, []byte(entryContent(exec)), 0o644)
}
