// mp3meta.go — MP3 metadata and duration reader.
//
// This is intentionally small. MP3 duration is surprisingly easy to get
// wrong because files may be CBR, VBR, MPEG-1/2/2.5, and different sample
// rates. Instead of maintaining a fragile parser, we use two focused
// libraries:
//
//  1. github.com/dhowden/tag reads title/artist from ID3 tags.
//  2. github.com/hajimehoshi/go-mp3 decodes headers/frames and gives us
//     decoded PCM length + sample rate, which produces reliable duration.
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/dhowden/tag"
	"github.com/hajimehoshi/go-mp3"
)

// readMP3Metadata returns title, artist, duration in seconds.
// Missing tags fall back to filename + "Unknown"; duration errors are
// returned because bad duration directly breaks stream pacing.
func readMP3Metadata(path string) (title, artist string, duration float64, err error) {
	title = strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	artist = "Unknown"

	f, err := os.Open(path)
	if err != nil {
		return "", "", 0, err
	}
	defer f.Close()

	if metadata, err := tag.ReadFrom(f); err == nil {
		if metadata.Title() != "" {
			title = metadata.Title()
		}
		if metadata.Artist() != "" {
			artist = metadata.Artist()
		}
	}

	if _, err := f.Seek(0, 0); err != nil {
		return title, artist, 0, err
	}

	decoder, err := mp3.NewDecoder(f)
	if err != nil {
		return title, artist, 0, fmt.Errorf("decode mp3: %w", err)
	}

	// go-mp3 decodes to 16-bit stereo PCM: 2 channels * 2 bytes.
	const decodedBytesPerSample = 4
	if decoder.Length() <= 0 || decoder.SampleRate() <= 0 {
		return title, artist, 0, fmt.Errorf("invalid decoded mp3 length=%d sampleRate=%d", decoder.Length(), decoder.SampleRate())
	}

	duration = float64(decoder.Length()) / float64(decodedBytesPerSample*decoder.SampleRate())
	return title, artist, duration, nil
}
