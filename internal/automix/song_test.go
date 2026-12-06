package automix

import (
	"encoding/binary"
	"math"
	"os"
	"slices"
	"testing"
)

// readWav reads a 16-bit or float PCM WAV, as interleaved samples.
func readWav(t *testing.T, path string) ([]float32, int, int) {
	b, err := os.ReadFile(path)
	if err != nil {
		t.Skip(err)
	}
	var ch, rate, bits, format int
	for i := 12; i+8 <= len(b); {
		id, n := string(b[i:i+4]), int(binary.LittleEndian.Uint32(b[i+4:]))
		body := b[i+8:]
		switch id {
		case "fmt ":
			format = int(binary.LittleEndian.Uint16(body))
			ch = int(binary.LittleEndian.Uint16(body[2:]))
			rate = int(binary.LittleEndian.Uint32(body[4:]))
			bits = int(binary.LittleEndian.Uint16(body[14:]))
		case "data":
			body = body[:min(n, len(body))]
			var out []float32
			if bits == 16 {
				for k := 0; k+2 <= len(body); k += 2 {
					out = append(out, float32(int16(binary.LittleEndian.Uint16(body[k:])))/32768)
				}
			} else if bits == 24 {
				for k := 0; k+3 <= len(body); k += 3 {
					v := int32(uint32(body[k])<<8|uint32(body[k+1])<<16|uint32(body[k+2])<<24) >> 8
					out = append(out, float32(v)/8388608)
				}
			} else if bits == 32 && format != 1 {
				for k := 0; k+4 <= len(body); k += 4 {
					out = append(out, math.Float32frombits(binary.LittleEndian.Uint32(body[k:])))
				}
			} else {
				t.Fatalf("format %d bits %d", format, bits)
			}
			return out, ch, rate
		}
		i += 8 + n + n%2
	}
	t.Fatal("no data")
	return nil, 0, 0
}

// TestBeatModelHearsASong runs the model on SONG_WAV, a song with drums
// at a steady tempo: its beats keep one, and a quarter of them start a bar.
func TestBeatModelHearsASong(t *testing.T) {
	path := os.Getenv("SONG_WAV")
	if path == "" {
		t.Skip("SONG_WAV not set")
	}
	m := modelForTest(t)
	pcm, ch, rate := readWav(t, path)
	mono := NewResampler(rate, ch, BeatRate).Push(nil, pcm)
	g, err := m.beats(mono)
	if err != nil {
		t.Fatal(err)
	}
	seconds := float64(len(mono)) / BeatRate
	var gaps []float64
	for i := 1; i < len(g.Beats); i++ {
		gaps = append(gaps, g.Beats[i]-g.Beats[i-1])
	}
	slices.Sort(gaps)
	bpm := 60 / gaps[len(gaps)/2]
	t.Logf("%.0f s: %d beats at %.1f bpm, %d downbeats", seconds, len(g.Beats), bpm, len(g.Downbeats))
	// Beats over the whole song, not a part of it.
	if want := seconds * bpm / 60; float64(len(g.Beats)) < 0.9*want {
		t.Errorf("%d beats, want about %.0f", len(g.Beats), want)
	}
	if r := float64(len(g.Downbeats)) / float64(len(g.Beats)); r < 0.2 || r > 0.3 {
		t.Errorf("%d downbeats of %d beats", len(g.Downbeats), len(g.Beats))
	}
}
