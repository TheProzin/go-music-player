//go:build linux

// Package tray exibe um ícone na bandeja do sistema usando o protocolo
// StatusNotifierItem (D-Bus) e o menu com.canonical.dbusmenu.
//
// Roda dentro do próprio processo do servidor: o item "Fechar" do menu encerra
// o programa, sem precisar de terminal ou kill por linha de comando.
package tray

import (
	"bytes"
	_ "embed"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"sync"

	"github.com/godbus/dbus/v5"
)

//go:embed icon.png
var defaultIcon []byte

const (
	sniPath     = "/StatusNotifierItem"
	sniIface    = "org.kde.StatusNotifierItem"
	menuPath    = "/MenuBar"
	menuIface   = "com.canonical.dbusmenu"
	propsIface  = "org.freedesktop.DBus.Properties"
	watcherName = "org.kde.StatusNotifierWatcher"
	watcherPath = "/StatusNotifierWatcher"
)

// pixmap corresponde ao tipo (iiay) do protocolo: largura, altura e pixels ARGB32.
type pixmap struct {
	W   int32
	H   int32
	Pix []byte
}

// tooltip corresponde ao tipo (sa(iiay)ss).
type tooltip struct {
	Source   string
	Icon     []pixmap
	Title    string
	Subtitle string
}

// Layout corresponde ao tipo (ia{sv}av) do dbusmenu.
type Layout struct {
	ID       int32
	Props    map[string]dbus.Variant
	Children []dbus.Variant
}

// GroupProps corresponde ao tipo (ia{sv}) do dbusmenu.
type GroupProps struct {
	ID    int32
	Props map[string]dbus.Variant
}

// Tray é o ícone registrado na bandeja.
type Tray struct {
	opts Options
	icon []pixmap

	mu     sync.Mutex
	conn   *dbus.Conn
	name   string
	status string
	closed bool
}

// Start publica o ícone na bandeja do sistema.
func Start(opts Options) (*Tray, error) {
	if !Enabled() {
		return nil, errors.New("sem sessão gráfica (DISPLAY/WAYLAND_DISPLAY)")
	}
	if opts.ID == "" {
		opts.ID = "tray"
	}
	if opts.Title == "" {
		opts.Title = opts.ID
	}

	t := &Tray{opts: opts, status: "Active", icon: makePixmaps(defaultIcon, 22, 32, 48)}

	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return nil, fmt.Errorf("d-bus: %w", err)
	}
	t.conn = conn

	if err := conn.Export(&item{t}, sniPath, sniIface); err != nil {
		conn.Close()
		return nil, fmt.Errorf("exportar ícone: %w", err)
	}
	if err := conn.Export(&itemProps{t}, sniPath, propsIface); err != nil {
		conn.Close()
		return nil, fmt.Errorf("exportar propriedades: %w", err)
	}
	if err := conn.Export(&menu{t}, menuPath, menuIface); err != nil {
		conn.Close()
		return nil, fmt.Errorf("exportar menu: %w", err)
	}
	if err := conn.Export(&menuProps{t}, menuPath, propsIface); err != nil {
		conn.Close()
		return nil, fmt.Errorf("exportar propriedades do menu: %w", err)
	}

	t.name = fmt.Sprintf("org.kde.StatusNotifierItem-%d-1", os.Getpid())
	reply, err := conn.RequestName(t.name, dbus.NameFlagDoNotQueue)
	if err != nil || reply != dbus.RequestNameReplyPrimaryOwner {
		t.name = fmt.Sprintf("org.kde.StatusNotifierItem-%d-%d", os.Getpid(), os.Getppid())
		if _, err := conn.RequestName(t.name, dbus.NameFlagDoNotQueue); err != nil {
			conn.Close()
			return nil, fmt.Errorf("registrar nome no d-bus: %w", err)
		}
	}

	if err := t.register(); err != nil {
		conn.Close()
		return nil, err
	}
	return t, nil
}

// register avisa o watcher (painel) que o ícone existe.
func (t *Tray) register() error {
	obj := t.conn.Object(watcherName, watcherPath)
	err := obj.Call(watcherName+".RegisterStatusNotifierItem", 0, t.name).Err
	if err == nil {
		return nil
	}
	// Alguns hosts aceitam o caminho do objeto em vez do nome do serviço.
	if err2 := obj.Call(watcherName+".RegisterStatusNotifierItem", 0, dbus.ObjectPath(sniPath)).Err; err2 == nil {
		return nil
	}
	return fmt.Errorf("bandeja indisponível (StatusNotifierWatcher): %w", err)
}

