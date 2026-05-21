# 03 — How it works (code walkthrough)

Read this alongside the source. Files referenced: `main.go`,
`station.go`, `streamer.go`, `broker.go`, `web/app.js`.

## The big loop

When `go run .` starts, four things happen in `main.go`:

1. **Station** is created — holds the playlist metadata.
2. **Broker** is created — manages SSE subscribers.
3. **Streamer** is created — manages audio listeners.
4. Both `broker.Run()` and `streamer.Run()` start in goroutines.
5. `http.ListenAndServe` takes over the main goroutine and blocks
   forever.

```
goroutine #1 (main)        → HTTP server (accepts connections)
goroutine #2 (broker.Run)  → heartbeat loop, fans out metadata
goroutine #3 (streamer.Run)→ reads MP3s, paces broadcast
goroutine #4..N (per req)  → one per HTTP request, lives until client leaves
```

Goroutines are the cheap-thread primitive of Go. The mental model:
"like a thread, but you stop thinking about how many you have". A
single Go process easily handles thousands of them.

## main.go — the routing

```go
mux.Handle("/", http.FileServer(http.Dir("web")))
mux.HandleFunc("/events", broker.HandleSSE)    // metadata
mux.HandleFunc("/stream", streamer.HandleStream) // audio
```

That's the entire HTTP surface. Notice what's NOT here: no `/audio/*`
route. The MP3 files sit on disk but there's no way to ask the server
for them by path. The only way out is via the live broadcast.

## station.go — the playlist metadata

The Station holds three things:

```go
playlist     []Track
currentIndex int
startedAt    time.Time
```

Plus listener count, repeat mode, and whether playback is currently
running. It also has a mutex because multiple goroutines read/write
station state:

- The Streamer's `Run()` calls `Advance()` when a track finishes.
- Admin actions can toggle repeat or send commands that change tracks.
- The Broker's `HandleSSE` reads `currentIndex` to build messages.

The interesting type design is `Track`:

```go
type Track struct {
    ID       string  `json:"id"`
    Title    string  `json:"title"`
    Artist   string  `json:"artist"`
    Duration float64 `json:"duration"`

    FilePath string `json:"-"`
}
```

`json:"-"` is the key line. It tells Go's `encoding/json` package
"don't include this field when marshalling to JSON". So when the
metadata message is sent to the browser, the browser sees:

```json
{ "id":"1", "title":"...", "artist":"...", "duration":130.35 }
```

The `FilePath` never crosses the wire. **This is enforced by the
language, not by remembering to filter it out.** That's a much
stronger guarantee than hoping nobody copy-pastes the wrong struct.

The SSE message type is `NowPlaying`:

```go
type NowPlaying struct {
    Type       string `json:"type"`
    Track      Track  `json:"track"`
    StartedAt  int64  `json:"startedAt"`
    ServerTime int64  `json:"serverTime"`
    Listeners  int    `json:"listeners"`
    Repeat     bool   `json:"repeat"`
    Playing    bool   `json:"playing"`
}
```

`Repeat` and `Playing` are included so the UI does not guess. If the
admin toggles repeat in one tab, every other admin tab receives the new
truth over `/events`. If repeat is off and the last track ends,
listeners receive `playing: false` and stop trying to reconnect audio.

## streamer.go — the audio broadcaster

This is the new, interesting file. Two halves.

### Half 1: the playback loop (`Run` + `streamFile`)

```go
for {
    if !s.station.IsPlaying() {
        s.applyCommand(<-s.commands)
        continue
    }

    track := s.station.Current()
    ended := s.streamFile(track)
    s.applyCommand(ended)
}
```

Stream one file, apply the result, then loop. If repeat is off and the
last track ends naturally, `applyCommand` marks the station stopped and
the loop waits for the next admin command.

`streamFile` is where the pacing math lives:

```go
streamBytes := audioEnd - audioStart
bytesPerSec := float64(streamBytes) / track.Duration

for {
    n, _ := f.Read(buf)
    if n > 0 {
        chunk := make([]byte, n)
        copy(chunk, buf[:n])
        s.broadcast(chunk)
        wait := time.Duration(float64(n) / bytesPerSec * float64(time.Second))
        time.Sleep(wait)
    }
}
```

The math:

| | value |
|---|---|
| file size | 5,214,204 bytes |
| duration | 130.35 s |
| bytes/sec | 40,003 |
| chunk size | 2,048 bytes |
| interval per chunk | 2048 / 40003 ≈ 51 ms |

So we read about 2 KB every 51 ms, broadcast it to everyone, then wait
before reading the next chunk. After 130 seconds we've read the whole
file and we advance.

**Why a per-track bitrate?** Hard-coding "320 kbps" would break VBR
files and any track at a different bitrate. Computing it from
`streamedAudioBytes/duration` lets each file use its own pace. The
important part is that `duration` now comes from decoded MP3 length and
sample rate, not from a fragile first-frame bitrate guess.

**Why copy the chunk?** Because we hand the same slice to N listeners.
If we passed the underlying buffer, the next `f.Read(buf)` would
overwrite it while goroutines were still reading. The bug would
manifest as garbled audio. The copy is cheap (2 KB).

### Half 2: the listener handler (`HandleStream`)

