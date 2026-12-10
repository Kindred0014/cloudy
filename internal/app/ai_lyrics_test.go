package app

import (
	"context"
	"testing"

	"netease-music-mygo/internal/lyrics"
	"netease-music-mygo/internal/netease"
)

func lyricLines(texts ...string) []lyrics.Line {
	out := make([]lyrics.Line, len(texts))
	for i, t := range texts {
		out[i] = lyrics.Line{Text: t}
	}
	return out
}

// Lyrics want the AI's translation only when they have none and are not in
// Chinese, and its reading only when Japanese or Korean have none (#419).
func TestAILyricsNeed(t *testing.T) {
	for _, tc := range []struct {
		name         string
		lines        []lyrics.Line
		trans, roman bool
	}{
		{"chinese", lyricLines("作词 : 方文山", "故事的小黄花", "从出生那年就飘着"), false, false},
		{"japanese", lyricLines("作词 : 米津玄師", "夢ならばどれほどよかったでしょう"), true, true},
		{"korean", lyricLines("사랑해 너를"), true, true},
		{"english", lyricLines("Hello from the other side", "I must have called"), true, false},
		{"translated", []lyrics.Line{{Text: "Hello", Translation: "你好"}}, false, false},
		{"japanese with reading", []lyrics.Line{{Text: "夢ならば", Roman: "yume naraba"}}, true, false},
	} {
		trans, roman := aiLyricsNeed(tc.lines)
		if trans != tc.trans || roman != tc.roman {
			t.Errorf("%s: need (%v, %v), want (%v, %v)", tc.name, trans, roman, tc.trans, tc.roman)
		}
	}
}

// The AI's answer is taken only whole: every line, once; and fills in the
// lines with words, past the credits, keeping NetEase's reading.
func TestAILyricsAnswer(t *testing.T) {
	if _, err := parseAILyrics(`{"lines":[{"n":1,"t":"一"}]}`, 2, false, "m"); err == nil {
		t.Error("an answer missing a line was taken")
	}
	if _, err := parseAILyrics("我不会翻译", 1, false, "m"); err == nil {
		t.Error("prose was taken for an answer")
	}
	got, err := parseAILyrics("好的：\n```json\n{\"lines\":[{\"n\":2,\"t\":\"二\",\"r\":\"ni\"},{\"n\":1,\"t\":\"一\",\"r\":\"ichi\"}]}\n```", 2, true, "m")
	if err != nil {
		t.Fatal(err)
	}
	lines := lyricLines("作词 : 某人", "いち", "", "に")
	lines[3].Roman = "ni (NetEase)"
	out := withAILyrics(lines, got)
	if out[0].Translation != "" || out[1].Translation != "一" || out[3].Translation != "二" || out[1].Roman != "ichi" || out[3].Roman != "ni (NetEase)" {
		t.Errorf("filled in wrong: %+v", out)
	}
	if lines[1].Translation != "" {
		t.Error("the lyrics given were changed")
	}
}

// Through the isolated profile's vendor, a song's lyrics come back
// translated, are kept by what they say, and show again when it plays.
func TestAILyricsRoundTrip(t *testing.T) {
	a := aiTestApp(t)
	a.settings.AIVendor = "fake"
	a.setAIKey("sk-test")
	a.ai.kept = map[string]aiLyrics{} // not the file on this computer
	lines := lyricLines("夢ならば", "どれほどよかった")
	a.pl.Cue([]netease.Track{{ID: 536622304, Name: "Lemon"}})
	a.pl.SetLyrics(lines)
	if !a.aiLyricsWanted() {
		t.Fatal("Japanese lyrics with no translation don't offer the AI")
	}
	_, roman := aiLyricsNeed(lines)
	resp, err := a.aiClient().Stream(context.Background(), aiLyricsPrompt(lines, roman), nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err := parseAILyrics(resp.Text, 2, roman, "fake-model")
	if err != nil {
		t.Fatal(err)
	}
	a.ai.kept[aiLyricsKey(536622304, lines)] = got

	a.aiLyricsSync()
	shown, _ := a.pl.Lyrics()
	if shown[1].Translation != "（测试译文）どれほどよかった" || shown[0].Roman != "tesuto" {
		t.Fatalf("kept translation not shown: %+v", shown)
	}
	if !a.aiLyricsShown() || a.aiLyricsWanted() {
		t.Error("translated lyrics aren't marked as the AI's, or still offer it")
	}
	// Other words are other lyrics: the translation isn't theirs.
	a.pl.SetLyrics(lyricLines("夢ならば", "ちがう"))
	a.aiLyricsSync()
	if shown, _ := a.pl.Lyrics(); shown[0].Translation != "" {
		t.Error("a translation was put on lyrics it wasn't made for")
	}
}