// Stop remove o ícone e libera a conexão D-Bus.
func (t *Tray) Stop() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.conn == nil || t.closed {
		return
	}
	t.closed = true
	_ = t.conn.Export(nil, sniPath, sniIface)
	_ = t.conn.Export(nil, sniPath, propsIface)
	_ = t.conn.Export(nil, menuPath, menuIface)
	_ = t.conn.Export(nil, menuPath, propsIface)
	if t.name != "" {
		_, _ = t.conn.ReleaseName(t.name)
	}
	t.conn.Close()
	t.conn = nil
}

// item implementa org.kde.StatusNotifierItem.
type item struct{ t *Tray }

func (i *item) Activate(x, y int32) *dbus.Error {
	if cb := i.t.opts.OnActivate; cb != nil {
		go cb()
	}
	return nil
}

func (i *item) SecondaryActivate(x, y int32) *dbus.Error { return nil }

func (i *item) ContextMenu(x, y int32) *dbus.Error { return nil }

func (i *item) Scroll(delta int32, orientation string) *dbus.Error { return nil }

// itemProps expõe org.freedesktop.DBus.Properties do ícone.
type itemProps struct{ t *Tray }

func (p *itemProps) Get(iface, name string) (dbus.Variant, *dbus.Error) {
	if v, ok := p.all()[name]; ok {
		return v, nil
	}
	return dbus.Variant{}, dbus.MakeFailedError(fmt.Errorf("propriedade desconhecida: %s", name))
}

func (p *itemProps) GetAll(iface string) (map[string]dbus.Variant, *dbus.Error) {
	return p.all(), nil
}

func (p *itemProps) all() map[string]dbus.Variant {
	t := p.t
	return map[string]dbus.Variant{
		"Id":                  dbus.MakeVariant(t.opts.ID),
		"Category":            dbus.MakeVariant("ApplicationStatus"),
		"Status":              dbus.MakeVariant(t.status),
		"WindowId":            dbus.MakeVariant(int32(0)),
		"IconName":            dbus.MakeVariant(t.opts.ID),
		"IconPixmap":          dbus.MakeVariant(t.icon),
		"OverlayIconName":     dbus.MakeVariant(""),
		"OverlayIconPixmap":   dbus.MakeVariant([]pixmap{}),
		"AttentionIconName":   dbus.MakeVariant(""),
		"AttentionIconPixmap": dbus.MakeVariant([]pixmap{}),
		"AttentionMovieName":  dbus.MakeVariant(""),
		"ToolTip":             dbus.MakeVariant(tooltip{Icon: t.icon, Title: t.opts.Title, Subtitle: t.opts.Tooltip}),
		"ItemIsMenu":          dbus.MakeVariant(true),
		"Menu":                dbus.MakeVariant(dbus.ObjectPath(menuPath)),
	}
}

// menu implementa com.canonical.dbusmenu.
type menu struct{ t *Tray }

func (m *menu) GetLayout(parentID int32, depth int32, names []string) (uint32, Layout, *dbus.Error) {
	if parentID == 0 {
		return 1, m.root(), nil
	}
	return 1, m.node(parentID), nil
}

func (m *menu) root() Layout {
	children := make([]dbus.Variant, 0, len(m.t.opts.Menu))
	for _, it := range m.t.opts.Menu {
		children = append(children, dbus.MakeVariant(m.node(it.ID)))
	}
	return Layout{
		ID:       0,
		Props:    map[string]dbus.Variant{"children-display": dbus.MakeVariant("submenu")},
		Children: children,
	}
}

func (m *menu) node(id int32) Layout {
	it, ok := m.t.menuItem(id)
	if !ok {
		return Layout{ID: id, Props: map[string]dbus.Variant{"visible": dbus.MakeVariant(false)}}
	}
	props := map[string]dbus.Variant{
		"label":   dbus.MakeVariant(it.Label),
		"enabled": dbus.MakeVariant(true),
		"visible": dbus.MakeVariant(true),
		"type":    dbus.MakeVariant("standard"),
	}
	if it.Separator {
		props["type"] = dbus.MakeVariant("separator")
	}
	return Layout{ID: id, Props: props}
}

func (m *menu) GetGroupProperties(ids []int32, names []string) ([]GroupProps, *dbus.Error) {
	if len(ids) == 0 {
		ids = make([]int32, 0, len(m.t.opts.Menu)+1)
		ids = append(ids, 0)
		for _, it := range m.t.opts.Menu {
			ids = append(ids, it.ID)
		}
	}
	out := make([]GroupProps, 0, len(ids))
	for _, id := range ids {
		if id == 0 {
			out = append(out, GroupProps{ID: 0, Props: m.root().Props})
			continue
		}
		out = append(out, GroupProps{ID: id, Props: m.node(id).Props})
	}
	return out, nil
}

