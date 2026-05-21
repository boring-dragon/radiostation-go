# 07 — Admin controls

The "DJ panel". Skip tracks, go back, jump to specific songs. Every
listener sees the change immediately because the existing
broadcast architecture already does the propagation work — we just
add the trigger.

## What you get

A web UI at `http://localhost:8080/admin` with:

- Previous / Restart / Next buttons
- Repeat playlist checkbox
- Click-to-jump entries for every track in the playlist
- Live "now playing", position, listener count, and repeat state

All driven by the same SSE channel the listener page uses. The admin
view sees exactly what listeners see.

## The endpoints

| Method | Path | What |
|---|---|---|
| POST | `/admin/next` | skip forward |
| POST | `/admin/previous` | skip back |
| POST | `/admin/restart` | replay current track from byte 0 |
| POST | `/admin/jump?id=2` | go to a specific track by ID |
| POST | `/admin/repeat?enabled=true` | enable/disable playlist repeat |
| GET  | `/api/playlist` | full track list as JSON (for the UI) |
| GET  | `/api/state` | current `now_playing` state as JSON |
| GET  | `/admin` | the HTML admin page |

All admin POSTs return **204 No Content** on success. They never
return data — the SSE channel is the source of truth.

You can drive the radio from the terminal:

```bash
curl -X POST http://localhost:8080/admin/next
curl -X POST http://localhost:8080/admin/jump?id=2
curl -X POST http://localhost:8080/admin/previous
curl -X POST 'http://localhost:8080/admin/repeat?enabled=false'
```

## Repeat playlist mode

The admin panel has a **Repeat playlist** checkbox. It is checked by
default to preserve the original radio behavior: when the final track
ends, playback wraps back to track 1.

When Repeat is **on**:

```text
track 1 → track 2 → ... → last track → track 1 → ...
```

When Repeat is **off**:

```text
track 1 → track 2 → ... → last track → stopped
```

The important detail is that this only changes what happens at **natural
end-of-file**. Admin controls still work while stopped:

- Press **Next** to start the next track, wrapping from last to first.
- Press **Previous** to start the previous track.
- Press **Restart** to replay the current track.
- Click a playlist row to jump directly to that track.

The selected row remains highlighted while stopped, but its button goes
back to **play** instead of **playing**. That distinction matters:
selected means "this is the current station position"; playing means
"audio is actively being broadcast".

### Why repeat lives in Station

`Station` is the source of truth for playlist state. It already owns:

- Which track is selected: `currentIndex`
- When it started: `startedAt`
- Whether the station is playing: `playing`
- Whether the playlist repeats: `repeat`

Keeping `repeat` in `Station` means every surface sees the same value:

- The Streamer reads it when deciding what to do after EOF.
- The Broker includes it in `NowPlaying` SSE messages.
- The admin UI checks/unchecks the checkbox from the SSE value.

That avoids separate frontend-only state, which would drift from the
server the moment another admin tab changes repeat mode.

### Why natural Next is different from admin Next

Both natural EOF and admin Next produce `cmdNext`, but they should not
always behave the same.

If a listener reaches the end of the **last** track and Repeat is off,
the station should stop. But if an admin presses **Next** while sitting
on the last track, that is an explicit operator command and should start
track 1.

That is why `command` has a small `natural` flag:

```go
type command struct {
    kind    cmdKind
    arg     string
    natural bool
}
```

`streamFile` returns `command{kind: cmdNext, natural: true}` when it
reaches EOF. Admin handlers send `command{kind: cmdNext}` with
`natural` left false.

The Run loop then has one clear rule:

```go
if cmd.natural && cmd.kind == cmdNext && station.IsLastTrack() && !station.Repeat() {
    station.Stop()
    broker.Broadcast(station.CurrentState())
    return
}
```

That single branch is the whole repeat feature.

## Why everything just works

Look at the chain when an admin clicks "Next":

```
1. Browser  →  POST /admin/next                      (admin.js)
2. Admin     →  streamer.Next()                       (admin.go)
3. Streamer  →  commands channel: cmdNext             (streamer.go)
4. streamFile sees the command, returns               (streamer.go)
5. Run loop applies cmdNext: station.Advance()        (streamer.go)
6. Run loop opens the NEW current track's file       (streamer.go)
7. Streamer broadcasts:                              (broker / streamer)
     - audio bytes from new file → /stream listeners
     - now_playing(new track) → /events subscribers
8. Listener tabs:
   - UI updates title/artist/position from SSE event
   - audio element reopens /stream for a fresh MP3 decoder
```

There's no "tell all clients about the skip" code anywhere. The
existing broadcast paths handle it because both the audio stream
and the metadata stream are server-driven. The admin action just
changes what the server is doing; the existing fanout takes care of
the rest.

## Why a separate commands channel

The interesting design decision is in `streamer.go`. The Streamer
runs a single goroutine that owns the playlist index — it's the
only thing that calls `station.Advance()`, `Back()`, etc. Admin HTTP
handlers don't touch the index directly. They send a message:

```go
func (s *Streamer) Next()     { s.send(command{kind: cmdNext}) }
func (s *Streamer) Previous() { s.send(command{kind: cmdPrev}) }
// ...
```

That message is checked by `streamFile` between chunks and while waiting
for the next paced send:

```go
select {
case cmd := <-s.commands:
    return cmd            // abort and propagate the intent
case <-timer.C:           // pace normally
}
```

When `streamFile` returns, the Run loop applies the command:

```go
ended := s.streamFile(track)
switch ended.kind {
case cmdNext:    s.station.Advance()
case cmdPrev:    s.station.Back()
case cmdRestart: s.station.RestartCurrent()
case cmdJump:    s.station.JumpTo(ended.arg)
}
```

