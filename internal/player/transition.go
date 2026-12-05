package player

import (
	"context"
	"io"
	"math"
	"slices"
	"time"

	"github.com/egoist/mygo/audio"

	"netease-music-mygo/internal/lyrics"
	"netease-music-mygo/internal/netease"
)

// A smart transition goes from one song to the next by how the one ends and
// the other begins, as measured of their sound, rather than over a length
// set for all of them: it leaves out the silence files end and begin with,
// fades as long as the song dies away, and joins songs that end and begin
// hard with hardly a fade. A song's end is measured from a second decoder of
// its download, once that is whole; the next song's beginning as it
// preloads. Unmeasured, songs fade for plainFade.

const (
	// plainFade is how long songs fade into each other where one's end
	// could not be measured.
	plainFade = 3 * time.Second
	// A transition overlaps the songs no longer than mostOverlap, and those
	// that join hard for hardOverlap.
	mostOverlap = 8 * time.Second
	hardOverlap = 200 * time.Millisecond
	// endWindow is how much of a song's end is measured, and startWindow of
	// the next one's start.
	endWindow   = 30 * time.Second
	startWindow = 20 * time.Second
	// smartLead is how long before its end a song is measured and the next
	// one loads: the window, with room to open and decode.
	smartLead = endWindow + 15*time.Second
	// smartLeast is how long a song must be to be measured.
	smartLeast = 2 * endWindow
	// envStep is how long each stretch of an envelope is.
	envStep = 50 * time.Millisecond
	// silentDB is under what a stretch is silence, as an RMS of full scale:
	// low enough to keep the end of a fade and a room's reverb.
	silentDB = -60.0
	// leastBody is how loud a song must be, for its end to be told from
	// silence.
	leastBody = -45.0
)

// An envelope is how loud a stretch of a song is, in dB of full scale,
// every envStep.
type envelope []float64

// body is how loud the stretch is where it is loud, not at its loudest.
func (e envelope) body() float64 {
	if len(e) == 0 {
		return math.Inf(-1)
	}
	s := slices.Sorted(slices.Values(e))
	return s[(len(s)-1)*85/100]
}

// after returns when the last step over db ends, or false with none.
func (e envelope) after(db float64) (time.Duration, bool) {
	for i := len(e) - 1; i >= 0; i-- {
		if e[i] > db {
			return time.Duration(i+1) * envStep, true
		}
	}
	return 0, false
}

// before returns when the first step over db starts, or false with none.
func (e envelope) before(db float64) (time.Duration, bool) {
	for i, v := range e {
		if v > db {
			return time.Duration(i) * envStep, true
		}
	}
	return 0, false
}

// readEnvelope reads dec on from where it is, for most at most, and returns
// its envelope and how many frames there were.
func readEnvelope(ctx context.Context, dec audio.Decoder, most time.Duration, m *edgeMeter) (envelope, int64, error) {
	ch, rate := max(1, dec.Channels()), dec.SampleRate()
	if rate <= 0 {
		return nil, 0, io.ErrUnexpectedEOF
	}
	step := max(1, int(envStep.Seconds()*float64(rate)))
	limit := int64(most.Seconds() * float64(rate))
	var env envelope
	var frames int64
	var sum float64
	n := 0
	add := func() {
		env = append(env, 10*math.Log10(sum/float64(n*ch)+1e-12))
		sum, n = 0, 0
	}
	buf := make([]float32, 4096*ch)
	for frames < limit {
		if err := ctx.Err(); err != nil {
			return nil, 0, err
		}
		k, err := dec.Read(buf)
		if m != nil && k > 0 {
			m.write(buf[:k-k%ch], ch)
		}
		for i := 0; i+ch <= k; i += ch {
			for _, v := range buf[i : i+ch] {
				sum += float64(v) * float64(v)
			}
			frames++
			if n++; n == step {
				add()
			}
		}
		if err == io.EOF || err == nil && k == 0 {
			break
		}
		if err != nil {
			return nil, 0, err
		}
	}
	if n > 0 {
		add()
	}
	return env, frames, nil
}

