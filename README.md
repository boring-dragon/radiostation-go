# radiostation-go

A real internet radio station, built from scratch in Go with two small
MP3-focused dependencies where they remove fragile format parsing.

- Stream audio at real-time playback speed to many simultaneous listeners
- One server-owned live timeline; browser buffering is the only local offset
- Auto-discovers MP3s from `audio/` (reads ID3 tags + computes durations)
- DJ controls at `/admin` — next/previous/restart/jump-to-track/repeat
- Two endpoints: `/stream` (audio) + `/events` (SSE metadata)
- No exposed file URLs

## Run it

```bash
go run .
```

To make it reachable from other devices on your network:

```bash
RADIO_ADDR=0.0.0.0:8080 go run .
```

Then open `http://YOUR_MAC_IP:8080` from another device on the same
network. On macOS you may also need to allow incoming connections for
the Go binary in Firewall settings.

Then:

- `http://localhost:8080` — the listener page (click "Tune in")
- `http://localhost:8080/admin` — the DJ panel

Open two listener tabs and they tune into the same live server stream.
Open the admin panel in a third tab and click Next; listeners reconnect
their audio stream and continue from the current broadcast.

The admin panel also has **Repeat playlist**. It is enabled by default;
turn it off if you want playback to stop after the final track.

If you expose the app through a tunnel such as Cloudflare Tunnel, the UI
also polls `/api/state` every 2 seconds. This is intentional: some
proxies buffer Server-Sent Events, which can make `/events` connect but
not deliver the initial `now_playing` message promptly.

## Architecture, in one paragraph

The **Streamer** reads MP3 files in sequence and writes their bytes
to every connected listener at real-time playback speed. The
**Broker** pushes "now playing" metadata over Server-Sent Events
(SSE). The browser has TWO connections to the server: `/events` for
metadata, `/stream` for audio. The MP3 files on disk are never
exposed via HTTP — there's no `/audio/*` route. The only way to hear
the music is via the live broadcast.

## What's in here

```
.
├── main.go         entry + HTTP routes
├── station.go      playlist (auto-discovered from audio/)
├── streamer.go     ICY-style audio broadcaster
├── broker.go       SSE metadata pub/sub
├── admin.go        DJ control endpoints (next/prev/jump/restart)
├── mp3meta.go      ID3 metadata + robust MP3 duration reader
├── audio/          drop MP3s here, server picks them up at startup
├── web/
│   ├── index.html  listener page
│   ├── app.js      EventSource + <audio src="/stream">
│   ├── admin.html  DJ control panel
│   ├── admin.js    transport + playlist UI
│   ├── style.css   shared
│   └── admin.css   admin-specific
└── docs/           start here ↓
```

## Docs (the point of this project)

Read in order:

1. [`docs/01-overview.md`](docs/01-overview.md) — what & why
2. [`docs/02-getting-started.md`](docs/02-getting-started.md) — run it, add music
3. [`docs/03-how-it-works.md`](docs/03-how-it-works.md) — code walkthrough
4. [`docs/04-go-primer.md`](docs/04-go-primer.md) — Go essentials, keyed to this code
5. [`docs/05-streaming-deep-dive.md`](docs/05-streaming-deep-dive.md) — pacing, backpressure, frame sync
6. [`docs/06-next-steps.md`](docs/06-next-steps.md) — exercises
7. [`docs/07-admin-controls.md`](docs/07-admin-controls.md) — DJ panel + how admin actions propagate
8. [`docs/08-playlist-discovery.md`](docs/08-playlist-discovery.md) — how playlist discovery and MP3 parsing work

## The core insight

> **The server holds a single live timeline. Everyone tunes into it.**

The pacing of the byte stream is the shared timeline. There's no clock
comparison, no seek offset, no per-client playlist state. Browsers can
still add their own small playback buffer, but the server is producing
one live broadcast.

This is fundamentally different from the static-file approach
(server sends `startedAt`, client seeks `audio.currentTime`). It's
both simpler and stronger:

| | Static files | Live stream (this project) |
|---|---|---|
| Sync mechanism | clock math + seek | shared broadcast + browser buffer |
| Audio URL exposed | yes | no |
| Client can seek/skip | yes | no |
| Server controls timeline | no | yes |
| Drift correction needed | yes | no |

## Verified behavior

Current manual/build checks:

| Area | Headline |
|---|---|
| Build | `go test ./...` passes |
| Browser JS | `node --check web/app.js && node --check web/admin.js` passes |
| MP3 durations | Startup durations match `ffprobe` closely for the current files |
| File privacy | No `/audio/*` route is registered |

## Adding music

```bash
cp ~/Music/*.mp3 audio/
# restart the server (Ctrl-C, then `go run .`)
```

The server scans `audio/` at startup, reads each file's ID3 tag,
computes duration from decoded MP3 length and sample rate, and builds
the playlist alphabetically by filename. No code changes required.

If a file has no ID3 tag, its title falls back to the filename and
the artist defaults to "Unknown".

## Dependencies

The server and streaming code use Go's standard library. MP3 parsing
uses focused libraries because duration bugs directly cause audible
cuts:

- `github.com/dhowden/tag` reads ID3 title/artist metadata.
- `github.com/hajimehoshi/go-mp3` reads MP3 frames and exposes decoded
  PCM length + sample rate for reliable duration calculation.
