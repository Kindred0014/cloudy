package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"netease-music-mygo/internal/ai"
	"netease-music-mygo/internal/netease"
	"netease-music-mygo/internal/songmatch"
)

// Asking the AI for songs in a sentence (#418): it searches NetEase as it
// sees fit, a few rounds at most, then names the songs, which the list
// matches as it does pasted ones. And on from there, as a radio (AI 漫游).

// aiAskSteps is how many rounds of searching the AI may take.
const aiAskSteps = 8

const aiAskSystem = "你是选歌助手。根据用户的描述，挑 15～25 首合适的歌。" +
	"可以用 search_songs 在网易云搜索（搜索词用歌名、歌手或风格关键词），确认歌真实存在、版本对；" +
	"一共最多搜 " + "8" + " 轮，每轮可以同时搜几个词。" +
	"挑好后只输出 JSON，不要别的文字：" + `{"songs":[{"title":"歌名","artist":"歌手"}]}` +
	"。歌名和歌手照搜索结果写。"

// askTools are what the AI may call: a search, and the listener's artists
// if they let it.
func askTools(top bool) []ai.Tool {
	tools := []ai.Tool{{
		Name:        "search_songs",
		Description: "在网易云音乐搜索歌曲，返回最多 8 首：歌名 - 歌手 - 专辑",
		Schema:      json.RawMessage(`{"type":"object","properties":{"query":{"type":"string","description":"搜索词"}},"required":["query"]}`),
	}}
	if top {
		tools = append(tools, ai.Tool{
			Name:        "my_top_artists",
			Description: "用户最近常听的歌手，按播放次数排序，最多 20 位",
			Schema:      json.RawMessage(`{"type":"object","properties":{}}`),
		})
	}
	return tools
}

// topArtistNames are the 20 artists the listener played most these 90 days.
func (a *app) topArtistNames() []string {
	if a.profile == nil {
		return nil
	}
	since := time.Now().Add(-90 * 24 * time.Hour).UnixMilli()
	count := map[string]int{}
	for _, p := range a.ledger().plays {
		if p.At < since {
			continue
		}
		for _, ar := range p.Track.Artists {
			if ar.Name != "" {
				count[ar.Name]++
			}
		}
	}
	names := make([]string, 0, len(count))
	for n := range count {
		names = append(names, n)
	}
	sort.Slice(names, func(i, j int) bool {
		if count[names[i]] != count[names[j]] {
			return count[names[i]] > count[names[j]]
		}
		return names[i] < names[j]
	})
	return names[:min(len(names), 20)]
}

// askTool runs a call the AI made, and says what came of it, and what it
// is doing, for the panel.
func askTool(call ai.ToolCall, top []string) (result, doing string) {
	switch call.Name {
	case "search_songs":
		var args struct {
			Query string `json:"query"`
		}
		_ = json.Unmarshal(call.Arguments, &args)
		q := strings.TrimSpace(args.Query)
		if q == "" {
			return "搜索词是空的", ""
		}
		tracks, err := aiListSearch(q, 8)
		if err != nil {
			return "搜索失败：" + err.Error(), "在搜：" + q
		}
		var b strings.Builder
		for _, t := range tracks {
			fmt.Fprintf(&b, "%s - %s", t.Name, t.ArtistNames())
			if t.Album.Name != "" {
				b.WriteString(" - " + t.Album.Name)
			}
			b.WriteString("\n")
		}
		if b.Len() == 0 {
			return "没有结果", "在搜：" + q
		}
		return b.String(), "在搜：" + q
	case "my_top_artists":
		if len(top) == 0 {
			return "没有记录", "在看你常听的歌手"
		}
		return strings.Join(top, "、"), "在看你常听的歌手"
	}
	return "没有这个工具", ""
}

// askSongs runs the AI's rounds for request, at most aiAskSteps, then has it
// answer: the songs it names, and the tokens it took. A vendor or model
// that takes no tools is asked once again without them.
func askSongs(ctx context.Context, client *ai.Client, request ai.Request, top []string, doing func(string)) ([]songmatch.Query, int, error) {
	tokens := 0
	for step := 0; ; step++ {
		if step == aiAskSteps {
			request.Tools = nil
			request.Messages = append(request.Messages, ai.Message{Role: ai.User, Text: "搜得够了，现在直接给出 JSON。"})
		}
		resp, err := client.Stream(ctx, request, nil)
		if err != nil && step == 0 && len(request.Tools) > 0 && ctx.Err() == nil {
			// Refused for its tools, as a model without them is.
			if e := (*ai.Error)(nil); errors.As(err, &e) && e.Kind == ai.Other {
				request.Tools = nil
				resp, err = client.Stream(ctx, request, nil)
			}
		}
		if err != nil {
			if ctx.Err() != nil {
				return nil, tokens, ctx.Err()
			}
			return nil, tokens, errors.New(aiErrorText(err))
		}
		tokens += usageOf(resp)
		if len(resp.ToolCalls) == 0 {
			songs, err := parseSongs(resp.Text)
			return songs, tokens, err
		}
		request.Messages = append(request.Messages, resp.AssistantMessage())
		for _, call := range resp.ToolCalls {
			result, said := askTool(call, top)
			if said != "" {
				doing(said)
			}
			request.Messages = append(request.Messages, ai.Message{Role: ai.ToolResult, Text: result, ToolCallID: call.ID})
		}
	}
}