// A songEnd is how a song ends: quiet is where it falls well under its body
// for good, end where its sound does, and length where its file does, all
// from its start.
type songEnd struct {
	quiet, end, length time.Duration
	// Of its last seconds of sound: how loud, in dB of full scale, whether
	// that is as loud as the song (it ends hot, cut off rather than dying
	// away), and how fast it falls, in dB a second.
	level float64
	hot   bool
	slope float64
	edge  edge
}

// measureEnd measures the end of the song s decodes.
func measureEnd(ctx context.Context, s audio.Decoder) (songEnd, bool) {
	rate, total := s.SampleRate(), s.Len()
	if rate <= 0 || total <= 0 {
		return songEnd{}, false
	}
	from := max(0, total-int64(endWindow.Seconds()*float64(rate)))
	if s.SetPosition(from) != nil {
		return songEnd{}, false
	}
	m := newEdgeMeter(rate, time.Duration(float64(from)/float64(rate)*float64(time.Second)))
	env, n, err := readEnvelope(ctx, s, 2*endWindow, m)
	if err != nil {
		return songEnd{}, false
	}
	at := func(frames int64) time.Duration {
		return time.Duration(float64(frames) / float64(rate) * float64(time.Second))
	}
	// A file that does not end where it says, as a variable bit rate MP3
	// that seeks to the wrong place: where in it the end is heard is not
	// known.
	if d := at(from+n) - at(total); d > 500*time.Millisecond || d < -500*time.Millisecond {
		return songEnd{}, false
	}
	e, ok := endOf(env, at(from), at(from+n))
	e.edge = m.result()
	return e, ok
}

// endOf is the songEnd of a song whose envelope from start on is env, its
// file ending at length.
func endOf(env envelope, start, length time.Duration) (songEnd, bool) {
	body := env.body()
	end, ok := env.after(silentDB)
	if !ok || body < leastBody {
		return songEnd{}, false
	}
	quiet, _ := env.after(body - 20)
	sound := min(start+end, length)
	e := songEnd{quiet: min(start+quiet, sound), end: sound, length: length}
	// The last seconds before it falls well under its body.
	q := int(quiet / envStep)
	e.level = env.mean(q-int(edgeSpan/envStep), q)
	e.hot = e.level >= body-hotDB
	e.slope = env.slope(int(end/envStep)-int(slopeSpan/envStep), int(end/envStep))
	return e, true
}

// A songStart is how a song begins: after lead of silence, its sound takes
// rise to come up to its body.
type songStart struct {
	lead, rise time.Duration
	// Of its first seconds of sound: how loud, and whether at once as loud
	// as the song.
	level float64
	hot   bool
	edge  edge
}

// startOf is the songStart of a song whose envelope from its start is env.
func startOf(env envelope) (songStart, bool) {
	body := env.body()
	lead, ok := env.before(silentDB)
	if !ok || body < leastBody {
		return songStart{}, false
	}
	up, _ := env.before(body - 10)
	s := songStart{lead: lead, rise: max(0, up-lead)}
	l := int(lead / envStep)
	s.level = env.mean(l, l+int(edgeSpan/envStep))
	s.hot = s.rise <= hotRise && env.mean(l, l+int(time.Second/envStep)) >= body-hotDB
	return s, true
}

// How long the edges' level is measured over, how long the end's fall,
// how near the song's body an edge is hot, and how soon a hot start rises.
const (
	edgeSpan  = 4 * time.Second
	slopeSpan = 8 * time.Second
	hotDB     = 4.0
	hotRise   = 150 * time.Millisecond
)

// mean is the level of steps from to to, as a mean of power, in dB; -inf
// with none.
func (e envelope) mean(from, to int) float64 {
	from, to = max(from, 0), min(to, len(e))
	if to <= from {
		return math.Inf(-1)
	}
	var p float64
	for _, v := range e[from:to] {
		p += math.Pow(10, v/10)
	}
	return 10 * math.Log10(p/float64(to-from)+1e-12)
}

