//go:build !linux

package tray

import "errors"

// Tray existe apenas para manter a compilação em plataformas sem D-Bus.
type Tray struct{}

// Start não faz nada fora do Linux.
func Start(opts Options) (*Tray, error) {
	return nil, errors.New("bandeja suportada apenas no Linux")
}

// Stop não faz nada fora do Linux.
func (t *Tray) Stop() {}
