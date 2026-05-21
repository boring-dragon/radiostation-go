// streamer.go — the ICY-style audio broadcaster.
//
// This is the heart of the project. Two responsibilities:
//
//  1. Run a single goroutine that reads the current MP3 file in
//     small chunks and writes each chunk to every connected
//     listener, paced so that the bytes flow at REAL-TIME PLAYBACK
//     RATE. Not faster. The pacing IS the synchronisation.
//
//  2. Expose an HTTP handler at /stream that registers a new
//     listener, writes outgoing chunks to the socket, and cleans
//     up on disconnect.
//
// The clients never see a file URL. They see one never-ending
// audio/mpeg response. They can't seek; they can't rewind; they can
// only hear what's playing right now. That's the whole point of the
// design.
//
// See docs/05-streaming-deep-dive.md for the gnarly details (frame
// alignment, bitrate guessing, slow-consumer policy).
package main

import (
	"io"
	"log"
	"net/http"
	"os"
	"sync"
	"time"
)

// chunkSize controls how granular our paced writes are.
//
//	smaller chunk = smoother pacing, more goroutine wakeups
//	larger chunk  = chunkier audio buffer growth on the client
//
// 2048 bytes at ~40 KB/s (320 kbps) is ~50 ms of audio per chunk.
// Smaller chunks reduce the amount of stale audio that can sit between
// the server and the browser after an admin skip.
const chunkSize = 2048

// clientBufferSize absorbs short browser/network backpressure without
// dropping MP3 bytes. Dropped bytes sound like cuts. We still flush this
// queue on track changes, so admin skips do not have to drain old audio.
const clientBufferSize = 128

// cmdKind names a control command the streamer recognises.
//
// All admin actions (next, previous, restart, jump) are funneled
// through a single `commands` channel that the streamFile loop checks
// between paced chunks. This keeps ALL playlist mutations inside Run's
// single goroutine — no locks needed for command dispatch and no races
// between admin actions and natural EOF.
type cmdKind int

const (
	// cmdNext is sent both for admin "skip to next" and for natural
	// end-of-file. They produce the same outcome: station.Advance().
	cmdNext cmdKind = iota
	cmdPrev
	cmdRestart
	cmdJump
)

type command struct {
	kind    cmdKind
	arg     string // for cmdJump: the track ID to jump to
	natural bool   // true when playback reached EOF without an admin command
}

type Streamer struct {
	station *Station
	broker  *Broker

	mu      sync.RWMutex
	clients map[chan []byte]bool

	// commands carries admin actions into the playback loop. Buffered
	// so that an admin POST handler can fire-and-forget; if multiple
	// commands queue up they'll be applied in order.
	commands chan command
}

func NewStreamer(station *Station, broker *Broker) *Streamer {
	return &Streamer{
		station:  station,
		broker:   broker,
		clients:  make(map[chan []byte]bool),
		commands: make(chan command, 4),
	}
}

// Public control methods. These are safe to call from any goroutine
// (e.g. an HTTP handler). They send into the buffered commands channel
// and return immediately. The actual playlist mutation happens inside
// Run when streamFile receives the command and unwinds.
func (s *Streamer) Next()            { s.send(command{kind: cmdNext}) }
func (s *Streamer) Previous()        { s.send(command{kind: cmdPrev}) }
func (s *Streamer) Restart()         { s.send(command{kind: cmdRestart}) }
func (s *Streamer) JumpTo(id string) { s.send(command{kind: cmdJump, arg: id}) }

func (s *Streamer) SetRepeat(repeat bool) {
	s.station.SetRepeat(repeat)
	s.broker.Broadcast(s.station.CurrentState())
}

func (s *Streamer) send(c command) {
	select {
	case s.commands <- c:
	default:
		// Buffer is full (4 commands already queued). Drop. The admin
		// can click again. This prevents a flood of POSTs from
		// blocking HTTP goroutines.
		log.Printf("admin: dropped %v (commands buffer full)", c.kind)
	}
}

