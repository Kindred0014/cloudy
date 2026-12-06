package player

import (
	"context"
	"io"
	"math"
	"testing"
	"time"

	"netease-music-mygo/internal/lyrics"
	"netease-music-mygo/internal/netease"
)

// shapedDecoder is a tone of 8 kHz mono, as loud at each moment as level
// says.
type shapedDecoder struct {
	n, pos int64
	says   int64 // the length it says it has, 0 for its own
	level  func(sec float64) float64
}

func (d *shapedDecoder) SampleRate() int { return 8000 }
func (d *shapedDecoder) Channels() int   { return 1 }
func (d *shapedDecoder) Len() int64 {
	if d.says != 0 {
		return d.says
	}
	return d.n
}
func (d *shapedDecoder) SetPosition(f int64) error { d.pos = f; return nil }
func (d *shapedDecoder) Read(buf []float32) (int, error) {
	if d.pos >= d.n {
		return 0, io.EOF
	}
	n := int(min(int64(len(buf)), d.n-d.pos))
	for i := range n {
		t := float64(d.pos) / 8000
		buf[i] = float32(d.level(t) * math.Sin(2*math.Pi*440*t))
		d.pos++
	}
	return n, nil
}

func near(a, b time.Duration) bool { return (a - b).Abs() <= 2*envStep }

const sec = time.Second

func TestMeasureEnd(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		name       string
		level      func(float64) float64
		quiet, end time.Duration
	}{
		{"hard, then 4 s of silence", func(t float64) float64 {
			if t < 96 {
				return 0.5
			}
			return 0
		}, 96 * sec, 96 * sec},
		{"to the file's end", func(float64) float64 { return 0.5 }, 100 * sec, 100 * sec},
		// 60 dB down over 10 s, from 0.5: 20 dB under the body after 3.3 s,
		// and silent (an RMS of -60 dB) after 8.5.
		{"fading", func(t float64) float64 { return 0.5 * math.Pow(10, -6*max(0, t-88)/20) }, 91300 * time.Millisecond, 96500 * time.Millisecond},
		{"a hidden track after silence", func(t float64) float64 {
			if t > 80 && t < 95 {
				return 0
			}
			return 0.5
		}, 100 * sec, 100 * sec},
	} {
		got, ok := measureEnd(ctx, &shapedDecoder{n: 800000, level: c.level})
		if !ok || !near(got.quiet, c.quiet) || !near(got.end, c.end) || !near(got.length, 100*sec) {
			t.Errorf("%s: %+v %v, want quiet %v end %v", c.name, got, ok, c.quiet, c.end)
		}
	}
	if _, ok := measureEnd(ctx, &shapedDecoder{n: 800000, level: func(float64) float64 { return 0 }}); ok {
		t.Error("silence has an end")
	}
	// A file that ends elsewhere than it says is not trusted.
	if _, ok := measureEnd(ctx, &shapedDecoder{n: 800000, says: 820000, level: func(float64) float64 { return 0.5 }}); ok {
		t.Error("trusted a file shorter than it says")
	}
}

func TestStartOf(t *testing.T) {
	read := func(level func(float64) float64) songStart {
		t.Helper()
		env, _, err := readEnvelope(context.Background(), &shapedDecoder{n: 800000, level: level}, startWindow)
		if err != nil {
			t.Fatal(err)
		}
		s, ok := startOf(env)
		if !ok {
			t.Fatal("not measured")
		}
		return s
	}
	s := read(func(t float64) float64 {
		if t < 2 {
			return 0
		}
		return 0.5
	})
	if !near(s.lead, 2*sec) || s.rise != 0 {
		t.Errorf("after silence: %+v", s)
	}
	// Rising 40 dB over 8 s: 10 dB under after 6.
	s = read(func(t float64) float64 { return 0.5 * math.Pow(10, -5*max(0, 8-t)/20) })
	if s.lead != 0 || !near(s.rise, 6*sec) {
		t.Errorf("rising: %+v", s)
	}
}

