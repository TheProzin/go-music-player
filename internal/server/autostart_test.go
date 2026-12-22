package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go-music-player/internal/autostart"
)

const autostartEnv = "env GO_MUSIC_PLAYER_AUTOSTART=1 "

func desktopEntry(exec string) string {
	return desktopEntryExec(autostartEnv + exec)
}

// legacyDesktopEntry replica o .desktop gravado antes da variável de ambiente,
// com Exec apontando direto para o executável.
func legacyDesktopEntry(exec string) string {
	return desktopEntryExec(exec)
}

func desktopEntryExec(value string) string {
	return "[Desktop Entry]\n" +
		"Type=Application\n" +
		"Name=go-music-player\n" +
		"Comment=Player de música com servidor e interface web\n" +
		"Exec=" + value + "\n" +
		"Terminal=false\n" +
		"X-GNOME-Autostart-enabled=true\n" +
		"X-GNOME-Autostart-Delay=3\n"
}

func TestAutostartAPI(t *testing.T) {
	configHome := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", configHome)
	t.Setenv("APPIMAGE", "")

	srv := httptest.NewServer((&Server{}).Handler())
	defer srv.Close()

	desktopPath := filepath.Join(configHome, "autostart", "go-music-player.desktop")

	expectedExec := func() string {
		p, err := os.Executable()
		if err != nil {
			t.Fatalf("os.Executable: %v", err)
		}
		if resolved, err := filepath.EvalSymlinks(p); err == nil {
			p = resolved
		}
		return p
	}

	get := func() autostart.Status {
		t.Helper()
		res, err := srv.Client().Get(srv.URL + "/api/autostart")
		if err != nil {
			t.Fatalf("GET /api/autostart: %v", err)
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			t.Fatalf("GET /api/autostart: status %d", res.StatusCode)
		}
		var st autostart.Status
		if err := json.NewDecoder(res.Body).Decode(&st); err != nil {
			t.Fatalf("decodificando GET: %v", err)
		}
		return st
	}

	post := func(enabled bool) (int, autostart.Status) {
		t.Helper()
		body, _ := json.Marshal(map[string]bool{"enabled": enabled})
		res, err := srv.Client().Post(srv.URL+"/api/autostart", "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatalf("POST /api/autostart: %v", err)
		}
		defer res.Body.Close()
		var st autostart.Status
		if err := json.NewDecoder(res.Body).Decode(&st); err != nil {
			t.Fatalf("decodificando POST: %v", err)
		}
		return res.StatusCode, st
	}

	// GET inicial: nada configurado, mas o executável atual é utilizável.
	st := get()
	if st.Enabled {
		t.Fatalf("enabled inicial = true, esperado false")
	}
	if !st.Available {
		t.Fatalf("available inicial = false: %s", st.Error)
	}
	if st.Path != desktopPath {
		t.Fatalf("path = %q, esperado %q", st.Path, desktopPath)
	}
	wantExec := expectedExec()
	if st.Exec != wantExec {
		t.Fatalf("exec = %q, esperado %q", st.Exec, wantExec)
	}

	// Habilitar cria o .desktop com o Exec correto.
	code, st := post(true)
	if code != http.StatusOK {
		t.Fatalf("POST enabled=true: status %d (%s)", code, st.Error)
	}
	if !st.Enabled {
		t.Fatalf("enabled após habilitar = false")
	}
	data, err := os.ReadFile(desktopPath)
	if err != nil {
		t.Fatalf("lendo .desktop: %v", err)
	}
	if got, want := string(data), desktopEntry(wantExec); got != want {
		t.Fatalf("conteúdo do .desktop:\n%s\nesperado:\n%s", got, want)
	}
	info, err := os.Stat(desktopPath)
	if err != nil {
		t.Fatalf("stat .desktop: %v", err)
	}
	if got := info.Mode().Perm(); got != 0o644 {
		t.Fatalf("permissões = %o, esperado 644", got)
	}

	// Repetir não reescreve o arquivo (mtime preservado).
	oldTime := time.Unix(1700000000, 0)
	if err := os.Chtimes(desktopPath, oldTime, oldTime); err != nil {
		t.Fatalf("Chtimes: %v", err)
	}
	code, st = post(true)
	if code != http.StatusOK || !st.Enabled {
		t.Fatalf("segundo POST enabled=true: status %d, enabled=%v", code, st.Enabled)
	}
	info, err = os.Stat(desktopPath)
	if err != nil {
		t.Fatalf("stat após repetir: %v", err)
	}
	if !info.ModTime().Equal(oldTime) {
		t.Fatalf("mtime mudou após repetir: %v (esperado %v)", info.ModTime(), oldTime)
	}

	// Desabilitar remove e é idempotente.
	code, st = post(false)
	if code != http.StatusOK || st.Enabled {
		t.Fatalf("POST enabled=false: status %d, enabled=%v", code, st.Enabled)
	}
	if _, err := os.Stat(desktopPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("arquivo ainda existe após desabilitar: %v", err)
	}
	code, st = post(false)
	if code != http.StatusOK || st.Enabled {
		t.Fatalf("segundo POST enabled=false: status %d, enabled=%v", code, st.Enabled)
	}

	// APPIMAGE tem prioridade e aparece no Exec.
	appImage := "/opt/apps/go-music-player.AppImage"
	t.Setenv("APPIMAGE", appImage)
	st = get()
	if !st.Available || st.Exec != appImage {
		t.Fatalf("com APPIMAGE: available=%v exec=%q (%s)", st.Available, st.Exec, st.Error)
	}
	code, st = post(true)
	if code != http.StatusOK || !st.Enabled {
		t.Fatalf("POST com APPIMAGE: status %d, enabled=%v", code, st.Enabled)
	}
	data, err = os.ReadFile(desktopPath)
	if err != nil {
		t.Fatalf("lendo .desktop com APPIMAGE: %v", err)
	}
	if !strings.Contains(string(data), "Exec="+autostartEnv+appImage+"\n") {
		t.Fatalf("Exec do APPIMAGE ausente:\n%s", data)
	}

	// Montagem efêmera: indisponível, GET não habilita e POST devolve erro JSON
	// sem sobrescrever o arquivo existente.
	for _, ephemeral := range []string{
		"/tmp/.mount_goMusic123/go-music-player.AppImage",
		"/tmp/appimage_extracted_456/go-music-player",
	} {
		t.Setenv("APPIMAGE", ephemeral)
		st = get()
		if st.Available || st.Enabled {
			t.Fatalf("%s: available=%v enabled=%v, esperado false/false", ephemeral, st.Available, st.Enabled)
		}
		if st.Error == "" {
			t.Fatalf("%s: error vazio", ephemeral)
		}
		code, st = post(true)
		if code != http.StatusConflict {
			t.Fatalf("%s: POST retornou status %d, esperado %d", ephemeral, code, http.StatusConflict)
		}
		if st.Error == "" {
			t.Fatalf("%s: erro JSON ausente", ephemeral)
		}
		data, err = os.ReadFile(desktopPath)
		if err != nil {
			t.Fatalf("%s: lendo .desktop: %v", ephemeral, err)
		}
		if !strings.Contains(string(data), "Exec="+autostartEnv+appImage+"\n") {
			t.Fatalf("%s: .desktop foi sobrescrito:\n%s", ephemeral, data)
		}
	}
}

