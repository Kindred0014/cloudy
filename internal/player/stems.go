package player

import (
	"context"
	"encoding/binary"
	"math"
	"os"
	"sync"
	"time"

	"github.com/egoist/mygo/audio"

	"netease-music-mygo/internal/automix"
)

// Where the models are installed, a join hands over voice by voice (#395):
// HTDemucs parts the last 30 s of the song ending and the first 30 of the
// next into drums, bass and vocals, and the other is what is left of the
// song. Within the join each is taken on its own: the drums and the bass
// swap on the bar line in 6 ms, the vocals leave where they pause, or when
// a held note is sung out, and the other goes out through a high-pass
// rising from 25 Hz to 2.2 kHz. Outside the join, and wherever the stems
// are not there, the song plays whole; a song taken into stems and out
// again crosses over 8 ms.
//
// After Folia's automix (chthollyphile/folia-major, src/services/automix,
// AGPL-3.0, as Cloudy is).

// A StemFinder parts pcm, two channels interleaved at rate, into stems
// written to a file of its own for key, as automix.Analyzer.Stems does.
type StemFinder func(ctx context.Context, key string, pcm []float32, rate int) (automix.Stems, error)

const (
	// stemWait is how long the stems of a window may take to come.
	stemWait = 2 * time.Minute
	// stemFade is how long a song takes to go into its stems and out.
	stemFade = 8 * time.Millisecond
	// stemSwap is how long the drums and the bass take to swap.
	stemSwap = 6 * time.Millisecond
	// vocalFade is how long the vocals take to leave or come in.
	vocalFade = 30 * time.Millisecond
	// The other goes out through a high-pass rising between these.
	sweepFrom, sweepTo = 25.0, 2200.0
	// A pause in the vocals is at least vocalPause under vocalQuiet dB
	// of their loudest in the join, or under silence.
	vocalPause = 150 * time.Millisecond
	vocalQuiet = 24.0
	// Vocals under vocalSilent dB of full scale are none.
	vocalSilent = -50.0
)

// A stemWindow is a stretch of a song parted into stems: from frame from
// of its source, n frames.
type stemWindow struct {
	automix.Stems
	from, n int64
	rate    int
}

// covers reports whether the window holds frames from to to.
func (w *stemWindow) covers(from, to int64) bool {
	return w != nil && from >= w.from && to <= w.from+w.n
}

// vocal is the level of the vocals at frame, in dB; -inf outside.
func (w *stemWindow) vocal(frame int64) float64 {
	if w == nil || w.Hop <= 0 || frame < w.from {
		return math.Inf(-1)
	}
	i := (frame - w.from) / int64(w.Hop)
	if i >= int64(len(w.Vocal)) {
		return math.Inf(-1)
	}
	return float64(w.Vocal[i])
}

// A stemJob is the parting of a window, on its way: w is known once done
// closes, nil where it failed.
type stemJob struct {
	done chan struct{}
	w    *stemWindow
}

func (j *stemJob) ready() *stemWindow {
	if j == nil {
		return nil
	}
	select {
	case <-j.done:
		return j.w
	default:
		return nil
	}
}

// partWindow parts pcm, frames from from of a song at rate, as find does,
// in the background, once after closes (nil: at once) or modelWait passed:
// the helper does one thing at a time, and the beats are wanted sooner.
func partWindow(ctx context.Context, find StemFinder, key string, pcm []float32, from int64, rate int, after <-chan struct{}) *stemJob {
	j := &stemJob{done: make(chan struct{})}
	go func() {
		defer close(j.done)
		if after != nil {
			select {
			case <-after:
			case <-time.After(modelWait):
			case <-ctx.Done():
				return
			}
		}
		ctx, cancel := context.WithTimeout(ctx, stemWait)
		defer cancel()
		s, err := find(ctx, key, pcm, rate)
		if err == nil && len(s.Vocal) > 0 {
			j.w = &stemWindow{Stems: s, from: from, n: int64(len(pcm) / 2), rate: rate}
		}
	}()
	return j
}

// A stemPlan is how a song's stems go through a join, over its source's
// frames: the drums and the bass swap at cross, the vocals leave or come
// at voice, and the other is swept out from from over n, if sweep.
type stemPlan struct {
	w           *stemWindow
	from, n     int64
	cross       int64
	voice       int64
	out         bool // the song ending; else the one coming in
	sweep       bool
	until       int64 // the frame after which the song plays whole again
	swap, vfade int64 // frames
}

// gains are the drums', bass' and vocals' gains at frame.
func (p *stemPlan) gains(frame int64) (drums, vocals float64) {
	ramp := func(at, width int64) float64 { // 0 before at, 1 after
		if width <= 0 {
			if frame < at {
				return 0
			}
			return 1
		}
		return min(max(float64(frame-at)/float64(width), 0), 1)
	}
	if p.out {
		return 1 - ramp(p.cross, p.swap), 1 - ramp(p.voice, p.vfade)
	}
	return ramp(p.cross, p.swap), ramp(p.voice, p.vfade)
}

