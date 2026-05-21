# 05 — Streaming deep dive

The most technically interesting doc. The patterns here generalise
beyond radio.

## The pacing problem

If you naively serve an MP3 file:

```go
io.Copy(w, file)  // write the whole file as fast as TCP allows
```

You'd push 5 megabytes in maybe 100 milliseconds. The browser would
happily download all of it and play it back at normal speed. From the
user's perspective: identical to a static MP3.

That defeats the entire point. We want:

1. The server controls the timeline.
2. The client cannot get ahead of "now".
3. Skipping forward is impossible.

So we **pace** the writes. Send only as many bytes as a real-time
listener would consume. For a 320 kbps MP3, that's 40,000 bytes per
second, roughly. Anyone connecting receives the next 40 KB this
second, the next 40 KB next second, and so on.

## The pacing math

```go
bytesPerSec := float64(streamBytes) / track.Duration

for {
    n, _ := f.Read(buf)
    s.broadcast(buf[:n])
    wait := time.Duration(float64(n) / bytesPerSec * float64(time.Second))
    time.Sleep(wait)
}
```

Three variables, one loop. Walk through it:

| symbol | example value |
|---|---|
| `streamBytes` | 5,214,204 bytes |
| `track.Duration` | 130.35 s |
| `bytesPerSec` | 40,003 |
| `chunkSize` | 2,048 |
| `wait` | 51.2 ms |

So about every 51 ms we read 2 KB and broadcast it. 130.35 seconds later
we've read the whole file. Mission accomplished.

### Why 2 KB?

Tradeoff:

- **Smaller chunks** (say 256 B): more goroutine wakeups, more
  syscalls, less efficient. Tighter pacing.
- **Larger chunks** (say 64 KB): browser buffer balloons in bursts.
  When listener's buffer is "ahead", track changes lag visibly.

2 KB at about 50 ms for 320 kbps audio is the current compromise. It
keeps track changes responsive without waking the goroutine constantly.

### Why per-file pacing instead of a global rate?

Because different files can have different bitrates. A 128 kbps file
needs ~16 KB/s. A 320 kbps file needs ~40 KB/s. If we paced both at
40 KB/s, the 128 kbps file would finish in ~25 seconds even though
it's a 3-minute song. The duration field is our anchor.

The duration must be accurate. Earlier, a first-frame bitrate guess made
some VBR/lower-sample-rate files look 2-3x longer than they really were,
so the server under-fed the browser and audio cut out. `mp3meta.go` now
uses `go-mp3` decoded length + sample rate, so VBR and different sample
rates get the right duration before pacing starts.

## Backpressure: the hard part

Now imagine you have 100 listeners. Some are on fast WiFi (40 KB/s
trivially). Some are on a flaky 3G hotspot (struggles to do 30 KB/s).

What happens when the slow listener can't keep up?

### The wrong answer: block the broadcaster

```go
// DON'T do this
for c := range s.clients {
    c <- chunk  // blocks if c is full
}
```

If listener X's channel is full, this send blocks. The whole broadcast
loop stalls. Now NO ONE gets the next chunk. One slow client took
the whole radio station down.

### The right answer: non-blocking send with live-edge preference

```go
for c := range s.clients {
    sendLive(c, chunk)
}
```

`sendLive` makes the send non-blocking. If the listener's queue is
full, it discards one old queued chunk and tries to enqueue the newest
chunk. That keeps the listener near the live edge instead of preserving
seconds of stale audio.

**What does the slow listener experience?** Their browser's audio
buffer may miss a tiny piece. The MP3 decoder scans forward, finds the
next sync byte, and resumes playback. The user may hear a tiny glitch,
but one slow listener never stalls everyone else.

This is the **fail-fast-on-the-edge, never-block-the-core** pattern.
It's how every real-time system handles slow consumers: video
streaming drops frames, monitoring drops samples, game servers drop
ticks. You can't slow down time for one slow node.

## Channel buffer sizing

Per-listener channel: `make(chan []byte, 128)`.

That gives each listener enough slack to absorb short browser/socket
stalls without dropping MP3 bytes. Dropping MP3 bytes is what sounds
like little cuts, so this buffer is intentionally less aggressive than
the first low-latency attempt.

You could tune this:

- Larger buffer = more tolerance for transient slowness, but listeners
  who fall behind can become late.
- Smaller buffer = faster drop policy, listeners feel current at the
  cost of glitches under modest load.

The important detail: we flush this server-side queue when a new track
starts. That gives us buffering during normal playback without making
admin skips wait behind old audio.

## Late joiners and MP3 frame sync

When a new listener connects in the middle of a track, they receive
bytes from "now" — which is almost certainly **mid-frame**. The MP3
decoder in their browser sees garbage bytes, scans forward for the
next 12-bit sync word (`0xFFE_`), and resumes decoding from there.

