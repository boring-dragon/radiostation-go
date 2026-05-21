# 02 — Getting started

## Prerequisites

- **Go 1.21+** (`go version` to check)
- A browser

No npm, no Docker, no build step. The server code is mostly Go's
standard library, with two MP3 parsing dependencies managed by Go
modules.

## Run it

```bash
go run .
```

You should see:

```
radio station listening on http://localhost:8080
now broadcasting: Unknown — literally me
```

Open `http://localhost:8080` in **two** browser tabs. Click "Tune in"
on each. Both will receive the same live broadcast.

## Run it on your local network

Use `RADIO_ADDR` to choose the bind address:

```bash
RADIO_ADDR=0.0.0.0:8080 go run .
```

`0.0.0.0` means "listen on every network interface", not just one
specific address. From another phone/laptop on the same Wi-Fi, open:

```text
http://YOUR_MAC_IP:8080
```

To find your Mac's Wi-Fi IP, check System Settings → Wi-Fi → Details,
or run `ipconfig getifaddr en0` in Terminal.

If another device cannot connect, check macOS Firewall and make sure the
devices are on the same network.

## Run it through a tunnel

Cloudflare Tunnel and similar proxies can buffer Server-Sent Events. The
symptom is confusing: the page loads, `status` says connected, but the
title stays `Connecting...` because `/events` opened without delivering
its first message.

To keep tunnels simple, the app has a fallback endpoint:

```text
GET /api/state
```

The listener and admin pages poll that endpoint every 2 seconds. SSE is
still used when it works, but the poll keeps tunneled pages from getting
stuck if the proxy buffers event streams.

Tunnels can also buffer `/stream`. In testing, Cloudflare released audio
only after buffering a large chunk, so first playback can take many
seconds. The listener waits longer before treating audio as stalled to
avoid interrupting playback while the tunnel is still buffering.

Try this — it's the magic moment:

1. Open the page in tab 1, click "Tune in".
2. Wait 5 seconds.
3. Open the same page in tab 2, click "Tune in".
4. Both tabs are listening to the same current broadcast, despite
   joining 5 seconds apart.

You didn't write seek/clock synchronization code. The server's paced
broadcast is the shared timeline; the browser still adds a small local
decode/playback buffer.

## A note on running directory

The server reads files via relative paths: `web/` for the HTML/CSS/JS
and `audio/` for the MP3s. You must launch the binary from the project
root.

If you compile elsewhere and run it from another directory:

```bash
# This won't work — relative paths break
$ /tmp/radio-binary
# Static files 404, MP3s "no such file"
```

The fix when you're ready to ship: use Go's `//go:embed` directive to
bundle the static files into the binary. Left as an exercise — see
`06-next-steps.md` exercise #11.

## Adding your own music

1. Drop `.mp3` files into the `audio/` directory.
2. Restart the server.

That's it. The server scans `audio/` at startup, reads each file's
ID3 tag for the title and artist, and computes the duration from the
decoded MP3 length and sample rate. Tracks are sorted alphabetically by
filename for stable IDs.

If a file has no ID3 tag, the title falls back to the filename and
the artist defaults to "Unknown".

See `docs/08-playlist-discovery.md` for the full story of how the
parser works.

### Bitrate recommendation

The streamer paces bytes assuming each file's `Duration` is accurate.
The app now uses an MP3 decoder to calculate duration, so CBR, VBR, and
different sample rates are handled much better than a bitrate guess.
Mixing bitrates within one playlist is fine, but browsers can still add
a small buffer delay around track changes.

If you want perfectly clean transitions, re-encode everything to a
single target:

```bash
ffmpeg -i input.mp3 -c:a libmp3lame -b:a 192k -ar 44100 output.mp3
```

## Verifying it works

Open the page in two tabs. The UI shows:

- **Title / Artist** — pulled from the metadata channel.
- **Position / Duration** — derived from `startedAt`; cosmetic only.
- **Status** — `connected` when the SSE channel is alive.
- **Listeners** — how many `/stream` clients are connected.

You should hear the same song from both tabs. If you can't tell, open
them in two different browsers (Chrome + Firefox) so the audio sources
don't fight each other.

## The admin panel

Visit `http://localhost:8080/admin` for the DJ controls:

- **◀◀** previous track
- **↻** restart current track
- **▶▶** next track
- A list of all tracks with click-to-jump

Open the admin panel in one tab and a listener page in another. Click
"Next" in the admin — the listener tab hears the new track within a
second. The propagation is automatic because both the audio stream
and the SSE metadata are server-driven.

You can also drive it from the terminal:

```bash
curl -X POST http://localhost:8080/admin/next
curl -X POST "http://localhost:8080/admin/jump?id=2"
curl -X POST http://localhost:8080/admin/restart
```

**Security note:** the admin endpoints are unauthenticated.
Anyone on the network can skip tracks. See `docs/07-admin-controls.md`
for the one-line patch to add a shared-secret header.

## Stopping it

Ctrl-C. No graceful shutdown plumbing yet.

## Quick smoke test from the terminal

While the server is running, in another terminal:

```bash
# The web UI should return HTML.
curl -sS http://localhost:8080/ | head -5

# Playlist via the API
curl -sS http://localhost:8080/api/playlist

# Metadata stream — the first event arrives immediately.
curl -sS -N --max-time 0.5 http://localhost:8080/events | head -3

# Audio stream — should be audio/mpeg with no Content-Length.
curl -sSI http://localhost:8080/stream | head -8

# Skip to next track
curl -X POST http://localhost:8080/admin/next

# Audio FILES are not exposed. This should 404.
curl -sS -o /dev/null -w "HTTP %{http_code}\n" http://localhost:8080/audio/track1.mp3
```

That last one is the security check. If `/audio/track1.mp3` returns
anything other than 404, the file routes leaked back in somehow.

## Troubleshooting

**"streaming not supported"**
Some HTTP middleware (gzip compression, certain reverse proxies) strips
the Flusher interface from the ResponseWriter. Don't put anything in
front of the server during dev.

**Audio glitches every few seconds**
Probably backpressure: your CPU or network is too slow to consume the
broadcast, the streamer drops chunks for your client, and the browser
resyncs on the next frame. Move closer to the server, or test on
localhost (where this never happens).

**Track sounds choppy at transitions**
The streamer cuts mid-frame between tracks. See exercise #4 in
`06-next-steps.md` for the fix (scan for MP3 frame boundaries before
opening the next file).

**Two tabs aren't in sync**
On localhost they should be byte-for-byte identical. If not:
- Did both tabs click "Tune in"? (Browsers block autoplay.)
- Check DevTools → Network. Both tabs should have a `/stream` request
  that's still pending (streaming).
- The server log should show 2 listeners total.

**Server log shows tracks rolling but the browser is silent**
The metadata is updating but the audio isn't. Open DevTools → Network
and look at the `/stream` request. If it's not there or it returned an
error, that's your culprit.
