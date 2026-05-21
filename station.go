// station.go — the radio's metadata model.
//
// The Station tracks WHICH track is currently playing and WHEN it
// started. It no longer drives the timeline (the Streamer does); the
// Streamer calls Advance() when a track finishes.
//
// The station is the source of truth for the SSE metadata channel.
// The Streamer is the source of truth for the actual audio bytes.
// Together they tell a consistent story.
package main

import (
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Track is one song. Note that FilePath is NOT marshalled to JSON —
// the browser must never learn the on-disk paths.
type Track struct {
	ID       string  `json:"id"`
	Title    string  `json:"title"`
	Artist   string  `json:"artist"`
	Duration float64 `json:"duration"` // seconds; informational only

	FilePath string `json:"-"` // intentionally omitted from JSON
}

// NowPlaying is the message we send over SSE. It contains display
// metadata plus small pieces of station state that the UI needs to stay
// honest: repeat mode and whether the broadcast is currently playing.
type NowPlaying struct {
	Type       string `json:"type"`
	Track      Track  `json:"track"`
	StartedAt  int64  `json:"startedAt"`
	ServerTime int64  `json:"serverTime"`
	Listeners  int    `json:"listeners"`
	Repeat     bool   `json:"repeat"`
	Playing    bool   `json:"playing"`
}

type Station struct {
	mu           sync.RWMutex
	playlist     []Track
	currentIndex int
	startedAt    time.Time
	repeat       bool
	playing      bool

	// listenerCount is set from outside (by the Streamer) so the SSE
	// metadata can report current listener count.
	listenerCount int
}

// audioDir is where we look for .mp3 files. Relative to the working
// directory the server was launched from. To use a different folder,
// either symlink to it from here or refactor this to read an env var.
const audioDir = "audio"

// NewStation scans audioDir for .mp3 files and builds the playlist
// automatically. Tracks are sorted alphabetically by filename so the
// order is stable across restarts. Metadata and duration are read by
// mp3meta.go; missing title/artist fall back to sensible defaults.
//
// To add or remove tracks: just drop / delete files in audio/ and
// restart the server. No code changes required.
func NewStation() *Station {
	playlist := loadPlaylist(audioDir)
	if len(playlist) == 0 {
		log.Printf("warning: no .mp3 files found in %q — server will start but the broadcaster will idle", audioDir)
	}
	for _, t := range playlist {
		log.Printf("loaded: %-3s  %s — %s  (%.1fs)", t.ID, t.Artist, t.Title, t.Duration)
	}
	return &Station{
		playlist:  playlist,
		startedAt: time.Now(),
		repeat:    true,
		playing:   len(playlist) > 0,
	}
}

// loadPlaylist enumerates dir, parses each .mp3, and returns the
// resulting Tracks in alphabetical filename order. Errors per file
// are logged but do NOT prevent the rest of the playlist from
// loading — one bad file shouldn't ground the whole station.
func loadPlaylist(dir string) []Track {
	entries, err := os.ReadDir(dir)
	if err != nil {
		log.Printf("readdir %q: %v", dir, err)
		return nil
	}

	// Collect .mp3 filenames and sort them for deterministic order.
	var names []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if !strings.EqualFold(filepath.Ext(e.Name()), ".mp3") {
			continue
		}
		names = append(names, e.Name())
	}
	sort.Strings(names)

	playlist := make([]Track, 0, len(names))
	for i, name := range names {
		path := filepath.Join(dir, name)
		title, artist, duration, err := readMP3Metadata(path)
		if err != nil {
			log.Printf("metadata for %q: %v (using filename fallback)", name, err)
			// Fall back to filename-derived metadata so the track is
			// still usable. Duration of 0 would break the pacing
			// math; estimate from file size assuming 320 kbps.
			title = strings.TrimSuffix(name, filepath.Ext(name))
			artist = "Unknown"
			if fi, statErr := os.Stat(path); statErr == nil {
				duration = float64(fi.Size()) / 40000.0
			} else {
				duration = 180 // last-resort fallback
			}
		}
		playlist = append(playlist, Track{
			ID:       strconv.Itoa(i + 1),
			Title:    title,
			Artist:   artist,
			Duration: duration,
			FilePath: path,
		})
	}
	return playlist
}

