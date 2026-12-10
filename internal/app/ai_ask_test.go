package app

import (
	"context"
	"strings"
	"testing"

	"netease-music-mygo/internal/ai"
	"netease-music-mygo/internal/netease"
)

// Through the isolated profile's vendor, a sentence takes a round of the
// search tool, then the songs it found come back to be matched (#418).
func TestAskTakesTheSearchTool(t *testing.T) {
	a := aiTestApp(t)
	a.settings.AIVendor = "fake"
	a.setAIKey("sk-test")
	old := aiListSearch
	t.Cleanup(func() { aiListSearch = old })
	var searched []string
	aiListSearch = func(q string, _ int) ([]netease.Track, error) {
		searched = append(searched, q)
		return []netease.Track{
			{ID: 1, Name: "雨天", Artists: []netease.Artist{{Name: "孙燕姿"}}, Album: netease.Album{Name: "风筝"}},
			{ID: 2, Name: "Plastic Love", Artists: []netease.Artist{{Name: "竹内まりや"}}},
		}, nil
	}
	request, top := a.askRequest("下雨天听的 City Pop")
	if top != nil || len(request.Tools) != 1 {
		t.Fatalf("the listener's artists offered unasked: %v, %d tools", top, len(request.Tools))
	}
	var doing []string
	songs, _, err := askSongs(context.Background(), a.aiClient(), request, top, func(s string) { doing = append(doing, s) })
	if err != nil {
		t.Fatal(err)
	}
	if len(searched) != 1 || searched[0] != "下雨天听的 City Pop" || len(doing) != 1 || doing[0] != "在搜：下雨天听的 City Pop" {
		t.Errorf("searched %q, said %q", searched, doing)
	}
	if len(songs) != 2 || songs[0].Title != "雨天" || songs[1].Artist != "竹内まりや" {
		t.Errorf("songs %+v", songs)
	}
}

// The listener's artists go only when they let them, and are told.
func TestAskTopArtistsOptIn(t *testing.T) {
	a := aiTestApp(t)
	a.settings.AITopArtists = true
	_, top := a.askRequest("随便来点")
	if top != nil {
		t.Error("artists offered signed out")
	}
	if got, said := askTool(ai.ToolCall{Name: "my_top_artists"}, []string{"周杰伦", "陈奕迅"}); got != "周杰伦、陈奕迅" || said == "" {
		t.Errorf("my_top_artists gave %q", got)
	}
	if tools := askTools(true); len(tools) != 2 || tools[1].Name != "my_top_artists" {
		t.Error("the artists tool isn't offered when let")
	}
}

// AI 漫游 is named for what was asked, shortened, and has its own feed.
func TestAIRoamRadio(t *testing.T) {
	if got := radioLabel(aiRoamPrefix + "适合深夜写代码时听的安静电子乐"); !strings.HasPrefix(got, "AI 漫游 · 适合深夜") || !strings.HasSuffix(got, "…") {
		t.Errorf("label %q", got)
	}
	a := aiTestApp(t) // no vendor: the feed gives nothing, asking no one
	var got []netease.Track
	called := false
	a.radioFeed(aiRoamPrefix + "x")(func(t []netease.Track) { got, called = t, true })
	if !called || got != nil {
		t.Error("AI 漫游 with no AI went on")
	}
}
