package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/egoist/mygo"

	"netease-music-mygo/internal/ai"
	"netease-music-mygo/internal/lyrics"
)

// AI translations of lyrics (#419): asked for by the listener, for a song
// NetEase has no translation of, or no reading of, its Japanese or Korean.
// Kept on this computer, by the song and what its lyrics say, and filled in
// whenever it plays, as NetEase's own would be.

// aiLyricsJob is the AI's translation of a song's lyrics, under way or done.
type aiLyricsJob struct {
	id     int64
	busy   bool
	err    string
	cancel context.CancelFunc
}

// aiLyrics is a song's lyrics as the AI put them, kept: the translation and
// the reading of each line, by its place among the lines with words.
type aiLyrics struct {
	Trans []string `json:"trans,omitempty"`
	Roman []string `json:"roman,omitempty"`
	Model string   `json:"model"`
}

// aiLyricsNeed says whether lines want a translation (no line has one and
// they are not in Chinese) and a reading (Japanese or Korean with none).
func aiLyricsNeed(lines []lyrics.Line) (trans, roman bool) {
	var han, kana, hangul, latin int
	for _, l := range lines {
		if l.Translation != "" {
			return false, false
		}
		if lyrics.IsCredit(l.Text) {
			continue
		}
		if l.Roman != "" {
			roman = true // NetEase's own is there
		}
		for _, r := range l.Text {
			switch {
			case unicode.In(r, unicode.Hiragana, unicode.Katakana):
				kana++
			case unicode.Is(unicode.Hangul, r):
				hangul++
			case unicode.Is(unicode.Han, r):
				han++
			case unicode.IsLetter(r):
				latin++
			}
		}
	}
	foreign := kana+hangul+latin > 0 && (kana > 0 || hangul > 0 || latin > han*2)
	return foreign, (kana > 0 || hangul > 0) && !roman
}

// sungLines are the places of the lines with words to translate.
func sungLines(lines []lyrics.Line) []int {
	var at []int
	for i, l := range lines {
		if strings.TrimSpace(l.Text) != "" && !lyrics.IsCredit(l.Text) {
			at = append(at, i)
		}
	}
	return at
}

// aiLyricsKey names a song's lyrics as they read, for their translation to
// be kept and found: another version of them is another key.
func aiLyricsKey(id int64, lines []lyrics.Line) string {
	h := sha256.New()
	for _, i := range sungLines(lines) {
		h.Write([]byte(lines[i].Text))
		h.Write([]byte{'\n'})
	}
	return fmt.Sprintf("%d-%s", id, hex.EncodeToString(h.Sum(nil))[:16])
}

// aiLyricsPrompt asks for each numbered line's translation, and its reading
// if wanted, as JSON.
func aiLyricsPrompt(lines []lyrics.Line, roman bool) ai.Request {
	var b strings.Builder
	for n, i := range sungLines(lines) {
		fmt.Fprintf(&b, "%d\t%s\n", n+1, strings.TrimSpace(lines[i].Text))
	}
	want := `{"lines":[{"n":1,"t":"译文"}]}`
	extra := ""
	if roman {
		want = `{"lines":[{"n":1,"t":"译文","r":"罗马音"}]}`
		extra = "r 是这一行的读音：日语用平文式罗马字，韩语用韩文罗马字标记法，按音节用空格隔开。"
	}
	return ai.Request{
		System: "你是歌词翻译。把用户给的每一行歌词翻译成自然、通顺的简体中文，保留歌词的语气，不要解释。" +
			"每行前面是行号，按原来的行号逐行回答，一行对一行，不合并、不拆分、不跳过。" + extra +
			"只输出 JSON，格式：" + want,
		Messages: []ai.Message{{Role: ai.User, Text: b.String()}},
	}
}

// parseAILyrics reads the AI's answer for n lines: every line answered, or
// an error, the answer dropped.
func parseAILyrics(text string, n int, roman bool, model string) (aiLyrics, error) {
	var got struct {
		Lines []struct {
			N int    `json:"n"`
			T string `json:"t"`
			R string `json:"r"`
		} `json:"lines"`
	}
	if err := ai.ParseJSON(text, &got); err != nil {
		return aiLyrics{}, errors.New("AI 的回答读不懂")
	}
	out := aiLyrics{Trans: make([]string, n), Model: model}
	if roman {
		out.Roman = make([]string, n)
	}
	seen := 0
	for _, l := range got.Lines {
		if l.N < 1 || l.N > n || out.Trans[l.N-1] != "" {
			continue
		}
		out.Trans[l.N-1] = strings.TrimSpace(l.T)
		if roman {
			out.Roman[l.N-1] = strings.TrimSpace(l.R)
		}
		if out.Trans[l.N-1] != "" {
			seen++
		}
	}
	if seen != n {
		return aiLyrics{}, fmt.Errorf("AI 只译了 %d 行，共 %d 行", seen, n)
	}
	return out, nil
}

