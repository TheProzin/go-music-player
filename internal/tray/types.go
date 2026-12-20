package tray

import (
	"os"
	"os/exec"
	"regexp"
	"strings"
)

// MenuItem é uma entrada do menu da bandeja.
type MenuItem struct {
	ID        int32
	Label     string
	Separator bool
}

// Options descreve o ícone e o menu exibidos na bandeja.
type Options struct {
	ID      string // identificador (ex.: "go-ocm")
	Title   string // título/descrição curta
	Tooltip string // texto extra do tooltip
	Menu    []MenuItem
	// Callbacks rodam em goroutine própria (não bloqueiam o D-Bus).
	OnClick    func(id int32)
	OnActivate func() // clique simples no ícone
}

// Enabled informa se há uma sessão gráfica/D-Bus para hospedar a bandeja.
func Enabled() bool {
	if os.Getenv("GO_TRAY_DISABLED") != "" {
		return false
	}
	if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		return false
	}
	return true
}

// OpenURL abre o endereço no navegador padrão.
func OpenURL(u string) error {
	candidates := [][]string{
		{"xdg-open", u},
		{"gio", "open", u},
		{"sensible-browser", u},
		{"x-www-browser", u},
		{"firefox", u},
	}
	var lastErr error
	for _, c := range candidates {
		bin, err := exec.LookPath(c[0])
		if err != nil {
			continue
		}
		cmd := exec.Command(bin, c[1:]...)
		if err := cmd.Start(); err != nil {
			lastErr = err
			continue
		}
		go func() { _ = cmd.Wait() }()
		return nil
	}
	if lastErr == nil {
		lastErr = exec.ErrNotFound
	}
	return lastErr
}

// browserClasses ajuda a não ativar a janela errada (ex.: um editor aberto
// no projeto) quando procuramos a aba da interface no navegador.
var browserClasses = []string{
	"vivaldi", "chrome", "chromium", "firefox", "navigator", "brave", "opera",
	"epiphany", "librewolf", "waterfox", "qutebrowser", "falkon", "edge",
	"zebra", "safari", "webkit", "palemoon", "seamonkey",
}

// FocusWindow tenta trazer para frente a janela do navegador cujo título
// começa com title. É best-effort: usa xdotool (X11) e, se não der, devolve
// false — a aba aberta também pisca o título por conta própria.
func FocusWindow(title string) bool {
	if title == "" || os.Getenv("DISPLAY") == "" {
		return false
	}
	xdo, err := exec.LookPath("xdotool")
	if err != nil {
		if wm, werr := exec.LookPath("wmctrl"); werr == nil {
			return exec.Command(wm, "-a", title).Run() == nil
		}
		return false
	}

	// Sem ancorar no início: o título da janela pode vir prefixado pelo nome
	// da música ("Faixa — Artista · go-music-player") ou por outro texto.
	out, err := exec.Command(xdo, "search", "--onlyvisible", "--name",
		regexp.QuoteMeta(title)).Output()
	if err != nil {
		return false
	}
	xprop, _ := exec.LookPath("xprop")
	for _, id := range strings.Fields(string(out)) {
		if xprop != "" && !looksLikeBrowser(xprop, id) {
			continue
		}
		if exec.Command(xdo, "windowactivate", "--sync", id).Run() == nil {
			return true
		}
	}
	return false
}

// looksLikeBrowser confere o WM_CLASS da janela antes de ativá-la.
func looksLikeBrowser(xprop, id string) bool {
	out, err := exec.Command(xprop, "-id", id, "WM_CLASS").Output()
	if err != nil {
		return true
	}
	class := strings.ToLower(string(out))
	for _, c := range browserClasses {
		if strings.Contains(class, c) {
			return true
		}
	}
	return false
}
