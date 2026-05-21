// broker.go — Server-Sent Events broker for metadata.
//
// The broker has nothing to do with audio bytes. It only delivers
// `now_playing` metadata: track title, artist, listener count, etc.
//
// Subscribers connect to /events. The browser uses EventSource, which
// auto-reconnects on its own when the connection drops. We write tiny
// JSON messages framed as `data: ...\n\n`.
//
// Compared to the audio Streamer, the Broker is much simpler: messages
// are infrequent (track changes + a 5s heartbeat), so we don't need
// careful pacing.
package main

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"sync"
	"time"
)

type Broker struct {
	station *Station

	mu      sync.RWMutex
	clients map[chan NowPlaying]bool

	broadcast chan NowPlaying
}

func NewBroker(station *Station) *Broker {
	return &Broker{
		station:   station,
		clients:   make(map[chan NowPlaying]bool),
		broadcast: make(chan NowPlaying, 16),
	}
}

// Run drives the broker's heartbeat. Track-change broadcasts come in
// over the `broadcast` channel. Both end up calling send().
func (b *Broker) Run() {
	heartbeat := time.NewTicker(5 * time.Second)
	defer heartbeat.Stop()

	for {
		select {
		case msg := <-b.broadcast:
			b.send(msg)
		case <-heartbeat.C:
			b.send(b.station.CurrentState())
		}
	}
}

// Broadcast queues a message to all subscribers.
func (b *Broker) Broadcast(msg NowPlaying) {
	select {
	case b.broadcast <- msg:
	default:
		// Channel full — drop. This only happens under pathological
		// conditions (16 messages queued up faster than the broker
		// can process). Acceptable.
	}
}

func (b *Broker) send(msg NowPlaying) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	for c := range b.clients {
		select {
		case c <- msg:
		default:
		}
	}
}

func (b *Broker) addSubscriber() chan NowPlaying {
	c := make(chan NowPlaying, 8)
	b.mu.Lock()
	b.clients[c] = true
	count := len(b.clients)
	b.mu.Unlock()
	log.Printf("metadata subscriber connected (total: %d)", count)
	return c
}

func (b *Broker) removeSubscriber(c chan NowPlaying) {
	b.mu.Lock()
	if _, ok := b.clients[c]; ok {
		delete(b.clients, c)
		close(c)
	}
	count := len(b.clients)
	b.mu.Unlock()
	log.Printf("metadata subscriber disconnected (total: %d)", count)
}

func (b *Broker) HandleSSE(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming not supported", http.StatusInternalServerError)
		return
	}

	c := b.addSubscriber()
	defer b.removeSubscriber(c)

	// Send the current state immediately so the new subscriber sees
	// what's playing without waiting for the next heartbeat.
	if data, err := json.Marshal(b.station.CurrentState()); err == nil {
		fmt.Fprintf(w, "data: %s\n\n", data)
		flusher.Flush()
	}

	for {
		select {
		case <-r.Context().Done():
			return
		case msg, ok := <-c:
			if !ok {
				return
			}
			data, err := json.Marshal(msg)
			if err != nil {
				continue
			}
			if _, err := fmt.Fprintf(w, "data: %s\n\n", data); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}