// withAILyrics gives a copy of lines with t's translations and readings in.
func withAILyrics(lines []lyrics.Line, t aiLyrics) []lyrics.Line {
	out := append([]lyrics.Line(nil), lines...)
	for n, i := range sungLines(lines) {
		if n < len(t.Trans) {
			out[i].Translation = t.Trans[n]
		}
		if n < len(t.Roman) && out[i].Roman == "" {
			out[i].Roman = t.Roman[n]
		}
	}
	return out
}

// aiLyricsFile is where the AI's translations are kept.
func aiLyricsFile() (string, error) {
	dir, err := mygo.App.Path(mygo.PathUserData)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "ai-lyrics.json"), nil
}

// aiLyricsKept are the translations kept, read the first time.
func (a *app) aiLyricsKept() map[string]aiLyrics {
	if a.ai.kept != nil {
		return a.ai.kept
	}
	a.ai.kept = map[string]aiLyrics{}
	if path, err := aiLyricsFile(); err == nil {
		if b, err := os.ReadFile(path); err == nil {
			_ = json.Unmarshal(b, &a.ai.kept)
		}
	}
	return a.ai.kept
}

// keepAILyrics keeps t for key, and writes them all down.
func (a *app) keepAILyrics(key string, t aiLyrics) {
	kept := a.aiLyricsKept()
	kept[key] = t
	b, _ := json.Marshal(kept)
	go func() {
		if path, err := aiLyricsFile(); err == nil {
			_ = os.WriteFile(path, b, 0o600)
		}
	}()
}

// aiLyricsSync fills in what plays the AI's translation kept of it, once
// its lyrics are in: each frame, as the lyrics may come late or anew.
func (a *app) aiLyricsSync() {
	tr := a.pl.Current()
	if tr == nil {
		return
	}
	lines, loaded := a.pl.Lyrics()
	if !loaded || len(lines) == 0 || (len(lines) == a.ai.filledN && &lines[0] == a.ai.filled) {
		return
	}
	a.ai.filled, a.ai.filledN = &lines[0], len(lines)
	if t, ok := a.aiLyricsKept()[aiLyricsKey(tr.ID, lines)]; ok {
		if trans, _ := aiLyricsNeed(lines); trans {
			out := withAILyrics(lines, t)
			a.pl.SetLyrics(out)
			a.ai.filled, a.ai.filledN = &out[0], len(out)
		}
	}
}

// aiLyricsShown reports whether what plays shows the AI's translation.
func (a *app) aiLyricsShown() bool {
	tr := a.pl.Current()
	if tr == nil {
		return false
	}
	lines, loaded := a.pl.Lyrics()
	if !loaded || len(lines) == 0 {
		return false
	}
	_, ok := a.aiLyricsKept()[aiLyricsKey(tr.ID, lines)]
	return ok && lines[sungLines(lines)[0]].Translation != ""
}

// aiLyricsWanted reports whether the AI can be asked to translate what
// plays: the listener has a vendor and a key, and its lyrics want it.
func (a *app) aiLyricsWanted() bool {
	tr := a.pl.Current()
	if tr == nil || !a.aiReady() {
		return false
	}
	lines, loaded := a.pl.Lyrics()
	if !loaded || len(sungLines(lines)) == 0 || pureMusic(lines) {
		return false
	}
	trans, _ := aiLyricsNeed(lines)
	return trans
}

// translateLyrics asks the AI for the translation of what plays, and its
// reading where NetEase has none, then shows it under each line.
func (a *app) translateLyrics() {
	tr := a.pl.Current()
	client := a.aiClient()
	if tr == nil || client == nil || a.ai.job.busy {
		return
	}
	lines, _ := a.pl.Lyrics()
	_, roman := aiLyricsNeed(lines)
	id, key, n := tr.ID, aiLyricsKey(tr.ID, lines), len(sungLines(lines))
	v, _ := a.aiVendor()
	model := a.aiModel(v)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	a.ai.job = aiLyricsJob{id: id, busy: true, cancel: cancel}
	request := aiLyricsPrompt(lines, roman)
	go func() {
		defer cancel()
		resp, err := client.Stream(ctx, request, nil)
		var t aiLyrics
		if err == nil {
			t, err = parseAILyrics(resp.Text, n, roman, model)
		} else {
			err = errors.New(aiErrorText(err))
		}
		a.post(func() {
			if a.ai.job.id != id {
				return
			}
			a.ai.job.busy = false
			if err != nil {
				a.ai.job.err = err.Error()
				a.toast = "歌词没有翻译成：" + err.Error()
				return
			}
			a.ai.job.err = ""
			a.keepAILyrics(key, t)
			if cur := a.pl.Current(); cur != nil && cur.ID == id {
				lines, _ := a.pl.Lyrics()
				out := withAILyrics(lines, t)
				a.pl.SetLyrics(out)
				a.ai.filled, a.ai.filledN = &out[0], len(out)
				if a.lyricUnder() == 0 {
					a.setLyricUnder(1)
				}
			}
		})
	}()
}

// aiLyricsBusy reports whether the AI is translating what plays.
func (a *app) aiLyricsBusy() bool {
	tr := a.pl.Current()
	return tr != nil && a.ai.job.busy && a.ai.job.id == tr.ID
}