// cutoff is the other's high-pass at frame, 0 for none.
func (p *stemPlan) cutoff(frame int64) float64 {
	if !p.sweep || p.n <= 0 || frame < p.from {
		return 0
	}
	u := min(float64(frame-p.from)/float64(p.n), 1)
	return sweepFrom * math.Pow(sweepTo/sweepFrom, u)
}

// A stemLayer takes a song into its stems and out, under its stretch, so
// that the frames it counts are its source's, the stems'.
type stemLayer struct {
	audio.Decoder
	rate float64

	mu   sync.Mutex
	pos  int64
	plan *stemPlan
	f    *os.File
	raw  []byte
	hpf  biquad
	hp   [2]biquadState
	hpAt float64 // the cutoff hp is set to, 0 for none
}

func newStemLayer(d audio.Decoder) *stemLayer {
	return &stemLayer{Decoder: d, rate: float64(d.SampleRate())}
}

// use takes the song into its stems as p says, from where it is, letting
// go of a plan before.
func (l *stemLayer) use(p *stemPlan) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.drop()
	if p == nil || p.w == nil {
		return
	}
	f, err := os.Open(p.w.Path)
	if err != nil {
		return
	}
	l.plan, l.f = p, f
	l.hp, l.hpAt = [2]biquadState{}, 0
}

// drop lets the plan go; l.mu is held.
func (l *stemLayer) drop() {
	if l.f != nil {
		l.f.Close()
	}
	l.plan, l.f = nil, nil
}

// Close lets the stems go, and the source.
func (l *stemLayer) Close() error {
	l.mu.Lock()
	l.drop()
	l.mu.Unlock()
	if c, ok := l.Decoder.(interface{ Close() error }); ok {
		return c.Close()
	}
	return nil
}

func (l *stemLayer) SetPosition(frame int64) error {
	l.mu.Lock()
	l.pos = frame
	l.hp = [2]biquadState{}
	l.mu.Unlock()
	return l.Decoder.SetPosition(frame)
}

func (l *stemLayer) Read(dst []float32) (int, error) {
	n, err := l.Decoder.Read(dst)
	l.mu.Lock()
	defer l.mu.Unlock()
	frames := int64(n / 2)
	if p := l.plan; p != nil && frames > 0 {
		l.mix(dst[:2*frames], p)
	}
	l.pos += frames
	if p := l.plan; p != nil && l.pos >= p.until {
		l.drop()
	}
	return n, err
}

// toneBlockStems is how many frames the other's high-pass holds a cutoff.
const toneBlockStems = 64

// mix takes what of buf, from l.pos on, lies in the plan's window into
// its stems.
func (l *stemLayer) mix(buf []float32, p *stemPlan) {
	frames := int64(len(buf) / 2)
	start, end := l.pos, l.pos+frames
	lo, hi := max(start, p.w.from), min(end, p.w.from+p.w.n, p.until)
	if lo >= hi {
		return
	}
	need := int(hi-lo) * automix.StemsPerFrame * 2
	if cap(l.raw) < need {
		l.raw = make([]byte, need)
	}
	raw := l.raw[:need]
	if _, err := l.f.ReadAt(raw, (lo-p.w.from)*automix.StemsPerFrame*2); err != nil {
		return
	}
	fade := max(int64(stemFade.Seconds()*l.rate), 1)
	// Into the stems over fade from the window's start or the plan's, and
	// out over fade before they end.
	in := max(p.w.from, p.from-fade)
	outEnd := min(p.w.from+p.w.n, p.until)
	for f := lo; f < hi; f++ {
		if (f-lo)%toneBlockStems == 0 {
			l.tune(p.cutoff(f))
		}
		k := int(f-lo) * automix.StemsPerFrame * 2
		var s [automix.StemsPerFrame]float64
		for j := range s {
			s[j] = float64(int16(binary.LittleEndian.Uint16(raw[k+2*j:]))) / 32767
		}
		drums, vocals := p.gains(f)
		w := min(float64(f-in)/float64(fade), float64(outEnd-f)/float64(fade), 1)
		w = max(w, 0)
		i := 2 * (f - start)
		for c := range 2 {
			mix := float64(buf[i+int64(c)])
			d, b, v := s[c], s[2+c], s[4+c]
			other := mix - d - b - v
			if l.hpAt > 0 {
				other = l.hpf.run(&l.hp[c], other)
			}
			y := drums*(d+b) + vocals*v + other
			buf[i+int64(c)] = float32(mix + w*(y-mix))
		}
	}
}

// tune sets the other's high-pass to hz, 0 for none.
func (l *stemLayer) tune(hz float64) {
	if hz == l.hpAt {
		return
	}
	if hz <= 0 {
		l.hpAt = 0
		return
	}
	l.hpf, l.hpAt = highPass(l.rate, hz), hz
}

