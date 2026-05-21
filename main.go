// Package main is the entry point of the streaming radio station.
//
// Architecture in one paragraph:
//
//	The Streamer reads MP3 files in sequence and writes their bytes to
//	every connected audio listener at real-time playback speed. The
//	Broker pushes "now playing" metadata to every UI subscriber via
//	Server-Sent Events. There are exactly TWO endpoints the browser
//	talks to: /stream (the audio) and /events (the metadata). The
//	underlying MP3 files are NEVER exposed.
//
// Read docs/01-overview.md for the full picture.
package main

import (
	"log"
	"net/http"
	"os"
)

func main() {
	station := NewStation()
	broker := NewBroker(station)
	streamer := NewStreamer(station, broker)
	admin := NewAdmin(station, streamer)

	go broker.Run()
	go streamer.Run()

	mux := http.NewServeMux()
	mux.Handle("/", http.FileServer(http.Dir("web")))
	mux.HandleFunc("/events", broker.HandleSSE)      // metadata
	mux.HandleFunc("/stream", streamer.HandleStream) // audio
	admin.Register(mux)                              // operator controls

	addr := os.Getenv("RADIO_ADDR")
	if addr == "" {
		addr = ":8080"
	}
	log.Printf("radio station listening on %s", displayAddr(addr))
	log.Printf("admin panel:  %s/admin", displayAddr(addr))
	if addr == ":8080" || addr == "0.0.0.0:8080" {
		log.Printf("LAN access: replace localhost with this computer's IP address")
	}
	if err := http.ListenAndServe(addr, mux); err != nil {
		log.Fatal(err)
	}
}

func displayAddr(addr string) string {
	if addr == ":8080" || addr == "0.0.0.0:8080" {
		return "http://localhost:8080"
	}
	return "http://" + addr
}