func TestPlanTransition(t *testing.T) {
	ms := time.Millisecond
	hard := songEnd{quiet: 96 * sec, end: 96 * sec, length: 100 * sec}
	dying := songEnd{quiet: 91 * sec, end: 96 * sec, length: 100 * sec}
	slow := songEnd{quiet: 80 * sec, end: 96 * sec, length: 100 * sec}
	whole := songEnd{quiet: 100 * sec, end: 100 * sec, length: 100 * sec}
	for _, c := range []struct {
		name  string
		e     songEnd
		s     songStart
		known bool
		sung  time.Duration
		album bool
		want  transition
		ok    bool
	}{
		{"hard into hard joins without silence", hard, songStart{}, true, 0, false, transition{at: 95800 * ms, out: 200 * ms, in: 200 * ms}, true},
		{"as long as it dies away, the next at once", dying, songStart{}, true, 0, false, transition{at: 91 * sec, out: 5 * sec, in: 500 * ms}, true},
		{"a soft start comes in slowly", hard, songStart{rise: 3 * sec}, true, 0, false, transition{at: 93 * sec, out: 3 * sec, in: 3 * sec}, true},
		{"no longer than the most", slow, songStart{rise: 9 * sec}, true, 0, false, transition{at: 88 * sec, out: 8 * sec, in: 8 * sec}, true},
		{"not over the last words", dying, songStart{}, true, 94 * sec, false, transition{at: 94 * sec, out: 2 * sec, in: 500 * ms}, true},
		{"words to the end", dying, songStart{}, true, 99 * sec, false, transition{at: 95800 * ms, out: 200 * ms, in: 200 * ms}, true},
		{"the next's silence is skipped", hard, songStart{lead: 2 * sec}, true, 0, false, transition{at: 95800 * ms, out: 200 * ms, in: 200 * ms, skip: 1850 * ms}, true},
		{"unknown start", hard, songStart{}, false, 0, false, transition{at: 95 * sec, out: sec, in: sec}, true},
		{"on its album, the silence goes", dying, songStart{lead: 2 * sec}, true, 0, true, transition{at: 96 * sec, out: 200 * ms, in: 200 * ms}, true},
		{"on its album, without a gap it plays on", whole, songStart{}, true, 0, true, transition{}, false},
	} {
		got, ok := planTransition(c.e, c.s, c.known, c.sung, c.album)
		if got != c.want || ok != c.ok {
			t.Errorf("%s: %+v %v, want %+v %v", c.name, got, ok, c.want, c.ok)
		}
	}
}

func TestSungUntil(t *testing.T) {
	timed := []lyrics.Line{
		{At: 80 * sec, Text: "a", Timed: true, Words: []lyrics.Word{{Text: "a", Start: 80 * sec, End: 83 * sec}}},
		{At: 90 * sec},
	}
	if got := sungUntil(timed); got != 83*sec {
		t.Errorf("timed words: %v", got)
	}
	if got := sungUntil([]lyrics.Line{{At: 10 * sec, End: 12 * sec, Text: "a"}, {At: 80 * sec, End: 100 * sec, Text: "b"}}); got != 84*sec {
		t.Errorf("timed lines: %v", got)
	}
	if got := sungUntil(nil); got != 0 {
		t.Errorf("no lyrics: %v", got)
	}
}

func TestNextOnAlbum(t *testing.T) {
	on := func(album int64, no, cd int) *netease.Track {
		return &netease.Track{Album: netease.Album{ID: album}, No: netease.Num(no), Cd: netease.Num(cd)}
	}
	for _, c := range []struct {
		a, b *netease.Track
		want bool
	}{
		{on(7, 3, 1), on(7, 4, 1), true},
		{on(7, 3, 1), on(7, 5, 1), false},
		{on(7, 3, 1), on(7, 4, 2), false},
		{on(7, 3, 1), on(8, 4, 1), false},
		{on(0, 3, 1), on(0, 4, 1), false},
		{on(7, 0, 0), on(7, 1, 0), false},
	} {
		if got := nextOnAlbum(c.a, c.b); got != c.want {
			t.Errorf("%+v then %+v: %v", c.a, c.b, got)
		}
	}
}

