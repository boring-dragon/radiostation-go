# 06 — Next steps

Exercises in roughly increasing difficulty. Each adds something real
and teaches one concept.

Two exercises that were here in earlier versions are now done:
**auto-discovery** of the audio directory (see `08-playlist-discovery.md`)
and **admin controls** (see `07-admin-controls.md`). The list below
is what's left.

## Easy

### 1. Listener count "join sound"

Whenever a listener joins, broadcast a brief metadata event the UI
can react to. Add a little chime or visual pulse in `app.js`.

Concepts: events as UI triggers; extending the SSE protocol.

### 1b. Watch the audio/ directory for changes

Right now you have to restart the server to pick up new files. Use
`fsnotify` (it's stdlib-adjacent — `golang.org/x/...` would be the only
exception we'd consider) or a simple polling loop to reload the
playlist when files appear or disappear.

Concepts: filesystem events; live reconfiguration without restart.

### 3. Scan for next sync byte after every track

We already skip leading ID3v2 tags and trailing ID3v1 tags before
broadcasting a track. A stricter version would scan forward for the
first MP3 frame sync (`0xFFE_`) before sending any bytes from a new
file. That protects against unusual padding or junk between the tag and
the first real frame.

Concepts: scanning byte streams, MPEG frame format.

## Medium

### 5. "Now playing" history

Keep a ring buffer of the last 10 tracks played. Expose it via
`/history` (JSON). Show "Recently played" in the UI.

Concepts: ring buffers, additional HTTP endpoints, designing
data-only APIs.

### 6. Multiple stations (channels)

Run several Stations in one binary, one per "channel". URL like
`/?ch=jazz`. Each Station + Broker + Streamer triple is independent.

Concepts: multi-tenancy in HTTP routing, `map[string]*Station`.

### 7. Vote-to-skip

The admin can already skip. Add a listener-driven version: any
listener can vote-to-skip. Once 60% of currently-connected listeners
vote, the streamer aborts the current file and advances.

Hint: the admin commands channel is already there. Add another way
to inject `cmdNext` once the vote threshold is reached. Track votes
in a map keyed by listener ID (a UUID handed out per connection).

Concepts: simple consensus, anti-abuse (one vote per listener),
extending an existing event channel.

### 7b. Add admin authentication

Right now `/admin/*` is unauthenticated. Implement the shared-secret
header pattern shown in `docs/07-admin-controls.md`. Run with
`ADMIN_TOKEN=...` and require `X-Admin-Token` on every admin request.

Concepts: HTTP middleware, environment-based config.

### 8. Reconnect-aware audio

Currently if the SSE channel drops and reconnects, the audio doesn't
care (it's a separate connection). But if `/stream` drops mid-song
(e.g., laptop wakes from sleep), the user has to click "Tune in"
again. Add JS that listens for `audio` element error events and
auto-reconnects by setting `audio.src = '/stream?t=' + Date.now()`.

Concepts: HTML5 audio events, exponential backoff.

### 9. Listener-count gating

If 0 listeners are connected, pause the broadcast loop (don't advance
the timeline). When the first listener connects, resume. Saves CPU
when nobody's listening.

Concepts: condition variables, `sync.Cond`, paused goroutines.

## Hard

### 10. Live mic input via ffmpeg

Instead of reading static files, pipe a live source through ffmpeg
and read its stdout. Now the radio can have a real DJ.

```bash
ffmpeg -f avfoundation -i ":0" -acodec libmp3lame -b:a 192k -f mp3 -
```

Concepts: `os/exec`, pipes, real-time encoding, latency budgets.

### 11. Embed static files into the binary

Replace `http.FileServer(http.Dir("web"))` with `//go:embed web/* +
http.FS(...)`. Now `go build` produces a single, location-independent
binary.

Concepts: `embed`, `io/fs`, deployment.

### 12. HLS output

Build a parallel output: in addition to `/stream` (live byte stream),
write the same audio to a rolling set of `.ts` segments and a
`playlist.m3u8` manifest. Now you can plug a CDN in front. Two birds.

Concepts: HLS spec, segment muxing, MPEG-TS.

### 13. WebSocket fallback for the metadata channel

Some corporate proxies strip SSE. Add a `/ws` route as a fallback that
delivers the same metadata payloads over WebSocket. Detect at the
client and prefer SSE; fall back to WebSocket if `EventSource` errors
immediately.

Concepts: dual-transport client design, capability detection.

## Architectural

### 14. Multi-process scaling

Right now everything is one Go process. To scale: run multiple
processes, but they all need to broadcast the *same* audio. Put a
central Redis (or NATS) in between as the pub/sub bus. Each process
subscribes to the audio chunks and serves its listeners.

Concepts: distributed pub/sub, shared timelines across processes.

### 15. CDN-friendly hybrid

The cheapest scale strategy: stay with the architecture you have, but
serve `/stream` only for the first few hundred listeners. Above that,
fan out the audio into HLS segments behind a CDN. The Go server keeps
serving SSE metadata (cheap) and only some of the audio. Most
listeners hit the CDN.

Concepts: hybrid origin+edge architectures, cost optimization.

## Operational

### 16. Graceful shutdown

Right now Ctrl-C nukes everything. Properly: on SIGINT, send a "we're
shutting down" SSE message, drain in-flight writes, then exit. Hint:
`http.Server.Shutdown(ctx)`.

Concepts: signal handling, context cancellation, polite goodbyes.

### 17. Prometheus metrics

Expose `/metrics` with: listener count, chunks broadcast, chunks
dropped per listener (slow consumers), track index. Useful for any
real deployment.

Concepts: Prometheus exposition format, hot-path instrumentation.

### 18. Rate limit `/stream` per IP

To prevent one bad actor from connecting thousands of listeners,
limit per IP. Hint: `golang.org/x/time/rate` (the only third-party
package this project might justify).

Concepts: token buckets, abuse mitigation.

## Suggested order

If you want a learning path rather than a buffet, do these in order:

1. **#7b — admin authentication.** Quickest concrete security win.
2. **#3 — strip ID3 tags in the broadcast.** Removes the audible click
   at track transitions. Reuses parser code you already have.
3. **#5 — now-playing history.** Easy extension that touches multiple
   layers (storage, HTTP endpoint, UI).
4. **#7 — vote-to-skip.** First exercise that introduces a real
   server-side consensus mechanism.
5. **#1b — fsnotify on audio/.** Live reload.
6. **#10 — ffmpeg input.** Real microphone → real radio.

Each one is small enough to do in an evening, big enough to teach a
new pattern.

## A meta exercise

After you've done a few of these, **read the source of Icecast** (the
real OG internet radio server, written in C). You'll recognise every
pattern in this project, plus another half-dozen, plus several that
would have improved this prototype.

The fastest way to become a confident systems programmer is to keep
implementing the same idea at progressively higher fidelity and then
look at how the professionals did it. You don't need permission. Just
keep building.