// menuEvent é um evento do dbusmenu: (id, eventId, data, timestamp).
type menuEvent struct {
	ID        int32
	EventID   string
	Data      dbus.Variant
	Timestamp uint32
}

func (m *menu) dispatch(id int32, eventID string) {
	if eventID != "clicked" {
		return
	}
	it, ok := m.t.menuItem(id)
	if !ok || it.Separator {
		return
	}
	if cb := m.t.opts.OnClick; cb != nil {
		go cb(id)
	}
}

func (m *menu) Event(id int32, eventID string, data dbus.Variant, timestamp uint32) *dbus.Error {
	m.dispatch(id, eventID)
	return nil
}

// EventGroup é usado por hosts (ex.: xfce4-panel/libsystray) que enviam
// vários cliques de uma vez. Sem este método o clique em "Fechar" falhava
// com UnknownMethod e o aplicativo não encerrava.
func (m *menu) EventGroup(events []menuEvent) *dbus.Error {
	for _, ev := range events {
		m.dispatch(ev.ID, ev.EventID)
	}
	return nil
}

func (m *menu) AboutToShow(id int32) (bool, *dbus.Error) { return false, nil }

func (m *menu) AboutToShowGroup(ids []int32) ([]int32, []int32, *dbus.Error) {
	return nil, nil, nil
}

// menuProps expõe org.freedesktop.DBus.Properties do menu.
type menuProps struct{ t *Tray }

func (p *menuProps) Get(iface, name string) (dbus.Variant, *dbus.Error) {
	if v, ok := p.all()[name]; ok {
		return v, nil
	}
	return dbus.Variant{}, dbus.MakeFailedError(fmt.Errorf("propriedade desconhecida: %s", name))
}

func (p *menuProps) GetAll(iface string) (map[string]dbus.Variant, *dbus.Error) {
	return p.all(), nil
}

func (p *menuProps) all() map[string]dbus.Variant {
	return map[string]dbus.Variant{
		"Version":       dbus.MakeVariant(uint32(3)),
		"TextDirection": dbus.MakeVariant("ltr"),
		"Status":        dbus.MakeVariant("normal"),
		"IconThemePath": dbus.MakeVariant([]string{}),
	}
}

func (t *Tray) menuItem(id int32) (MenuItem, bool) {
	for _, it := range t.opts.Menu {
		if it.ID == id {
			return it, true
		}
	}
	return MenuItem{}, false
}

// makePixmaps decodifica o PNG e gera versões quadradas em ARGB32.
func makePixmaps(data []byte, sizes ...int) []pixmap {
	if len(data) == 0 {
		return nil
	}
	src, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return nil
	}
	out := make([]pixmap, 0, len(sizes))
	for _, size := range sizes {
		if size <= 0 {
			continue
		}
		img := scaleToSquare(src, size)
		out = append(out, pixmap{W: int32(size), H: int32(size), Pix: toARGB32(img)})
	}
	return out
}

func scaleToSquare(src image.Image, size int) *image.NRGBA {
	dst := image.NewNRGBA(image.Rect(0, 0, size, size))
	b := src.Bounds()
	sw, sh := b.Dx(), b.Dy()
	if sw <= 0 || sh <= 0 {
		return dst
	}
	dw, dh := size, size
	if sw != sh {
		if sw > sh {
			dh = size * sh / sw
		} else {
			dw = size * sw / sh
		}
		if dw < 1 {
			dw = 1
		}
		if dh < 1 {
			dh = 1
		}
	}
	ox, oy := (size-dw)/2, (size-dh)/2
	for y := 0; y < dh; y++ {
		for x := 0; x < dw; x++ {
			sx := b.Min.X + x*sw/dw
			sy := b.Min.Y + y*sh/dh
			c := color.NRGBAModel.Convert(src.At(sx, sy)).(color.NRGBA)
			i := dst.PixOffset(ox+x, oy+y)
			dst.Pix[i+0] = c.R
			dst.Pix[i+1] = c.G
			dst.Pix[i+2] = c.B
			dst.Pix[i+3] = c.A
		}
	}
	return dst
}

// toARGB32 converte para o formato do protocolo (A, R, G, B).
func toARGB32(img *image.NRGBA) []byte {
	b := img.Bounds()
	out := make([]byte, 0, b.Dx()*b.Dy()*4)
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			i := img.PixOffset(x, y)
			out = append(out, img.Pix[i+3], img.Pix[i+0], img.Pix[i+1], img.Pix[i+2])
		}
	}
	return out
}