There is one extra rule for natural EOF: if the last track ends and
Repeat is off, `applyCommand` calls `station.Stop()` instead of wrapping
to track 1.

This gives us three nice properties:

1. **No races.** Only one goroutine ever mutates `currentIndex`.
2. **Natural EOF and explicit skip share the same command shape.** A
   natural EOF carries `natural: true`, which lets repeat-off mode stop
   at the end of the playlist while admin Next still works.
3. **Buffered queue.** If an admin clicks "Next Next Next" rapidly,
   the commands queue (buffer size 4) and apply in order. No "you
   clicked too fast" failures.

## Security — UNAUTHENTICATED in this prototype

The admin endpoints currently have **no authentication**. Anyone who
can reach the server can skip your tracks. Acceptable for local
development; **not** acceptable for anything else.

The simplest sufficient hardening is a shared-secret header. Edit
`admin.go`:

```go
import "os"

var adminToken = os.Getenv("ADMIN_TOKEN")

func (a *Admin) requireAuth(h http.HandlerFunc) http.HandlerFunc {
    return func(w http.ResponseWriter, r *http.Request) {
        if adminToken == "" || r.Header.Get("X-Admin-Token") != adminToken {
            http.Error(w, "forbidden", http.StatusForbidden)
            return
        }
        h(w, r)
    }
}
```

Then wrap the existing `requirePOST`:

```go
mux.HandleFunc("/admin/next",     a.requireAuth(a.requirePOST(a.handleNext)))
mux.HandleFunc("/admin/previous", a.requireAuth(a.requirePOST(a.handlePrevious)))
mux.HandleFunc("/admin/restart",  a.requireAuth(a.requirePOST(a.handleRestart)))
mux.HandleFunc("/admin/jump",     a.requireAuth(a.requirePOST(a.handleJump)))
mux.HandleFunc("/admin/repeat",   a.requireAuth(a.requirePOST(a.handleRepeat)))
```

Run with:

```bash
ADMIN_TOKEN=hunter2 go run .
```

And teach `admin.js` to send the header:

```js
await fetch(path, {
  method: 'POST',
  headers: { 'X-Admin-Token': prompt('admin token?') },
});
```

For production you'd want something better (an actual session cookie,
or HTTP Basic Auth over HTTPS, or your existing auth system). The
shared-secret-header approach is fine for "I want my friends to skip
tracks during a watch party but not random strangers".

## Why POST-only

Every admin endpoint rejects GET. Two reasons:

1. **CSRF safety.** A malicious page could embed `<img
   src="http://your-radio/admin/next">` and trigger skips when the
   image "loads". GET-protected endpoints aren't safe to mutate state.
2. **Convention.** State changes are POST. Status quo retrieval is
   GET (`/api/playlist`).

The middleware that enforces this is one line:

```go
if r.Method != http.MethodPost {
    http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
    return
}
```

It returns `405 Method Not Allowed` with an `Allow: POST` header.

## The admin UI

`web/admin.html` and `web/admin.js`. They:

1. Open the same `/events` SSE channel as the listener page.
2. Poll `/api/state` every 2 seconds as a tunnel-safe fallback.
3. On boot, `GET /api/playlist` once to render jump targets.
4. Re-render the playlist's "currently playing" highlight whenever
   a new `now_playing` event arrives.
5. Keep the Repeat checkbox in sync from the `repeat` field.
6. POST to `/admin/*` on button clicks; never wait for a response —
   SSE or the next `/api/state` poll reports back almost immediately.

Nothing fancy. Vanilla JS, no framework, ~120 lines.

## What audio listeners experience during a skip

When admin clicks Next, the streamer aborts the current file and
opens the new one. Listeners' browsers:

- May still have a small amount of old audio already buffered by the
  browser. The server cannot clear a browser's internal audio buffer.
- Do not have to drain the server's old per-listener queue; the streamer
  flushes that queue when the new track starts.
- Receive bytes from the new file's MPEG audio section, not its ID3
  metadata header.
- Usually hear the new track quickly, with any remaining delay coming
  from browser decode/playback buffering.

This keeps the implementation simple while removing the avoidable
server-side multi-second lag. Exact speaker-to-speaker sync between two
browsers would require a more complex client than a plain `<audio>` tag.

## What was easy and what was hard

**Easy** (because the architecture already did it):

- Propagating skips to all listeners — automatic, the broadcast did it
- Showing "currently playing" updates on the admin panel — same SSE feed
- Server log of admin actions — just a `log.Printf` in each handler

**Slightly tricky**:

- Aborting a mid-track stream cleanly — solved by the command-channel
  pattern (`streamFile` checks `commands` between paced chunks)
- Method-only routing in Go's stdlib — solved with a one-line
  middleware (`requirePOST`)

Total new code: ~130 lines of Go (`admin.go`) + ~140 lines of JS
(`admin.js`) + a handful of new methods on Station. The fact that
this was so small is the proof the original architecture was clean.

## Verified behavior

Current build/syntax checks:

| Check | Result |
|---|---|
| `go test ./...` | pass |
| `node --check web/app.js` | pass |
| `node --check web/admin.js` | pass |

Manual checks worth doing while the server is running:

- POST `/admin/repeat?enabled=false`, confirm the checkbox updates in
  another admin tab through SSE.
- Let the final track end with Repeat off, confirm the UI shows stopped.
- Press Next while stopped, confirm playback starts again.
- POST `/admin/repeat?enabled=maybe`, confirm it returns `400`.