```go
func (s *Streamer) HandleStream(w http.ResponseWriter, r *http.Request) {
    w.Header().Set("Content-Type", "audio/mpeg")
    w.Header().Set("Cache-Control", "no-cache, no-store, no-transform, must-revalidate")
    flusher, _ := w.(http.Flusher)

    ch := make(chan []byte, 128)
    s.addListener(ch)
    defer s.removeListener(ch)

    for {
        select {
        case <-r.Context().Done(): return
        case chunk := <-ch:
            w.Write(chunk)
            flusher.Flush()
        }
    }
}
```

Three things to notice:

1. **No `Content-Length`.** Because the stream is infinite, there's no
   number we could honestly put there. The browser handles this fine —
   it just reads bytes until the connection drops.
2. **Buffered channel of size 128.** Allows short browser/socket stalls
   without dropping MP3 bytes. Dropped bytes sound like cuts, so we
   prefer a modest buffer and flush it on track changes.
3. **`r.Context().Done()`.** Go's net/http closes this channel when
   the request is cancelled (client disconnected, page navigated away).
   That's how we detect "this listener is gone" without polling.

### How broadcasting handles slow consumers

```go
func (s *Streamer) broadcast(chunk []byte) {
    s.mu.RLock()
    defer s.mu.RUnlock()
    for c := range s.clients {
        sendLive(c, chunk)
    }
}
```

The key rule is: never let one slow listener block the broadcaster. If
a listener's queue is full, `sendLive` discards that listener's oldest
queued chunk and tries to enqueue the newest one. That keeps the slow
listener closer to live instead of preserving stale audio.

This pattern is **non-blocking send with live-edge preference**. It
shows up everywhere in realtime systems: video streaming, monitoring,
game networking. The core rule is the same: don't slow down time for
one lagging consumer.

## broker.go — the metadata channel

The broker manages SSE subscribers. Compared to the streamer:

- Sends infrequent messages (track changes + 5s heartbeats).
- Doesn't care about pacing — each message is tiny.
- Same fanout pattern, much simpler.

Each SSE handler does:

```go
w.Header().Set("Content-Type", "text/event-stream")
flusher, _ := w.(http.Flusher)
c := b.addSubscriber()
defer b.removeSubscriber(c)

for msg := range c {
    fmt.Fprintf(w, "data: %s\n\n", json.Marshal(msg))
    flusher.Flush()
}
```

The `data: %s\n\n` is the entire SSE wire format. The blank line
terminates one event. The browser parses these and fires `onmessage`
in your JS code with the JSON string.

## The metadata + audio dance

Here's the full lifecycle when you open the page:

```
1. Browser GETs /          → static HTML/CSS/JS
2. EventSource opens /events
3. Browser also fetches /api/state as a tunnel-safe fallback
4. Server sends current { track, startedAt, listeners, repeat, playing }
5. UI updates: title, artist, duration, position counter starts ticking
6. User clicks "Tune in"
7. Browser sets <audio src="/stream?t=...">
8. Audio bytes start flowing at ~40 KB/s
9. Browser buffers ~1 second, then starts playing
10. Throughout: every 5s the server resends a metadata heartbeat
11. Throughout: every 2s the browser polls /api/state as fallback
12. When the streamer finishes a track, it advances and broadcasts
    a fresh `now_playing` message
13. UI swaps the title/artist and reopens /stream for a fresh decoder
```

Two channels, working in parallel, neither needing the other to make
sense. You could remove the metadata channel and the audio would still
play — you just wouldn't know what was playing. You could mute the
audio and the metadata would still update — you'd just be reading
about a song you can't hear.

## Frontend (web/app.js)

The client is delightfully boring compared to the previous version
(which had to do clock math, drift correction, range-request seeking).
Now it just:

1. Opens an EventSource on `/events`, updates the UI from each event.
2. Polls `/api/state` every 2 seconds so tunnels that buffer SSE still
   show correct metadata.
3. On "Tune in" click, sets `audio.src = '/stream'` and plays.
4. On track changes, reopens `/stream` with a fresh cache-buster so the
   browser starts a fresh MP3 decoder for the new file.
5. If the audio element errors, ends, or stays stalled, reconnects the
   stream instead of requiring a page refresh.

The stalled reconnect waits longer than you might expect because tunnels
can buffer live audio before releasing it to the browser. Reconnecting
too quickly creates a loop where `play()` starts, `pause()` interrupts
it, and the browser reports an `AbortError`.

There's no `audio.currentTime = X`. There's no drift threshold. The
sync happens at the byte layer, below the JavaScript.

## How synchronisation actually works (the truth)

Let me say this one more way because it's the core insight.

The server's streamer goroutine writes "chunk N" at time T. It does
so atomically (under the mutex's read lock — actually it doesn't even
need that, but let's say it does). At time T+ε for each connected
listener, that listener's per-listener channel has chunk N pushed
into it.

Each listener's handler then writes chunk N to its socket, calls
Flush(). The OS sends the bytes. The browser receives them. The
browser's audio decoder plays them.

**There is no clock comparison anywhere in this chain.** No client
tells the server what time it is. No server tells the client what
position to be at. The bytes themselves carry the synchronization.

If listener A's browser buffers differently from listener B's browser,
they can still hear a small offset. The server is sending the same live
bytes, but each `<audio>` element owns its own decode/playback buffer.
That is the main limitation of keeping the client simple.

## Current verification

The current quick checks are:

- `go test ./...` passes.
- `node --check web/app.js && node --check web/admin.js` passes.
- Startup durations match `ffprobe` closely for the current MP3 files.
- No `/audio/*` route is registered in `main.go`.

For deeper behavior testing, check stream pacing, admin skip behavior,
and `/audio/*` returning 404 while the server is running.
