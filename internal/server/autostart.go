package server

import (
	"encoding/json"
	"net/http"

	"go-music-player/internal/autostart"
)

func (s *Server) handleAutostartGet(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, autostart.Snapshot())
}

func (s *Server) handleAutostartSet(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Enabled *bool `json:"enabled"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "JSON inválido"})
		return
	}
	if body.Enabled == nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "informe enabled"})
		return
	}

	code := http.StatusOK
	if *body.Enabled {
		if err := autostart.Enable(); err != nil {
			st := autostart.Snapshot()
			st.Enabled = false
			st.Error = err.Error()
			code = http.StatusConflict
			if st.Available {
				code = http.StatusInternalServerError
			}
			writeJSON(w, code, st)
			return
		}
	} else if err := autostart.Disable(); err != nil {
		st := autostart.Snapshot()
		st.Enabled = false
		st.Error = err.Error()
		writeJSON(w, http.StatusInternalServerError, st)
		return
	}

	writeJSON(w, code, autostart.Snapshot())
}
