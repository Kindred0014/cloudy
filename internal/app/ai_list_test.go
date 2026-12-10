package app

import (
	"context"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"netease-music-mygo/internal/netease"
	"netease-music-mygo/internal/songmatch"
)

// A list of songs is told from a search: several lines, or names apart.
func TestLooksLikeList(t *testing.T) {
	for text, want := range map[string]bool{
		"晴天":                    false,
		"周杰伦 晴天":                false,
		"晴天\n稻香\n七里香":           true,
		"晴天、稻香、七里香、夜曲":          true,
		"晴天\n稻香":                false,
		"Lemon, 春日影, 孤勇者, 海阔天空": true,
	} {
		if got := looksLikeList(text); got != want {
			t.Errorf("looksLikeList(%q) = %v", text, got)
		}
	}
}

// Long lists go to the AI in parts, blank lines left out.
func TestPasteChunks(t *testing.T) {
	var b strings.Builder
	for i := 0; i < aiPasteChunk*2+5; i++ {
		b.WriteString("song\n\n")
	}
	chunks := pasteChunks(b.String())
	if len(chunks) != 3 || strings.Count(chunks[0], "\n") != aiPasteChunk-1 || strings.Count(chunks[2], "\n") != 4 {
		t.Fatalf("parts: %d, %q", len(chunks), chunks[len(chunks)-1])
	}
}

// Through the isolated profile's vendor, pasted lines come back as songs,
// and each is matched on NetEase: chosen, unsure, or not found.
func TestAIListPasteRoundTrip(t *testing.T) {
	a := aiTestApp(t)
	a.settings.AIVendor = "fake"
	a.setAIKey("sk-test")
	resp, err := a.aiClient().Stream(context.Background(), aiPastePrompt("晴天 - 周杰伦\n不存在的歌\n春日影"), nil)
	if err != nil {
		t.Fatal(err)
	}
	songs, err := parseSongs(resp.Text)
	if err != nil || len(songs) != 3 || songs[0] != (songmatch.Query{Title: "晴天", Artist: "周杰伦"}) || songs[2].Artist != "" {
		t.Fatalf("songs %+v, %v", songs, err)
	}
	if _, err := parseSongs("没有歌"); err == nil {
		t.Error("prose was taken for songs")
	}

	old := aiListSearch
	t.Cleanup(func() { aiListSearch = old })
	aiListSearch = func(q string, _ int) ([]netease.Track, error) {
		switch {
		case strings.HasPrefix(q, "晴天"):
			return []netease.Track{{ID: 186016, Name: "晴天", Artists: []netease.Artist{{Name: "周杰伦"}}}}, nil
		case strings.HasPrefix(q, "春日影"):
			return []netease.Track{{ID: 1, Name: "春日影", Artists: []netease.Artist{{Name: "CRYCHIC"}}}, {ID: 2, Name: "春日影", Artists: []netease.Artist{{Name: "某人"}}}}, nil
		}
		return nil, nil
	}
	l := &a.ai.list
	l.open, l.gen = true, 1
	l.items = make([]aiListItem, len(songs))
	for i, q := range songs {
		m, err := songmatch.Find(context.Background(), q, aiListSearch, nil)
		if err != nil {
			t.Fatal(err)
		}
		l.items[i] = aiListItem{q: q, m: m, matched: true}
	}
	if got := l.tracks(); len(got) != 2 || got[0].ID != 186016 {
		t.Fatalf("tracks %+v", got)
	}
	if s := a.aiListSummary(); s != "对上 2 首，1 首拿不准，1 首没找到" {
		t.Errorf("summary %q", s)
	}
	tt := ui.NewTester(a.view, 1200, 800)
	tt.Frame()
	tt.Frame()
	for _, want := range []string{"从文字导入歌单", "晴天", "周杰伦", "拿不准", "没找到", "加入歌单…"} {
		if !tt.HasText(want) {
			t.Errorf("the panel doesn't show %q", want)
		}
	}
	// Choosing another makes it sure; one taken away is not kept.
	l.items[2].pick, l.items[2].sure = 1, true
	l.items[0].gone = true
	if got := l.tracks(); len(got) != 1 || got[0].ID != 2 {
		t.Errorf("tracks after the changes %+v", got)
	}
	if s := a.aiListSummary(); s != "对上 1 首，1 首没找到" {
		t.Errorf("summary %q", s)
	}
}