func TestAutostartMigraFormatoAntigo(t *testing.T) {
	configHome := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", configHome)
	exec := "/opt/apps/go-music-player.AppImage"
	t.Setenv("APPIMAGE", exec)

	desktopPath := filepath.Join(configHome, "autostart", "go-music-player.desktop")
	if err := os.MkdirAll(filepath.Dir(desktopPath), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(desktopPath, []byte(legacyDesktopEntry(exec)), 0o644); err != nil {
		t.Fatalf("gravando .desktop antigo: %v", err)
	}

	st := autostart.Snapshot()
	if !st.Enabled {
		t.Fatalf("enabled = false para o formato antigo: %s", st.Error)
	}
	if st.Exec != exec {
		t.Fatalf("exec = %q, esperado %q", st.Exec, exec)
	}

	data, err := os.ReadFile(desktopPath)
	if err != nil {
		t.Fatalf("lendo .desktop migrado: %v", err)
	}
	if got, want := string(data), desktopEntry(exec); got != want {
		t.Fatalf("conteúdo migrado:\n%s\nesperado:\n%s", got, want)
	}

	// Já no formato novo, o Snapshot não reescreve o arquivo (mtime preservado).
	oldTime := time.Unix(1700000000, 0)
	if err := os.Chtimes(desktopPath, oldTime, oldTime); err != nil {
		t.Fatalf("Chtimes: %v", err)
	}
	if st := autostart.Snapshot(); !st.Enabled {
		t.Fatalf("enabled = false após migrar: %s", st.Error)
	}
	info, err := os.Stat(desktopPath)
	if err != nil {
		t.Fatalf("stat após migrar: %v", err)
	}
	if !info.ModTime().Equal(oldTime) {
		t.Fatalf("mtime mudou após migrar: %v (esperado %v)", info.ModTime(), oldTime)
	}
}