// Run reads the playlist forever. One file at a time. When a file
// ends naturally OR an admin command aborts it, we apply the action
// to the station, then loop.
//
// If the playlist is empty we idle in a slow polling loop, waiting
// for files to be added. (The simple version would crash on
// `playlist[0]`; the idling version lets you start the server before
// dropping in your MP3s.)
func (s *Streamer) Run() {
	for {
		if !s.station.HasTracks() {
			// No music to play. Sleep, then re-check. Restarting the
			// server still picks up new files — this just keeps the
			// process alive in the meantime.
			time.Sleep(2 * time.Second)
			continue
		}

		if !s.station.IsPlaying() {
			s.applyCommand(<-s.commands)
			continue
		}

		ended := s.streamFile(s.station.Current())
		s.applyCommand(ended)
	}
}

func (s *Streamer) applyCommand(cmd command) {
	if cmd.natural && cmd.kind == cmdNext && s.station.IsLastTrack() && !s.station.Repeat() {
		s.station.Stop()
		s.broker.Broadcast(s.station.CurrentState())
		return
	}

	// All state changes are funneled through this one switch — no other
	// code touches the index.
	switch cmd.kind {
	case cmdNext:
		s.station.Advance()
	case cmdPrev:
		s.station.Back()
	case cmdRestart:
		s.station.RestartCurrent()
	case cmdJump:
		if _, ok := s.station.JumpTo(cmd.arg); !ok {
			// Unknown track ID — fall back to advancing.
			s.station.Advance()
		}
	}
}

// streamFile reads track.FilePath from disk and writes its bytes to
// every connected listener, paced so the whole file takes
// ~track.Duration seconds to send.
//
// Returns the command that ended playback. On natural EOF that's
// cmdNext (i.e. "advance to the next track"). On admin action it's
// whatever the admin sent (next/prev/restart/jump). Either way, Run
// receives a uniform "what should happen next" answer.
//
// Pacing math:
//
//	bytesPerSec = streamedAudioBytes / duration
//	wait        = chunkBytes / bytesPerSec
//
// We compute per-track pace from file metadata rather than hardcoding
// it. VBR files still depend on the duration estimate from mp3meta.go.
func (s *Streamer) streamFile(track Track) command {
	f, err := os.Open(track.FilePath)
	if err != nil {
		log.Printf("open %q: %v", track.FilePath, err)
		// Pretend the track ended naturally so we advance past it
		// rather than spinning on a broken file.
		return command{kind: cmdNext, natural: true}
	}
	defer f.Close()

	stat, err := f.Stat()
	if err != nil {
		log.Printf("stat %q: %v", track.FilePath, err)
		return command{kind: cmdNext, natural: true}
	}

	audioStart, audioEnd, err := mp3AudioBounds(f, stat.Size())
	if err != nil {
		log.Printf("locate audio bounds %q: %v", track.FilePath, err)
		return command{kind: cmdNext, natural: true}
	}
	if _, err := f.Seek(audioStart, io.SeekStart); err != nil {
		log.Printf("seek %q: %v", track.FilePath, err)
		return command{kind: cmdNext, natural: true}
	}

	streamBytes := audioEnd - audioStart
	if streamBytes <= 0 || track.Duration <= 0 {
		log.Printf("invalid stream metadata %q: bytes=%d duration=%.3f", track.FilePath, streamBytes, track.Duration)
		return command{kind: cmdNext, natural: true}
	}
	bytesPerSec := float64(streamBytes) / track.Duration

	s.flushClientBuffers()
	log.Printf("now broadcasting: %s — %s", track.Artist, track.Title)
	s.broker.Broadcast(s.station.CurrentState())

	buf := make([]byte, chunkSize)
	remaining := streamBytes
	for {
		// Check commands before reading so admin clicks interrupt quickly,
		// even if the next audio chunk would otherwise be sent immediately.
		select {
		case cmd := <-s.commands:
			return cmd
		default:
		}

		readSize := min(chunkSize, int(remaining))
		n, err := f.Read(buf[:readSize])
		if n > 0 {
			remaining -= int64(n)

			// We must make a *copy* per broadcast or all listeners
			// would share the same slice and racingly read it.
			chunk := make([]byte, n)
			copy(chunk, buf[:n])
			s.broadcast(chunk)

			// Pace after sending. This makes the first chunk of a new track
			// leave immediately, so metadata and audio start closer together.
			wait := time.Duration(float64(n) / bytesPerSec * float64(time.Second))
			timer := time.NewTimer(wait)
			select {
			case cmd := <-s.commands:
				timer.Stop()
				return cmd
			case <-timer.C:
			}

			if remaining == 0 {
				return command{kind: cmdNext, natural: true}
			}
		}
		if err == io.EOF {
			return command{kind: cmdNext, natural: true}
		}
		if err != nil {
			log.Printf("read %q: %v", track.FilePath, err)
			return command{kind: cmdNext, natural: true}
		}
	}
}

