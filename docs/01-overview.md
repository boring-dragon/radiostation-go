# 01 — Overview

## What this is

A real internet radio station, in ~700 lines of Go and ~250 lines of
JavaScript. Two channels of traffic plus an admin control surface:

- **Audio.** A never-ending HTTP response at `/stream` that delivers
  MP3 bytes at real-time playback speed.
- **Metadata.** A Server-Sent Events feed at `/events` that tells the
  UI what's playing, how many listeners are tuned in, and when the
  track started.
- **Admin.** A `/admin` panel and POST endpoints (next, previous,
  restart, jump-to-track) that let an operator steer the broadcast.
  Changes propagate to every listener through the existing channels —
  no extra plumbing needed.

The server, HTTP streaming, SSE, and admin controls use Go's standard
library. MP3 metadata/duration uses two focused dependencies because
MP3 duration is easy to get wrong, and wrong duration causes audible
cuts: `github.com/dhowden/tag` for ID3 tags and
`github.com/hajimehoshi/go-mp3` for decoded length/sample rate.

## The big idea

> **The server holds a single live timeline. Everyone tunes into it.
> There is no past. There is no future. There is only now.**

The old version of this project (you may have seen it earlier) used a
different model: store `(track, startedAt)` and let clients fetch
static MP3 files and seek to the right offset. That worked, but it
exposed individual track URLs and let clients seek anywhere.

This version is fundamentally different:

- The server reads the playlist in sequence and writes the audio
  bytes to a shared broadcast at a paced rate (~40 KB/s for 320 kbps
  audio).
- Every connected listener receives the same live byte stream.
- There's no file URL. There's no seek. There's only "live".

The synchronization that used to require careful clock math is now
mostly handled by the byte stream itself. The remaining offset comes
from each browser's own audio buffer, not from separate playlist state.

## Why it's better

1. **No track URLs.** The MP3 files exist on disk but the HTTP server
   has no route to serve them. The only way to hear the music is via
   the live broadcast.
2. **No seek, no skip for listeners.** Tuning into a radio station
   means hearing what's playing now, like real radio. You can't
   fast-forward through the DJ's voiceovers either.
3. **Server controls the timeline.** No client-side `audio.currentTime
   = X` shenanigans. The server's pacing IS the timeline.
4. **Implicit sync.** No clock-offset estimation, no drift correction,
   no NTP-style ping math. The shared broadcast is the synchronization.
5. **Lower latency.** SSE for metadata + raw streamed audio = sub-100ms
   message delivery and ~1s audio delay (just network + audio buffer).
6. **Operator controls without re-plumbing.** An admin can skip / go
   back / jump tracks. Listeners hear the change immediately — not
   because we wrote propagation code, but because the existing
   broadcast paths already handle it. Adding the admin layer was
   ~130 lines.
7. **Drop-and-go playlist.** Adding tracks means dropping MP3s into
   `audio/`. The server scans the directory at startup, reads ID3
   tags, computes durations. No config to edit.

## The architecture, in one picture

```
   ┌─────────────────┐
   │ audio/*.mp3     │  (scanned at startup; ID3 read; durations computed)
   │ (private files) │
   └────────┬────────┘
            ▼
   ┌──────────────────────────────────────────────────────┐
   │                     Go server                        │
   │                                                      │
   │  ┌──────────────┐                                    │
   │  │   Station    │  ◄──── admin handlers (next/prev/  │
   │  │  ──────────  │       jump/restart) mutate via     │
   │  │  playlist    │       commands channel             │
   │  │  index       │                                    │
   │  │  startedAt   │                                    │
   │  └──────┬───────┘                                    │
   │         │                                            │
   │  ┌──────▼───────┐         ┌──────────────┐          │
   │  │   Streamer   │────────►│    Broker    │          │
   │  │  ──────────  │         │  ──────────  │          │
   │  │ paced bytes  │         │ SSE pub/sub  │          │
   │  └──────┬───────┘         └──────┬───────┘          │
   │         │                        │                  │
   └─────────┼────────────────────────┼──────────────────┘
             │ /stream                │ /events
             ▼                        ▼
        ┌─────────┐              ┌─────────┐
        │ <audio> │              │EventSrc │
        │ (dumb)  │              │(metadata)│
        └─────────┘              └─────────┘
        every listener           every tab + admin

Admin POSTs       │
/admin/next ──────┤
/admin/prev ──────┴──►  Streamer.commands ──►  abort streamFile,
/admin/jump?id=2                                update Station,
/admin/restart                                  loop with new track
```

Three HTTP surfaces: `/stream` (audio), `/events` (metadata),
`/admin/*` (operator controls). No file serving.

## What you'll learn

If you've read this code top to bottom, you'll have absorbed:

| Concept | Where it shows up |
|---|---|
| **Server-Sent Events** | `broker.go`, `app.js` |
| **Paced byte streaming** | `streamer.go` (the `time.Ticker` pattern) |
| **Backpressure & slow consumers** | `streamer.go` (non-blocking sends) |
| **Goroutines & channels** | every file |
| **Mutex vs channel-based coordination** | `station.go` vs `broker.go` |
| **HTTP streaming with Flusher** | `broker.go`, `streamer.go` |
| **JSON struct tags & field hiding** | `station.go` (`json:"-"`) |
| **`<audio>` as a stream consumer** | `app.js` |

Each of these is a pattern that shows up in non-radio projects too:
log tailing, terminal multiplexers, telemetry pipelines, video
streaming, LLM token streaming, etc.

## What this version does NOT do (yet)

Read `06-next-steps.md` for the exercises that fix these:

- **No sample-rate/bitrate normalization.** Files are paced correctly,
  but they are still spliced as MP3 streams. A true production station
  would usually transcode everything to one output format/bitrate.
- **No track change notification in the audio stream itself.** ICY
  metadata could embed track titles in the byte stream. We use the
  separate SSE channel instead, which is cleaner but a different idea.
- **Browser-buffer latency remains.** Plain `<audio src="/stream">`
  keeps the client simple, but each browser owns its own playback
  buffer. Exact speaker-to-speaker sync needs a more complex client.
- **No DJ talkover.** Microphone input isn't wired in. That's the
  next architectural level — see "ffmpeg as the source" in
  `06-next-steps.md`.

## What to read next

1. **`02-getting-started.md`** — run it locally
2. **`03-how-it-works.md`** — code walkthrough
3. **`04-go-primer.md`** — Go essentials for newcomers
4. **`05-streaming-deep-dive.md`** — the interesting math
5. **`06-next-steps.md`** — exercises
6. **`07-admin-controls.md`** — the DJ panel
7. **`08-playlist-discovery.md`** — playlist discovery and MP3 parsing
