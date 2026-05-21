// admin.go — operator controls.
//
// HTTP endpoints that mutate playlist state. All of them send a
// command into the Streamer's `commands` channel; the Streamer's Run
// loop is the only goroutine that actually changes the playlist
// index. That keeps the design free of cross-goroutine playlist
// races, no matter how many concurrent admin requests come in.
//
// SECURITY NOTE
// =============
// These endpoints are UNAUTHENTICATED. Anyone who can reach :8080
// can skip your tracks. This is fine for a local prototype. For
// anything wider, wrap each admin handler with a token check. The
// simplest sufficient version:
//
//	var adminToken = os.Getenv("ADMIN_TOKEN")
//	func requireToken(h http.HandlerFunc) http.HandlerFunc {
//	  return func(w http.ResponseWriter, r *http.Request) {
//	    if r.Header.Get("X-Admin-Token") != adminToken {
//	      http.Error(w, "forbidden", http.StatusForbidden); return
//	    }
//	    h(w, r)
//	  }
//	}
//
// Then run with `ADMIN_TOKEN=hunter2 go run .` and have the admin UI
// send `X-Admin-Token: hunter2` on every POST. See docs/07-admin-controls.md
// for the full version.
package main

import (
	"encoding/json"
	"log"
	"net/http"
)

// Admin owns the operator-control HTTP handlers. It holds references
// to the Streamer (to send commands) and the Station (to read state
// for the playlist endpoint).
type Admin struct {
	station  *Station
	streamer *Streamer
}

func NewAdmin(station *Station, streamer *Streamer) *Admin {
	return &Admin{station: station, streamer: streamer}
}

// Register installs the admin routes on mux. Every admin route
// requires POST so that simple page-loads can never accidentally
// trigger a skip.
func (a *Admin) Register(mux *http.ServeMux) {
	mux.HandleFunc("/admin/next", a.requirePOST(a.handleNext))
	mux.HandleFunc("/admin/previous", a.requirePOST(a.handlePrevious))
	mux.HandleFunc("/admin/restart", a.requirePOST(a.handleRestart))
	mux.HandleFunc("/admin/jump", a.requirePOST(a.handleJump))
	mux.HandleFunc("/admin/repeat", a.requirePOST(a.handleRepeat))

	mux.HandleFunc("/api/playlist", a.handlePlaylist)
	mux.HandleFunc("/api/state", a.handleState)

	// The admin UI page. Served from the web directory but accessed
	// via a dedicated route so the URL is just `/admin`.
	mux.HandleFunc("/admin", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, "web/admin.html")
	})
}

// requirePOST is a tiny middleware that rejects non-POST methods. We
// could allow GET for convenience, but that lets a malicious link
// (e.g. <img src="http://your-server/admin/next">) trigger a skip
// just by being loaded. POST-only is the safer default.
func (a *Admin) requirePOST(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		h(w, r)
	}
}

func (a *Admin) handleNext(w http.ResponseWriter, r *http.Request) {
	log.Println("admin: next")
	a.streamer.Next()
	w.WriteHeader(http.StatusNoContent)
}

func (a *Admin) handlePrevious(w http.ResponseWriter, r *http.Request) {
	log.Println("admin: previous")
	a.streamer.Previous()
	w.WriteHeader(http.StatusNoContent)
}

func (a *Admin) handleRestart(w http.ResponseWriter, r *http.Request) {
	log.Println("admin: restart")
	a.streamer.Restart()
	w.WriteHeader(http.StatusNoContent)
}

// handleJump accepts the track ID in a query parameter:
//
//	POST /admin/jump?id=2
//
// Using a query param keeps things curl-friendly. A JSON body would
// also work; we just don't need the structure.
func (a *Admin) handleJump(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	if id == "" {
		http.Error(w, "missing id", http.StatusBadRequest)
		return
	}
	// Validate up-front so we can return 404 instead of silently
	// dropping a command that won't match anything.
	found := false
	for _, t := range a.station.Playlist() {
		if t.ID == id {
			found = true
			break
		}
	}
	if !found {
		http.Error(w, "unknown track id", http.StatusNotFound)
		return
	}
	log.Printf("admin: jump to %s", id)
	a.streamer.JumpTo(id)
	w.WriteHeader(http.StatusNoContent)
}

func (a *Admin) handleRepeat(w http.ResponseWriter, r *http.Request) {
	enabled := r.URL.Query().Get("enabled")
	if enabled != "true" && enabled != "false" {
		http.Error(w, "enabled must be true or false", http.StatusBadRequest)
		return
	}
	repeat := enabled == "true"
	log.Printf("admin: repeat %t", repeat)
	a.streamer.SetRepeat(repeat)
	w.WriteHeader(http.StatusNoContent)
}

// handlePlaylist returns the full playlist as JSON so the admin UI
// can render a list of jump targets. FilePath is excluded by the
// `json:"-"` tag on Track, so listeners with this URL still can't
// learn on-disk paths.
func (a *Admin) handlePlaylist(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(a.station.Playlist()); err != nil {
		log.Printf("playlist encode: %v", err)
	}
}

func (a *Admin) handleState(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-cache, no-store, no-transform, must-revalidate")
	if err := json.NewEncoder(w).Encode(a.station.CurrentState()); err != nil {
		log.Printf("state encode: %v", err)
	}
}