// Current returns the currently-playing track, or a zero Track if
// the playlist is empty. The caller should check Track.FilePath != ""
// before trying to stream.
func (s *Station) Current() Track {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(s.playlist) == 0 {
		return Track{}
	}
	return s.playlist[s.currentIndex]
}

// HasTracks reports whether the playlist contains at least one track.
// The Streamer uses this to idle gracefully instead of crashing on
// an empty audio/ directory.
func (s *Station) HasTracks() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.playlist) > 0
}

func (s *Station) IsPlaying() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.playing
}

func (s *Station) IsLastTrack() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.playlist) > 0 && s.currentIndex == len(s.playlist)-1
}

func (s *Station) Repeat() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.repeat
}

func (s *Station) SetRepeat(repeat bool) {
	s.mu.Lock()
	s.repeat = repeat
	s.mu.Unlock()
}

// Stop pauses natural playback without changing currentIndex. This is
// used when repeat is off and the final track reaches EOF: the admin can
// still press Next, Previous, Restart, or Jump to start playback again.
func (s *Station) Stop() {
	s.mu.Lock()
	s.playing = false
	s.mu.Unlock()
}

// Advance moves to the next track and resets startedAt. Returns the new
// current track. Called by the Streamer when a file finishes streaming
// (and on admin "next"). No-op if the playlist is empty.
func (s *Station) Advance() Track {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.playlist) == 0 {
		return Track{}
	}
	s.currentIndex = (s.currentIndex + 1) % len(s.playlist)
	s.startedAt = time.Now()
	s.playing = true
	return s.playlist[s.currentIndex]
}

// Back moves to the previous track in the playlist. Wraps around if
// the current track is the first one. Called on admin "previous".
func (s *Station) Back() Track {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.playlist) == 0 {
		return Track{}
	}
	s.currentIndex = (s.currentIndex - 1 + len(s.playlist)) % len(s.playlist)
	s.startedAt = time.Now()
	s.playing = true
	return s.playlist[s.currentIndex]
}

// RestartCurrent resets startedAt without changing which track is
// playing. The Streamer will re-open the file and start from byte 0.
func (s *Station) RestartCurrent() Track {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.playlist) == 0 {
		return Track{}
	}
	s.startedAt = time.Now()
	s.playing = true
	return s.playlist[s.currentIndex]
}

// JumpTo selects a specific track by ID. Returns (track, true) on
// success or (zero Track, false) if the ID isn't in the playlist.
func (s *Station) JumpTo(id string) (Track, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, t := range s.playlist {
		if t.ID == id {
			s.currentIndex = i
			s.startedAt = time.Now()
			s.playing = true
			return t, true
		}
	}
	return Track{}, false
}

// Playlist returns a defensive copy of the playlist. Callers can
// safely mutate the returned slice without affecting Station state.
// Note: FilePath is still present on each Track here — callers that
// expose this to the network must rely on the json:"-" tag on Track.
func (s *Station) Playlist() []Track {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Track, len(s.playlist))
	copy(out, s.playlist)
	return out
}

// CurrentState builds the message the SSE broker sends. If the
// playlist is empty, returns a placeholder NowPlaying with a "no
// tracks" track so the UI can render something coherent.
func (s *Station) CurrentState() NowPlaying {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var t Track
	if len(s.playlist) == 0 {
		t = Track{ID: "", Title: "(no tracks loaded)", Artist: "Drop MP3s into audio/", Duration: 0}
	} else {
		t = s.playlist[s.currentIndex]
	}
	return NowPlaying{
		Type:       "now_playing",
		Track:      t,
		StartedAt:  s.startedAt.UnixMilli(),
		ServerTime: time.Now().UnixMilli(),
		Listeners:  s.listenerCount,
		Repeat:     s.repeat,
		Playing:    s.playing,
	}
}

// SetListenerCount is called by the Streamer whenever a listener
// joins or leaves. It's stored on Station so that CurrentState() can
// include it in every metadata message without further coordination.
func (s *Station) SetListenerCount(n int) {
	s.mu.Lock()
	s.listenerCount = n
	s.mu.Unlock()
}