// slope is how fast the level of steps from to to rises, in dB a second, as
// the least-squares line through them: falling, it is negative.
func (e envelope) slope(from, to int) float64 {
	from, to = max(from, 0), min(to, len(e))
	n := float64(to - from)
	if n < 2 {
		return 0
	}
	var sx, sy, sxx, sxy float64
	for i, v := range e[from:to] {
		x := float64(i) * envStep.Seconds()
		v = max(v, silentDB)
		sx, sy, sxx, sxy = sx+x, sy+v, sxx+x*x, sxy+x*v
	}
	d := n*sxx - sx*sx
	if d == 0 {
		return 0
	}
	return (n*sxy - sx*sy) / d
}

// An ending is the end of the song playing, being measured: v and ok are
// known once done closes.
type ending struct {
	done chan struct{}
	stop context.CancelFunc
	v    songEnd
	ok   bool
}

func (e *ending) ready() bool {
	select {
	case <-e.done:
		return true
	default:
		return false
	}
}

// measureEnding starts measuring the end of the song playing, once all of
// it is in, unless it was.
func (p *Player) measureEnding() {
	s, _ := p.stream.(*checkedStream)
	if p.ending != nil || s == nil || !s.whole() {
		return
	}
	dl, _ := s.source()
	ctx, cancel := context.WithCancel(context.Background())
	e := &ending{done: make(chan struct{}), stop: cancel}
	p.ending = e
	durationMs := p.track.Duration
	go func() {
		defer close(e.done)
		defer cancel()
		ms, err := openSharedContext(ctx, dl, durationMs)
		if err != nil {
			return
		}
		defer ms.Close()
		e.v, e.ok = measureEnd(ctx, ms)
	}()
}

// measureStart measures how the preload's song begins, once it opened.
func (n *preload) measureStart() {
	defer close(n.started)
	select {
	case <-n.audio:
	case <-n.starting.Done():
		return
	}
	if n.err != nil || n.s == nil {
		return
	}
	dl, _ := n.s.source()
	if dl == nil {
		return
	}
	ms, err := openSharedContext(n.starting, dl, n.track.Duration)
	if err != nil {
		return
	}
	defer ms.Close()
	m := newEdgeMeter(ms.SampleRate(), 0)
	if env, _, err := readEnvelope(n.starting, ms, startWindow, m); err == nil {
		n.start, n.startOK = startOf(env)
		n.start.edge = m.result()
	}
}

// begins returns how the preload's song begins, if it is measured yet.
func (n *preload) begins() (songStart, bool) {
	select {
	case <-n.started:
		return n.start, n.startOK
	default:
		return songStart{}, false
	}
}

// A transition is how one song goes into the next: from at on, the one
// fades out over out, and the next, from skip into it, in over in.
type transition struct {
	at, out, in, skip time.Duration
}

// planTransition plans how a song that ends as e says goes into one that
// begins as s says, if known. Nothing else starts before sung, the end of
// the words. Songs that follow each other on their album are not mixed: only
// a silence between them goes. False with nothing to do but play on to the
// end.
func planTransition(e songEnd, s songStart, known bool, sung time.Duration, album bool) (transition, bool) {
	if album {
		if e.length-e.end < time.Second {
			return transition{}, false
		}
		return transition{at: e.end, out: hardOverlap, in: hardOverlap}, true
	}
	if !known {
		s = songStart{rise: time.Second}
	}
	abrupt := s.rise < 500*time.Millisecond
	dies := e.end - e.quiet
	// What dies away fades for as long as it does; what begins softly
	// comes in over what is still there.
	d := max(dies, min(s.rise, 4*time.Second))
	if dies < 300*time.Millisecond && abrupt {
		d = hardOverlap
	} else {
		d = min(max(d, time.Second), mostOverlap)
	}
	if sung > 0 {
		d = max(hardOverlap, min(d, e.end-sung))
	}
	t := transition{at: e.end - d, out: d, in: d}
	if abrupt {
		// It begins at its loudest: faded in slowly, its first beat would
		// be lost.
		t.in = min(d, 500*time.Millisecond)
	}
	if s.lead >= 500*time.Millisecond {
		t.skip = s.lead - 150*time.Millisecond
	}
	return t, true
}