// planStems is how the stems of the song ending, out from outFrom over
// outN of its frames, and of the next, in from inFrom over inN of its,
// go through a join whose low end hands over at the share cross of it;
// held is whether a note held across the swap may be sung out. Nil, nil
// where either window does not hold its side of the join.
func planStems(out, in *stemWindow, outFrom, outN, inFrom, inN int64, cross float64, held bool) (o, i *stemPlan) {
	if out == nil || in == nil || outN <= 0 || inN <= 0 || !out.covers(outFrom, outFrom+outN) ||
		inFrom < in.from || inFrom >= in.from+in.n {
		return nil, nil
	}
	frames := func(d time.Duration, rate int) int64 { return max(int64(d.Seconds()*float64(rate)), 1) }
	xo := outFrom + int64(cross*float64(outN))
	xi := inFrom + int64(cross*float64(inN))
	voice := vocalExit(out, outFrom, outN, xo, held, float64(out.rate))
	// The next one's vocals come in once the ending one's are gone, at the
	// same moment of the join, and not before the swap.
	vi := inFrom + int64(float64(voice-outFrom)/float64(outN)*float64(inN)) + frames(vocalFade, in.rate)
	o = &stemPlan{w: out, from: outFrom, n: outN, cross: xo, voice: voice, out: true, sweep: true,
		until: outFrom + outN + frames(stemSwap, out.rate), swap: frames(stemSwap, out.rate), vfade: frames(vocalFade, out.rate)}
	vi = max(vi, xi)
	// Whole again once the join is over and the vocals are in.
	until := max(inFrom+inN, vi+frames(vocalFade, in.rate))
	i = &stemPlan{w: in, from: inFrom, n: inN, cross: xi, voice: vi,
		until: min(until, in.from+in.n), swap: frames(stemSwap, in.rate), vfade: frames(vocalFade, in.rate)}
	return o, i
}

// crossShare is the share of the join t at which the low end hands over:
// its middle, on the bar line nearest it where the model heard them,
// within the join's middle half.
func crossShare(e songEnd, t *transition, speed float64) float64 {
	span := time.Duration(float64(t.out) * speed) // of the song ending
	if span <= 0 {
		return 0.5
	}
	mid := t.at + span/2
	bars, ok := e.edge.barGridNear(mid)
	if !ok {
		return 0.5
	}
	x := bars.snap(mid, bars.period/2)
	return min(max(float64(x-t.at)/float64(span), 0.25), 0.75)
}

// stemsFor takes the song playing into its stems for the join t into n,
// where both windows are parted and the join is one that overlaps, and
// returns how the next one's come in; nil, the join as it was planned.
func (p *Player) stemsFor(t *transition, n *preload) *stemPlan {
	if p.layer == nil || p.ending == nil || n == nil || t.style == beatCut || t.style == plainBlend {
		return nil
	}
	out, in := p.ending.stems.ready(), n.partedStart()
	if out == nil || in == nil {
		return nil
	}
	speed := t.stretch
	if speed <= 0 {
		speed = 1
	}
	frame := func(d time.Duration, rate int) int64 { return int64(math.Round(d.Seconds() * float64(rate))) }
	cross := crossShare(p.ending.v, t, speed)
	o, i := planStems(out, in,
		frame(t.at, out.rate), frame(time.Duration(float64(t.out)*speed), out.rate),
		frame(t.skip, in.rate), frame(min(t.in, t.out), in.rate),
		cross, t.key != keyClashing)
	if o == nil {
		return nil
	}
	// The stems swap the low end and take the top away; the bands do not
	// as well.
	t.bands, t.sweep, t.stems = false, false, true
	t.why += "; handed over voice by voice"
	p.layer.use(o)
	return i
}

// vocalExit is the frame the ending song's vocals leave at: in their
// first pause of the join, before the swap; with none, at the swap, unless
// a note held across it may be sung out, to where it ends; at the swap
// too where none sing.
func vocalExit(w *stemWindow, from, n, cross int64, held bool, rate float64) int64 {
	loud := math.Inf(-1)
	for f := from; f < from+n; f += int64(w.Hop) {
		loud = max(loud, w.vocal(f))
	}
	if loud < vocalSilent {
		return cross
	}
	quiet := max(loud-vocalQuiet, vocalSilent)
	need := int64(vocalPause.Seconds() * rate)
	pause := func(f int64) bool { return w.vocal(f) < quiet }
	// A pause long enough, from its start.
	run, at := int64(0), int64(-1)
	for f := from; f < cross; f += int64(w.Hop) {
		if pause(f) {
			if run == 0 {
				at = f
			}
			if run += int64(w.Hop); run >= need {
				return at
			}
		} else {
			run = 0
		}
	}
	if held && !pause(cross) {
		// Sung on to the end of the note, within the join.
		for f := cross; f < from+n; f += int64(w.Hop) {
			if pause(f) {
				return f
			}
		}
		return from + n
	}
	return cross
}