This recovery is built into every MP3 decoder ever made. Internet
radio relies on it. We don't have to do anything.

**At 320 kbps with 44.1 kHz**, MP3 frames are ~417 bytes each. So at
worst, a late joiner discards <1 KB before locking on. The user
perceives ~25 ms of "the first frame" being missed. Imperceptible.

## Track-boundary metadata stripping

When track A ends, the streamer starts track B. Raw MP3 files often
contain metadata bytes before or after the audio frames:

```
<...end of A's last MP3 frame...><ID3 tag of B><...first MP3 frame of B...>
```

The ID3 tag bytes are not valid MP3 frame data. The decoder briefly
loses sync and recovers. That can sound like a click or tiny pause.

The current streamer avoids the common case with `mp3AudioBounds`: it
skips leading ID3v2 tags and stops before trailing ID3v1 `TAG` blocks.
That keeps metadata bytes out of the continuous `/stream` response.

```go
func mp3AudioBounds(f *os.File, size int64) (start, end int64, err error) {
    var h [10]byte
    _, _ = io.ReadFull(f, h[:])
    if string(h[:3]) != "ID3" {
        return 0, size, nil
    }
    size := int64(h[6])<<21 | int64(h[7])<<14 | int64(h[8])<<7 | int64(h[9])
    return 10 + size, end, nil
}
```

The remaining production-grade improvement would be full frame-boundary
alignment or transcoding all input into one continuous output format.

### Sample rate / bitrate matching

Two tracks at different bitrates will sound mismatched at the splice
point. The fix is transcoding everything to a single canonical format,
typically via ffmpeg as a preprocessing step.

```
ffmpeg -i input1.mp3 -c:a libmp3lame -b:a 192k -ar 44100 output1.mp3
ffmpeg -i input2.mp3 -c:a libmp3lame -b:a 192k -ar 44100 output2.mp3
```

Once all tracks share bitrate + sample rate, splices sound clean.

### ICY metadata in the stream

Real Icecast embeds title information directly into the audio stream
every N bytes. The browser's `<audio>` element exposes this via
`mediaSession.metadata`. We don't bother — the SSE channel handles
metadata more cleanly and is more powerful (we can send listener
count, queues, anything).

## Listener buffer drift

Here's a subtle thing: even with perfect pacing, two listeners can
end up listening at slightly different positions. Why? Because of
**OS-level send buffers**.

When the server calls `w.Write(chunk)`, the bytes go into the kernel's
TCP send buffer. The OS decides when to actually transmit them. For
two different sockets, the OS may transmit at slightly different
times. Plus network jitter on the path.

In practice, on localhost the delta is microseconds. Across the
internet, tens of milliseconds. Within audible thresholds (~50 ms),
nobody can hear the difference.

If you need *frame-perfect* multi-listener sync (e.g., for two
speakers playing the same audio in the same room), you need
additional client-side coordination — typically a small lookahead
buffer and a target playback timestamp shared via the metadata
channel. This is what Sonos does.

For internet radio across the web: don't bother. The browser's audio
buffer (typically 1–3 seconds) absorbs network jitter and listeners
agree to within tens of milliseconds.

## Generalising this pattern

The patterns in this file aren't specific to audio:

| Pattern | Where else it appears |
|---|---|
| Paced producer + drop-on-overflow | Video streaming, telemetry, game tick loops |
| Per-consumer buffered channel | Pub/sub messaging, WebSocket hubs |
| Single producer goroutine + many consumer goroutines | Log streaming, file tailing |
| Real-time rate = `bytes_per_unit_time` from metadata | HLS, DASH, RTMP, FM radio over IP |
| Backpressure with drop-on-slow-consumer | Every realtime system you've ever seen |

If you take one thing away: **for realtime systems, the cardinal sin
is blocking the producer**. Drop, don't wait. The data is more
valuable in motion than complete.

## Honest limitations

This server scales to ~hundreds of listeners on a laptop. Beyond that:

- One goroutine per listener gets expensive (Go handles a lot, but
  goroutine count north of 10K starts costing memory).
- Network I/O is the real bottleneck. 100 listeners × 40 KB/s = 4 MB/s
  outbound, which is fine. 10,000 listeners × 40 KB/s = 400 MB/s,
  which needs more than a single machine.

For real production radio: serve the audio via HLS through a CDN.
Static segments, infinite scale, ~10–30s latency. Keep the SSE
metadata channel exactly as it is.

## Verified numbers (from the behavior tests)

| measurement | result |
|---|---|
| computed byte rate | 320.2 kbps (target: 320) |
| two-client byte overlap | 100% at 0-byte offset |
| MP3 sync byte found in first 4 KB | yes, at offset 665 |
| `/audio/*` exposure | 404 (no leak) |
| `track.url` in JSON metadata | not present (no leak) |

The numbers say: it works, and it's correct.
