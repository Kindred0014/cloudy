package app

import (
	"encoding/json"
	"fmt"
	"strings"

	"netease-music-mygo/internal/ai"
)

// startFakeAI gives an isolated profile a vendor that answers by itself,
// with no key of anyone's, kept in memory: for the AI features to be tried
// and checked through the MCP.
func (a *app) startFakeAI() {
	aiSecrets = &memorySecrets{}
	srv := ai.NewFakeServerFunc(fakeAIReply)
	a.ai.fake = ai.Vendor{ID: "fake", Name: "测试服务商（仅隔离实例）", Protocol: ai.OpenAI, BaseURL: srv.URL + "/v1", Models: []string{"fake-model"}}
}

// fakeAIReply is what the fake vendor says to a request: what each feature
// asks for, made up, and to anything else, a word.
func fakeAIReply(r ai.Request) (ai.FakeReply, bool) {
	text := ""
	if len(r.Messages) > 0 {
		text = r.Messages[len(r.Messages)-1].Text
	}
	if strings.Contains(r.System, "歌单整理助手") {
		return fakeSongs(text), true
	}
	if strings.Contains(r.System, "歌词翻译") {
		return fakeLyrics(text, strings.Contains(r.System, "罗马音")), true
	}
	return ai.FakeReply{Text: []string{"可", "以"}}, true
}

// fakeLyrics "translates" numbered lines: each marked, so it shows.
func fakeLyrics(text string, roman bool) ai.FakeReply {
	type line struct {
		N int    `json:"n"`
		T string `json:"t"`
		R string `json:"r,omitempty"`
	}
	var out struct {
		Lines []line `json:"lines"`
	}
	for _, l := range strings.Split(strings.TrimSpace(text), "\n") {
		n, words, ok := strings.Cut(l, "\t")
		if !ok {
			continue
		}
		got := line{T: "（测试译文）" + words}
		fmt.Sscan(n, &got.N)
		if roman {
			got.R = "tesuto"
		}
		out.Lines = append(out.Lines, got)
	}
	b, _ := json.Marshal(out)
	return ai.FakeReply{Text: []string{"```json\n", string(b), "\n```"}}
}

// fakeSongs "finds" the songs in pasted lines: each line a song, its
// artist after " - " if any.
func fakeSongs(text string) ai.FakeReply {
	type song struct {
		Title  string `json:"title"`
		Artist string `json:"artist"`
	}
	var out struct {
		Songs []song `json:"songs"`
	}
	for _, l := range strings.Split(text, "\n") {
		for _, s := range strings.Split(l, "、") {
			title, artist, _ := strings.Cut(strings.TrimSpace(s), " - ")
			if title != "" {
				out.Songs = append(out.Songs, song{title, artist})
			}
		}
	}
	b, _ := json.Marshal(out)
	return ai.FakeReply{Text: []string{string(b)}}
}
