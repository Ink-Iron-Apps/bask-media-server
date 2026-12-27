package plexapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/inknironapps/bask-media-server/internal/store"
)

// Settings an account's devices share, which is not something Plex has. The
// path is under /bask so that it can never be mistaken for a part of the
// dialect, and a client that finds nothing there knows it is talking to
// something else.
//
// The server keeps the values and does not read them. What a setting means,
// and which of them should travel at all, is the client's business.

// maxSettingsBody bounds one save.
const maxSettingsBody = 1 << 20

type clientSettings struct {
	Settings map[string]json.RawMessage `json:"settings"`
}

func (s *Server) clientSettings(w http.ResponseWriter, r *http.Request) {
	settings, err := s.Store.ClientSettings(r.Context(), userFrom(r.Context()).ID)
	if err != nil {
		s.fail(w, "read client settings", err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(clientSettings{Settings: settings})
}

// saveClientSettings keeps the settings it is given and leaves the rest, so a
// device sends only what changed on it.
func (s *Server) saveClientSettings(w http.ResponseWriter, r *http.Request) {
	var body clientSettings
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxSettingsBody))
	if err := decoder.Decode(&body); err != nil {
		http.Error(w, "bad settings", http.StatusBadRequest)
		return
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		http.Error(w, "bad settings", http.StatusBadRequest)
		return
	}
	for key, value := range body.Settings {
		if key == "" || len(key) > store.MaxClientSettingKey || len(value) > store.MaxClientSettingValue {
			http.Error(w, "bad setting", http.StatusBadRequest)
			return
		}
	}
	err := s.Store.SaveClientSettings(r.Context(), userFrom(r.Context()).ID, body.Settings)
	if errors.Is(err, store.ErrTooManySettings) {
		http.Error(w, "too many settings", http.StatusRequestEntityTooLarge)
		return
	}
	if err != nil {
		s.fail(w, "save client settings", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
