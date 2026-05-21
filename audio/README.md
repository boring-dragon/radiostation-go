# audio/

Private MP3 files. These are read by the Go server but **never
served as static files**. There is no `/audio/*` HTTP route — the
only way to hear this music is via the live `/stream` broadcast.

## Adding tracks

1. Drop a `.mp3` file in this directory.
2. Restart the server.

No code changes are needed. `../station.go` scans this directory at
startup, sorts `.mp3` files alphabetically, and builds the playlist.

## Bitrate recommendation

The app now reads MP3 duration through `github.com/hajimehoshi/go-mp3`,
so CBR, VBR, and different sample rates are handled much more reliably
than a bitrate guess.

Mixing bitrates and sample rates is okay for this learning project. For
the cleanest transitions, re-encode tracks to one consistent output:

```bash
ffmpeg -i input.mp3 -c:a libmp3lame -b:a 192k -ar 44100 output.mp3
```

## Why no HTTP exposure?

See `../docs/01-overview.md`. The whole point of this version of the
project is that the audio files are not addressable URLs. Anyone who
hits the server can only hear what's playing right now.

## Repeat behavior

The admin panel has a **Repeat playlist** checkbox. When enabled, the
last track loops back to the first. When disabled, the station stops at
the end of the last track until an admin chooses another track.