// flushClientBuffers discards stale chunks queued inside this Go server.
// It cannot clear bytes already buffered by the browser, but it prevents
// our own per-listener channels from delaying a new track by seconds.
func (s *Streamer) flushClientBuffers() {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for c := range s.clients {
		drainChunks(c)
	}
}

func drainChunks(c chan []byte) {
	for {
		select {
		case <-c:
		default:
			return
		}
	}
}

// mp3AudioBounds returns the byte range that contains MPEG audio frames.
// Streaming ID3 metadata bytes inside one never-ending MP3 response can
// make browser decoders pause or resync during track changes.
func mp3AudioBounds(f *os.File, size int64) (start int64, end int64, err error) {
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return 0, 0, err
	}
	end = size

	var head [10]byte
	n, err := io.ReadFull(f, head[:])
	if err != nil && err != io.ErrUnexpectedEOF {
		return 0, 0, err
	}
	if n == len(head) && string(head[:3]) == "ID3" {
		bodySize := int64(head[6])<<21 | int64(head[7])<<14 | int64(head[8])<<7 | int64(head[9])
		start = 10 + bodySize
	}

	if size >= 128 {
		if _, err := f.Seek(-128, io.SeekEnd); err != nil {
			return 0, 0, err
		}
		var tail [3]byte
		if _, err := io.ReadFull(f, tail[:]); err != nil {
			return 0, 0, err
		}
		if string(tail[:]) == "TAG" {
			end -= 128
		}
	}

	return start, end, nil
}

// broadcast fans out a chunk to every connected listener.
// Non-blocking: if a listener falls behind, drop its oldest queued
// chunk and keep the newest one. For live radio, being current matters
// more than preserving every byte for a slow client.
func (s *Streamer) broadcast(chunk []byte) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for c := range s.clients {
		sendLive(c, chunk)
	}
}

func sendLive(c chan []byte, chunk []byte) {
	select {
	case c <- chunk:
		return
	default:
	}

	// The queue is full. Make room by discarding one stale chunk, then
	// try once to enqueue the latest audio.
	select {
	case <-c:
	default:
	}
	select {
	case c <- chunk:
	default:
	}
}

// HandleStream is the HTTP handler for /stream. It writes an endless
// audio/mpeg response.
func (s *Streamer) HandleStream(w http.ResponseWriter, r *http.Request) {
	// We deliberately do NOT support Range requests. If a client sends
	// one, we ignore it and serve from "now". For a live stream there
	// is no past to seek into.
	w.Header().Set("Content-Type", "audio/mpeg")
	w.Header().Set("Cache-Control", "no-cache, no-store, no-transform, must-revalidate")
	w.Header().Set("Pragma", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	// No Content-Length — the stream is infinite.

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming not supported", http.StatusInternalServerError)
		return
	}

	// Keep this buffer small. A large buffer makes slow listeners hear an
	// old version of the live station instead of dropping forward to now.
	ch := make(chan []byte, clientBufferSize)
	s.addListener(ch)
	defer s.removeListener(ch)

	for {
		select {
		case <-r.Context().Done():
			return
		case chunk, ok := <-ch:
			if !ok {
				return
			}
			if _, err := w.Write(chunk); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

func (s *Streamer) addListener(c chan []byte) {
	s.mu.Lock()
	s.clients[c] = true
	count := len(s.clients)
	s.mu.Unlock()

	s.station.SetListenerCount(count)
	s.broker.Broadcast(s.station.CurrentState())
	log.Printf("listener joined (total: %d)", count)
}

func (s *Streamer) removeListener(c chan []byte) {
	s.mu.Lock()
	delete(s.clients, c)
	count := len(s.clients)
	s.mu.Unlock()

	s.station.SetListenerCount(count)
	s.broker.Broadcast(s.station.CurrentState())
	log.Printf("listener left (total: %d)", count)
}