// askRequest is what goes to the AI for what the listener asked.
func (a *app) askRequest(text string) (ai.Request, []string) {
	var top []string
	if a.settings.AITopArtists {
		top = a.topArtistNames()
	}
	return ai.Request{System: aiAskSystem, Messages: []ai.Message{{Role: ai.User, Text: text}}, Tools: askTools(top != nil)}, top
}

// askAI asks the AI for the songs the listener asked for in the list's text.
func (a *app) askAI() {
	l := &a.ai.list
	client := a.aiClient()
	if client == nil || strings.TrimSpace(l.text) == "" || l.busy {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), aiListTimeout)
	l.items, l.err, l.busy, l.cancel, l.tokens, l.stage = nil, "", true, cancel, 0, "AI 在想"
	gen := l.gen
	request, top := a.askRequest(l.text)
	go func() {
		defer cancel()
		songs, tokens, err := askSongs(ctx, client, request, top, func(doing string) {
			a.post(func() {
				if l.gen == gen {
					l.stage = doing
				}
			})
		})
		if ctx.Err() != nil {
			return
		}
		if err == nil && len(songs) == 0 {
			err = errors.New("AI 没挑出歌，换个说法试试")
		}
		if err != nil {
			a.post(func() {
				if l.gen == gen {
					l.err, l.busy = err.Error(), false
				}
			})
			return
		}
		var matching sync.WaitGroup
		a.addAIListSongs(ctx, gen, songs, tokens, &matching)
		matching.Wait()
		a.post(func() {
			if l.gen == gen {
				l.busy, l.stage = false, ""
			}
		})
	}()
}

// aiRoamPrefix names the radio of an AI's list: AI 漫游 (#418).
const aiRoamPrefix = "ai:"

// aiRoamHour is how long AI 漫游 goes on asking for more: past it, it stops,
// not to spend the listener's tokens while no one listens.
const aiRoamHour = time.Hour

// roamAI plays the list and goes on with more like it, asked for as it
// nears its end.
func (a *app) roamAI() {
	l := &a.ai.list
	tracks := l.tracks()
	if len(tracks) == 0 {
		return
	}
	name := aiRoamPrefix + l.text
	a.ai.roam = aiRoam{text: l.text, since: time.Now()}
	a.pl.PlayRadio(name, tracks, a.radioFeed(name))
	a.toast = "AI 漫游：快放完时会再要一批"
	l.open = false
	a.redraw()
}

// aiRoam is AI 漫游 under way.
type aiRoam struct {
	text    string
	since   time.Time
	batches int
	tokens  int
}

// aiRoamFetch asks the AI for more for the radio: unlike what it played,
// and more like what was kept on than what was skipped.
func (a *app) aiRoamFetch(name string, got func([]netease.Track)) {
	r := &a.ai.roam
	if text := strings.TrimPrefix(name, aiRoamPrefix); r.text != text {
		*r = aiRoam{text: text, since: time.Now()} // played on from a session before
	}
	client := a.aiClient()
	if client == nil || time.Since(r.since) > aiRoamHour {
		if client != nil {
			a.toast = "AI 漫游放了一小时，先停下了；想接着放，再点一次「一直放下去」"
		}
		got(nil)
		return
	}
	var played []string
	for _, t := range a.pl.Queue() {
		played = append(played, t.Name+" - "+t.ArtistNames())
	}
	played = played[max(0, len(played)-40):]
	text := r.text + "\n\n已经放过这些，不要重复：\n" + strings.Join(played, "\n") + "\n\n再挑 8 首接着放，风格保持一致。"
	if liked := a.roamLiked(); len(liked) > 0 {
		text += "\n用户点了红心的：" + strings.Join(liked, "、") + "，可以多来点类似的。"
	}
	request, top := a.askRequest(text)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), aiListTimeout)
		defer cancel()
		songs, tokens, err := askSongs(ctx, client, request, top, func(string) {})
		var tracks []netease.Track
		seen := map[int64]bool{}
		for _, t := range a.pl.Queue() {
			seen[t.ID] = true
		}
		for _, q := range songs {
			if m, err := songmatch.Find(ctx, q, aiListSearch, aiListDetails); err == nil && m.Track != nil && !seen[m.Track.ID] && m.Track.Playable() {
				seen[m.Track.ID] = true
				tracks = append(tracks, *m.Track)
			}
		}
		a.post(func() {
			r.batches++
			r.tokens += tokens
			if err != nil {
				a.toast = "AI 漫游没要到下一批：" + err.Error()
			}
			got(tracks)
		})
	}()
}

// roamLiked are the songs of the radio the listener liked.
func (a *app) roamLiked() []string {
	var out []string
	for _, t := range a.pl.Queue() {
		if a.isLiked(&t) {
			out = append(out, t.Name)
		}
	}
	return out
}
