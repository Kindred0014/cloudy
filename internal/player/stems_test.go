package player

import (
	"encoding/binary"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"testing"

	"netease-music-mygo/internal/automix"
)

// pcmDecoder plays pcm, two channels interleaved, at rate.
type pcmDecoder struct {
	pcm  []float32
	rate int
	at   int64
}

func (d *pcmDecoder) SampleRate() int { return d.rate }
func (d *pcmDecoder) Channels() int   { return 2 }
func (d *pcmDecoder) Len() int64      { return int64(len(d.pcm) / 2) }
func (d *pcmDecoder) SetPosition(frame int64) error {
	d.at = frame
	return nil
}
func (d *pcmDecoder) Read(dst []float32) (int, error) {
	k := min(int64(len(dst)/2), d.Len()-d.at)
	copy(dst, d.pcm[2*d.at:2*(d.at+k)])
	d.at += k
	return int(2 * k), nil
}

// stemSong is n frames of a song at rate and its stems, written under dir:
// drums, bass and vocals each a noise of their own, the other another, and
// the song their sum.
func stemSong(t *testing.T, n int64, rate int) (song []float32, stems [6][]float32, w *stemWindow) {
	t.Helper()
	r := rand.New(rand.NewPCG(1, 2))
	for k := range stems {
		stems[k] = make([]float32, n)
		for i := range stems[k] {
			stems[k][i] = float32(math.Round((r.Float64()*0.4-0.2)*32767) / 32767)
		}
	}
	song = make([]float32, 2*n)
	for i := range n {
		for c := range 2 {
			other := r.Float64()*0.2 - 0.1
			song[2*i+int64(c)] = float32(float64(stems[c][i]+stems[2+c][i]+stems[4+c][i]) + other)
		}
	}
	path := filepath.Join(t.TempDir(), "song.stems")
	if err := writeStemsForTest(path, stems, n); err != nil {
		t.Fatal(err)
	}
	return song, stems, &stemWindow{Stems: automix.Stems{Path: path, Hop: rate / 50, Vocal: make([]float32, n/int64(rate/50)+1)}, n: n, rate: rate}
}

// layerRead plays song through a layer using p, all of it, a block at a time.
func layerRead(song []float32, rate int, p *stemPlan) []float32 {
	l := newStemLayer(&pcmDecoder{pcm: song, rate: rate})
	l.use(p)
	out := make([]float32, len(song))
	for at := 0; at < len(out); {
		k, _ := l.Read(out[at:min(len(out), at+2*333)])
		if k == 0 {
			break
		}
		at += k
	}
	return out
}

// Where the plan keeps every stem at full, the song comes out as it went
// in, to the sample: the other is the song less the three.
func TestStemLayerPassesSongWhole(t *testing.T) {
	const rate, n = 8000, 16000
	song, _, w := stemSong(t, n, rate)
	p := &stemPlan{w: w, from: 4000, n: 8000, cross: 1 << 40, voice: 1 << 40, out: true, until: n, swap: 48, vfade: 240}
	out := layerRead(song, rate, p)
	for i := range song {
		if math.Abs(float64(out[i]-song[i])) > 1e-6 {
			t.Fatalf("sample %d: %v, want %v", i, out[i], song[i])
		}
	}
}

// Past the swap the ending song has no drums and no bass, and past the
// vocals' exit no vocals, the rest as it was; before, it is whole.
func TestStemLayerSwaps(t *testing.T) {
	const rate, n = 8000, 16000
	song, stems, w := stemSong(t, n, rate)
	p := &stemPlan{w: w, from: 2000, n: 12000, cross: 6000, voice: 9000, out: true, until: n, swap: 48, vfade: 240}
	out := layerRead(song, rate, p)
	near := func(i int64, want float64) {
		t.Helper()
		if got := float64(out[2*i]); math.Abs(got-want) > 1e-5 {
			t.Fatalf("frame %d: %v, want %v", i, got, want)
		}
	}
	for _, i := range []int64{100, 2500, 5999} {
		near(i, float64(song[2*i]))
	}
	for _, i := range []int64{6100, 7000, 8999} {
		near(i, float64(song[2*i]-stems[0][i]-stems[2][i]))
	}
	for _, i := range []int64{9300, 12000} {
		near(i, float64(song[2*i]-stems[0][i]-stems[2][i]-stems[4][i]))
	}
}

