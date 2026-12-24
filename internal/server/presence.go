package server

import (
	"encoding/json"
	"net/http"
	"strconv"
	"sync"
	"time"
)

// uiPresenceTTL é o tempo sem heartbeat (aba fechada/congelada) depois do qual
// a aba deixa de contar como aberta.
const uiPresenceTTL = 60 * time.Second

// uiPresence rastreia as abas da interface abertas no navegador. É usado para
// não abrir uma segunda aba quando a aplicação já está aberta.
type uiPresence struct {
	mu      sync.Mutex
	tabs    map[string]time.Time
	focusAt time.Time
}

func newUIPresence() *uiPresence {
	return &uiPresence{tabs: make(map[string]time.Time)}
}

// presence devolve o registro de abas, criando-o na primeira chamada.
func (s *Server) presence() *uiPresence {
	s.uiOnce.Do(func() {
		if s.ui == nil {
			s.ui = newUIPresence()
		}
	})
	return s.ui
}

func (p *uiPresence) touch(id string) {
	if id == "" {
		return
	}
	p.mu.Lock()
	p.tabs[id] = time.Now()
	p.mu.Unlock()
}

func (p *uiPresence) leave(id string) {
	p.mu.Lock()
	delete(p.tabs, id)
	p.mu.Unlock()
}

// active remove abas expiradas e devolve quantas continuam abertas.
func (p *uiPresence) active() int {
	cutoff := time.Now().Add(-uiPresenceTTL)
	p.mu.Lock()
	defer p.mu.Unlock()
	for id, seen := range p.tabs {
		if seen.Before(cutoff) {
			delete(p.tabs, id)
		}
	}
	return len(p.tabs)
}

func (p *uiPresence) requestFocus() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.focusAt = time.Now()
	cutoff := time.Now().Add(-uiPresenceTTL)
	for id, seen := range p.tabs {
		if seen.Before(cutoff) {
			delete(p.tabs, id)
		}
	}
	return len(p.tabs)
}

func (p *uiPresence) focus() time.Time {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.focusAt
}

// focusMillis devolve o pedido de foco em milissegundos (0 se nunca houve).
func (p *uiPresence) focusMillis() int64 {
	f := p.focus()
	if f.IsZero() {
		return 0
	}
	return f.UnixMilli()
}

// handleUIPing registra a aba viva e devolve o pedido de foco pendente.
func (s *Server) handleUIPing(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ID string `json:"id"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	p := s.presence()
	p.touch(body.ID)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"active": p.active(),
		"focus":  p.focusMillis(),
	})
}

// handleUILeave remove a aba (chamado por sendBeacon ao fechar a página).
func (s *Server) handleUILeave(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ID string `json:"id"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	s.presence().leave(body.ID)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleUIState(w http.ResponseWriter, r *http.Request) {
	p := s.presence()
	writeJSON(w, http.StatusOK, map[string]any{
		"active": p.active(),
		"focus":  p.focusMillis(),
		"ttl_ms": uiPresenceTTL.Milliseconds(),
	})
}

// handleUIFocus pede para a aba aberta piscar/focar (usado pelo launcher).
func (s *Server) handleUIFocus(w http.ResponseWriter, r *http.Request) {
	n := s.presence().requestFocus()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "delivered": n})
}

// handleUIOpenIntent responde "skip" quando já existe aba aberta e "open" caso
// contrário. O launcher usa isso para não abrir uma aba repetida.
func (s *Server) handleUIOpenIntent(w http.ResponseWriter, r *http.Request) {
	p := s.presence()
	if p.active() > 0 {
		p.requestFocus()
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("skip"))
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte("open"))
}

// handleUIFocusWait é um long-poll: responde assim que houver um novo pedido de
// foco, para a aba reagir na hora (em vez de esperar o próximo heartbeat).
func (s *Server) handleUIFocusWait(w http.ResponseWriter, r *http.Request) {
	since, _ := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64)
	p := s.presence()
	// Long-poll curto: cada aba ocupa uma conexão HTTP/1.1 enquanto espera.
	// 25 s estourava o limite de ~6 conexões por host com poucas abas abertas
	// (o app.js de uma aba nova ficava na fila e a UI parecia travada).
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(1500 * time.Millisecond)
	defer tick.Stop()
	for {
		if f := p.focusMillis(); f > since {
			writeJSON(w, http.StatusOK, map[string]any{"focus": f})
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-deadline.C:
			writeJSON(w, http.StatusOK, map[string]any{"focus": since})
			return
		case <-tick.C:
		}
	}
}