// smartPlayer plays the first of two songs, smart, its end measured as e.
func smartPlayer(t *testing.T, e songEnd, ok bool) (*Player, chan func()) {
	t.Helper()
	p, ch := gaplessPlayer(t)
	p.Smart = func() bool { return true }
	done := make(chan struct{})
	close(done)
	p.ending = &ending{done: done, stop: func() {}, v: e, ok: ok}
	p.nearEnd(40 * time.Second)
	waitPreload(t, p, ch)
	<-p.pre.started
	if p.Current().ID != 1 {
		t.Fatal("the next song came before its time")
	}
	return p, ch
}

func at(p *Player, pos time.Duration) {
	p.out.Pause()
	p.out.Seek(pos)
	p.nearEnd(p.Duration() - pos)
}

// The next song starts where the sound ends, not where the file does.
func TestSmartLeavesOutTheSilence(t *testing.T) {
	p, _ := smartPlayer(t, songEnd{quiet: time.Second, end: time.Second, length: 60 * time.Second}, true)
	p.pre.start, p.pre.startOK = songStart{}, true
	at(p, 100*time.Millisecond)
	if p.Current().ID != 1 {
		t.Fatal("went on before the sound ended")
	}
	at(p, 900*time.Millisecond)
	if p.Current().ID != 2 || p.tail == nil {
		t.Fatalf("did not go on as the sound ended: %d", p.Current().ID)
	}
}

// The silence the next song begins with is skipped, its lyrics kept in time.
func TestSmartSkipsTheLead(t *testing.T) {
	p, _ := smartPlayer(t, songEnd{quiet: time.Second, end: time.Second, length: 60 * time.Second}, true)
	p.pre.start, p.pre.startOK = songStart{lead: 1150 * time.Millisecond}, true
	at(p, 900*time.Millisecond)
	if p.Current().ID != 2 {
		t.Fatal("did not go on")
	}
	if pos := p.Position(); pos < 900*time.Millisecond || pos > 1500*time.Millisecond {
		t.Fatalf("the next starts at %v, not past its silence", pos)
	}
	if p.startAt != 0 {
		t.Fatal("the song after it would start there too")
	}
}

// With an end that could not be measured, the songs fade plainly.
func TestSmartFallsBack(t *testing.T) {
	p, _ := smartPlayer(t, songEnd{}, false)
	p.nearEnd(10 * time.Second)
	if p.Current().ID != 1 {
		t.Fatal("faded too soon")
	}
	p.nearEnd(2 * time.Second)
	if p.Current().ID != 2 || p.tail == nil {
		t.Fatal("no plain fade")
	}
}

// Pausing after this song leaves its end, silence and all, alone.
func TestSmartStopsAfterSong(t *testing.T) {
	p, _ := smartPlayer(t, songEnd{quiet: time.Second, end: time.Second, length: 60 * time.Second}, true)
	p.StopAfterSong = true
	at(p, 2*time.Second)
	if p.Current().ID != 1 {
		t.Fatal("went on past a song to stop after")
	}
}

// One song over goes round without its silence, once each time.
func TestSmartRoundAgain(t *testing.T) {
	p, _ := smartPlayer(t, songEnd{quiet: time.Second, end: time.Second, length: 60 * time.Second}, true)
	p.repeat = RepeatOne
	told := 0
	p.Listened = func(netease.Track, time.Duration, bool) { told++ }
	at(p, 2*time.Second)
	if p.Current().ID != 1 || p.Position() > time.Second || told != 1 {
		t.Fatalf("id %d at %v, told %d", p.Current().ID, p.Position(), told)
	}
	p.nearEnd(58 * time.Second)
	if told != 1 {
		t.Fatal("went round twice")
	}
}

// Two songs crossing even in power are together as loud as either.
func TestCrossIsEvenInPower(t *testing.T) {
	now := time.Now()
	out := fader{from: 1, to: 0, start: now, dur: time.Second, power: true}
	in := fader{from: 0, to: 1, start: now, dur: time.Second, power: true}
	for i := range 11 {
		at := now.Add(time.Duration(i) * 100 * time.Millisecond)
		a, b := out.level(at), in.level(at)
		if p := a*a + b*b; math.Abs(p-1) > 1e-9 {
			t.Errorf("after %d00 ms: power %v", i, p)
		}
	}
}