// Out of its window the layer leaves the song alone, and it lets the
// stems go once the plan is over.
func TestStemLayerOutsideWindow(t *testing.T) {
	const rate, n = 8000, 16000
	song, _, w := stemSong(t, n, rate)
	w.from, w.n = 4000, 6000 // stems of frames 4000-10000 only
	l := newStemLayer(&pcmDecoder{pcm: song, rate: rate})
	l.use(&stemPlan{w: w, from: 5000, n: 4000, cross: 5000, voice: 5000, out: true, until: 9000, swap: 48, vfade: 240})
	buf := make([]float32, 2*n)
	l.Read(buf)
	for _, i := range []int{100, 3999, 12000} {
		if buf[2*i] != song[2*i] {
			t.Errorf("frame %d changed outside the window", i)
		}
	}
	if l.plan != nil || l.f != nil {
		t.Error("the plan kept after it ended")
	}
}

// The vocals leave at their first long pause before the swap; with none,
// at the swap, or sung out to the end of a note held across it.
func TestVocalExit(t *testing.T) {
	const rate = 1000
	w := &stemWindow{Stems: automix.Stems{Hop: 20}, n: 10000, rate: rate}
	sing := func(level float32, from, to int) {
		for i := from / 20; i < to/20; i++ {
			w.Vocal[i] = level
		}
	}
	reset := func() {
		w.Vocal = make([]float32, 500)
		sing(-80, 0, 10000)
	}
	reset()
	if got := vocalExit(w, 0, 10000, 5000, true, rate); got != 5000 {
		t.Errorf("no vocals: %d, want the swap", got)
	}
	sing(-10, 0, 10000)
	sing(-60, 3000, 3100) // too short
	sing(-60, 4000, 4400)
	if got := vocalExit(w, 0, 10000, 5000, false, rate); got != 4000 {
		t.Errorf("pause: %d, want 4000", got)
	}
	reset()
	sing(-10, 0, 7000)
	if got := vocalExit(w, 0, 10000, 5000, false, rate); got != 5000 {
		t.Errorf("no pause: %d, want the swap", got)
	}
	if got := vocalExit(w, 0, 10000, 5000, true, rate); got != 7000 {
		t.Errorf("held: %d, want the note's end at 7000", got)
	}
}

// The next song's vocals come in after the ending one's have left, and
// neither plan is made where a window does not hold its side.
func TestPlanStems(t *testing.T) {
	const rate = 1000
	out := &stemWindow{Stems: automix.Stems{Hop: 20, Vocal: make([]float32, 1500)}, from: 0, n: 30000, rate: rate}
	for i := range out.Vocal {
		out.Vocal[i] = -10
	}
	for i := 21000 / 20; i < 21400/20; i++ {
		out.Vocal[i] = -70
	}
	in := &stemWindow{Stems: automix.Stems{Hop: 20, Vocal: make([]float32, 1500)}, from: 0, n: 30000, rate: rate}
	o, i := planStems(out, in, 20000, 8000, 1000, 8000, 0.5, false)
	if o == nil || i == nil {
		t.Fatal("no plan")
	}
	if o.cross != 24000 || i.cross != 5000 || o.voice != 21000 {
		t.Fatalf("cross %d / %d, voice %d", o.cross, i.cross, o.voice)
	}
	if i.voice < i.cross || float64(i.voice-1000)/8000 < float64(o.voice-20000)/8000 {
		t.Errorf("the next vocals at %d, before the last left", i.voice)
	}
	if !o.sweep || i.sweep || !o.out || i.out {
		t.Error("the sweep or the sides")
	}
	if o, _ := planStems(out, in, 25000, 8000, 1000, 8000, 0.5, false); o != nil {
		t.Error("a plan past the ending window")
	}
	if o, _ := planStems(out, nil, 20000, 8000, 1000, 8000, 0.5, false); o != nil {
		t.Error("a plan without the next one's stems")
	}
}

// writeStemsForTest writes stems as automix does: per frame, drums, bass
// and vocals, left and right, int16.
func writeStemsForTest(path string, s [6][]float32, n int64) error {
	buf := make([]byte, 2*automix.StemsPerFrame*n)
	for i := range n {
		for k := range automix.StemsPerFrame {
			binary.LittleEndian.PutUint16(buf[2*(int64(automix.StemsPerFrame)*i+int64(k)):], uint16(int16(math.Round(float64(s[k][i])*32767))))
		}
	}
	return os.WriteFile(path, buf, 0o644)
}
