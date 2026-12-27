package plexapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/inknironapps/bask-media-server/internal/store"
)

// The devices an account plays on, and asking them all to update.
//
// The server passes on a version number and nothing else. It never says where
// to get it: each device goes to the place it always gets releases from, so a
// server somebody else runs cannot hand a device software of its choosing.

type clientDevice struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Platform  string    `json:"platform"`
	Version   string    `json:"version"`
	Updatable bool      `json:"updatable"`
	Note      string    `json:"note,omitempty"`
	Wanted    string    `json:"wanted,omitempty"`
	SeenAt    time.Time `json:"seenAt"`
}

var versionNumber = regexp.MustCompile(`^\d{1,5}(\.\d{1,5}){1,3}$`)

func readBody(w http.ResponseWriter, r *http.Request, into any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(into); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return false
	}
	return true
}

func answerJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(value)
}

// clipped keeps a client's own words to a length worth showing.
func clipped(text string, limit int) string {
	runes := []rune(strings.TrimSpace(text))
	return string(runes[:min(len(runes), limit)])
}

// seeDevice is a device saying what it is, and being told what is wanted.
func (s *Server) seeDevice(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var body clientDevice
	if !readBody(w, r, &body) {
		return
	}
	if len(id) > 200 || !versionNumber.MatchString(body.Version) {
		http.Error(w, "bad device", http.StatusBadRequest)
		return
	}
	wanted, err := s.Store.SeeClientDevice(r.Context(), userFrom(r.Context()).ID, store.ClientDevice{
		ID: id, Name: clipped(body.Name, 100), Platform: clipped(body.Platform, 40),
		Version: body.Version, Updatable: body.Updatable, Note: clipped(body.Note, 300),
	})
	if err != nil {
		s.fail(w, "record device", err)
		return
	}
	answerJSON(w, map[string]string{"wanted": wanted})
}

func (s *Server) devices(w http.ResponseWriter, r *http.Request) {
	found, err := s.Store.ClientDevices(r.Context(), userFrom(r.Context()).ID)
	if err != nil {
		s.fail(w, "read devices", err)
		return
	}
	out := make([]clientDevice, 0, len(found))
	for _, device := range found {
		out = append(out, clientDevice(device))
	}
	answerJSON(w, map[string]any{"devices": out})
}

// wantVersion asks every device to move to a version, or with an empty one
// withdraws that.
func (s *Server) wantVersion(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Version string `json:"version"`
	}
	if !readBody(w, r, &body) {
		return
	}
	if body.Version != "" && !versionNumber.MatchString(body.Version) {
		http.Error(w, "bad version", http.StatusBadRequest)
		return
	}
	if err := s.Store.WantClientVersion(r.Context(), userFrom(r.Context()).ID, body.Version); err != nil {
		s.fail(w, "ask devices to update", err)
		return
	}
	s.devices(w, r)
}

func (s *Server) forgetDevice(w http.ResponseWriter, r *http.Request) {
	err := s.Store.ForgetClientDevice(r.Context(), userFrom(r.Context()).ID, r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		http.Error(w, "no such device", http.StatusNotFound)
		return
	}
	if err != nil {
		s.fail(w, "forget device", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