// sungUntil is when the last of the words of lines is sung, or 0 for none:
// where only the start of the line is known, a few seconds after.
func sungUntil(lines []lyrics.Line) time.Duration {
	if len(lines) == 0 || lyrics.IsPlain(lines) {
		return 0
	}
	for _, l := range slices.Backward(lines) {
		if l.Text == "" {
			continue
		}
		if l.Timed && len(l.Words) > 0 {
			return l.Words[len(l.Words)-1].End
		}
		return l.At + min(max(0, l.End-l.At), 4*time.Second)
	}
	return 0
}

// nextOnAlbum reports whether next follows t on the album both are on.
func nextOnAlbum(t, next *netease.Track) bool {
	return t.Album.ID != 0 && t.Album.ID == next.Album.ID && t.No > 0 && next.No == t.No+1 && t.Cd == next.Cd
}

// smart reports whether songs go into each other by how they end and begin.
func (p *Player) smart() bool { return p.Smart != nil && p.Smart() }

// smartEnd goes into the track at order[at], or round again, as its
// transition says, when it is time. False when the end is not measured, and
// the plain fade is to be made.
func (p *Player) smartEnd(at int) bool {
	p.measureEnding()
	e := p.ending
	if e == nil || !e.ready() || !e.ok {
		return false
	}
	if p.endFade == p.gen {
		return true
	}
	if p.repeat == RepeatOne {
		// Round again, without the silence.
		if e.v.length-e.v.end >= time.Second && time.Since(p.roundAt) > time.Second && p.due(e.v.end) {
			p.roundAt = time.Now()
			p.ended()
		}
		return true
	}
	n := p.pre
	if n == nil {
		return true
	}
	next := p.queue[p.order[at]]
	start, known := n.begins()
	var sung time.Duration
	if p.lyricsLoaded {
		sung = sungUntil(p.lyrics)
	}
	t, ok := planTransition(e.v, start, known, sung, nextOnAlbum(p.track, &next))
	// Not in yet, the next starts as soon as it is, over what is left of
	// the end.
	if !ok || !p.due(t.at-armLead) {
		return true
	}
	// Its end set to fade out well before the frames are decoded; the
	// next comes in under it a moment before, lined up on the frame.
	if !p.isArmed() {
		p.arm(t.at, t.out)
	}
	if !p.due(t.at-crossLead) || !n.ready() || n.err != nil {
		return true
	}
	if n.info != nil && n.info.Path != "" {
		if _, mp3 := n.s.(*mp3Stream); mp3 {
			// The listener's own MP3 may be of a variable bit rate, in
			// which a seek lands too far.
			t.skip = 0
		}
	}
	t.out = p.armed.d
	t.in = min(t.in, t.out)
	p.endFade = p.gen
	p.startAt = t.skip
	p.crossTo(at, t.out, t.in)
	return true
}

// due reports whether the track playing is at pos, or past it. A moment
// before, the player looks again just then, finer than watchEnd does.
func (p *Player) due(pos time.Duration) bool {
	wait := pos - p.Position()
	if wait <= 5*time.Millisecond {
		return true
	}
	if wait < 300*time.Millisecond && p.endWait != p.gen {
		p.endWait = p.gen
		gen := p.gen
		time.AfterFunc(wait, func() {
			p.post(func() {
				if gen != p.gen {
					return
				}
				p.endWait = 0
				if p.out != nil {
					p.nearEnd(p.out.Duration() - p.out.Position())
				}
			})
		})
	}
	return false
}
