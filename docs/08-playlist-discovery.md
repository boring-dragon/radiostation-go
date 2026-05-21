# 08 — Playlist Auto-Discovery

How the radio learns what to play without a config file. Drop MP3s into
`audio/`, restart the server, and the station builds its playlist.

## What Gets Discovered

`station.go` calls `loadPlaylist("audio")` during startup. That function:

1. Reads every file in `audio/`.
2. Keeps only files ending in `.mp3`, case-insensitive.
3. Sorts filenames alphabetically so the order is stable.
4. Calls `readMP3Metadata(path)` for each file.
5. Creates `Track` values with generated numeric IDs.

The final shape is still simple:

```go
type Track struct {
    ID       string  `json:"id"`
    Title    string  `json:"title"`
    Artist   string  `json:"artist"`
    Duration float64 `json:"duration"`

    FilePath string  `json:"-"`
}
```

`FilePath` is private to the server because of `json:"-"`. The browser
can see title, artist, duration, and ID, but never the disk path.

## Why MP3 Duration Matters

The streamer does not decode and re-encode audio. It reads MP3 bytes from
disk and sends them at real-time speed.

The pacing math is:

```go
bytesPerSec := streamedAudioBytes / track.Duration
wait        := chunkBytes / bytesPerSec
```

If duration is wrong, pacing is wrong.

Example: if a real 254-second file is mistakenly parsed as 764 seconds,
the server sends bytes about 3x too slowly. The browser decoder runs out
of audio, then resumes when enough bytes arrive. That sounds like local
lag or small cuts even though the server is on the same machine.

This is why `mp3meta.go` now uses a real MP3 decoder for duration.

## Metadata Parsing

Title and artist come from:

```go
metadata, err := tag.ReadFrom(f)
```

The dependency is `github.com/dhowden/tag`. It handles the common ID3
variants for us:

- ID3v1 trailer tags
- ID3v2.2, ID3v2.3, ID3v2.4 header tags
- Different text encodings used inside ID3 frames

If the file has no readable title or artist, we fall back to:

```go
title  = filename without .mp3
artist = "Unknown"
```

That means a bad tag never prevents a track from playing.

## Duration Parsing

Duration comes from `github.com/hajimehoshi/go-mp3`:

```go
decoder, err := mp3.NewDecoder(f)
duration = float64(decoder.Length()) / float64(4*decoder.SampleRate())
```

Why `4 * sampleRate`?

`go-mp3` exposes decoded PCM as 16-bit stereo:

- 2 bytes per sample
- 2 channels
- 4 bytes per stereo sample frame

So:

```go
seconds = decodedBytes / (4 * samplesPerSecond)
```

This is more reliable than the old first-frame bitrate approach because
it handles common real-world differences:

- Constant bitrate MP3s
- Variable bitrate MP3s
- MPEG-1, MPEG-2, and MPEG-2.5 variants supported by the decoder
- Different sample rates, such as 44.1 kHz, 48 kHz, 22.05 kHz, etc.

## Why Dependencies Are Worth It Here

The rest of the project stays intentionally simple: `net/http`, SSE,
channels, mutexes, and file I/O. MP3 parsing is different. It is a binary
media format with many variants, and a small mistake directly becomes an
audible bug.

The dependency rule for this project is:

- Avoid dependencies for ordinary application code.
- Use a dependency when it removes fragile file-format parsing.

That is why `dhowden/tag` and `go-mp3` are acceptable here.

## Streamed Audio Bounds

Reading metadata is one problem. Streaming clean audio bytes is another.

MP3 files can contain metadata outside the actual audio frames:

- ID3v2 tags at the beginning of the file
- ID3v1 `TAG` blocks at the end of the file

Sending those bytes inside a never-ending `/stream` response can make the
browser MP3 decoder briefly lose sync. `streamer.go` avoids the common
case with `mp3AudioBounds`:

```go
audioStart, audioEnd, err := mp3AudioBounds(f, stat.Size())
```

Then it streams only:

```go
streamBytes := audioEnd - audioStart
f.Seek(audioStart, io.SeekStart)
```

That keeps ID3 metadata bytes out of the audio stream and reduces clicks
or tiny pauses at track changes.

## Stability Across Restarts

Tracks are sorted alphabetically by filename. Numeric IDs are generated
from that sorted order:

```go
ID: strconv.Itoa(i + 1)
```

This is simple and friendly in the admin UI, but it means IDs can shift
if you add a file alphabetically before existing tracks.

For a production system, use stable IDs from a database or a filename
hash. For this learning project, numeric IDs are easier to read.

## Empty Audio Directory

If `audio/` has no MP3s, the server still starts. The streamer idles:

```go
if !s.station.HasTracks() {
    time.Sleep(2 * time.Second)
    continue
}
```

The UI receives a placeholder track:

```go
Track{Title: "(no tracks loaded)", Artist: "Drop MP3s into audio/"}
```

So you can start the server, add files later, restart, and the playlist
will be rebuilt.

## Verified Result

After switching to `go-mp3`, the startup durations for the current audio
files match `ffprobe` closely:

```text
1984 - Tharavefa  TRVF.mp3              330.3s
Baani.mp3                                 137.2s
Bait Me envaguvi - Zerodhoni.mp3         284.2s
Demons Of The Deep husfuloaku.mp3        228.1s
Dhen Nudheveyney.mp3                     254.3s
Top Lore Farmer.mp3                      183.0s
```

That fixes the pacing bug where some files were streamed too slowly and
caused browser underruns.
