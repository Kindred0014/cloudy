package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"netease-music-mygo/internal/ai"
	"netease-music-mygo/internal/netease"
	"netease-music-mygo/internal/songmatch"
)

// The AI's song lists (#417, #418): songs it found in what the listener
// pasted, or chose for what they asked, each matched to NetEase's, in a
// panel to look over, change what it is unsure of, and play or keep.

// aiListKind is where a list comes from.
type aiListKind int

const (
	aiListPaste aiListKind = iota // songs in text the listener pasted
	aiListAsk                     // songs for what the listener asked
)

// aiListItem is a song the AI named, and what NetEase has of it.
type aiListItem struct {
	q       songmatch.Query
	m       songmatch.Match
	matched bool
	pick    int  // of m.Candidates, the one chosen
	sure    bool // the listener chose it
	gone    bool
}

// track is the song chosen for the item, or nil.
func (it *aiListItem) track() *netease.Track {
	if !it.matched || it.gone || it.pick >= len(it.m.Candidates) {
		return nil
	}
	return &it.m.Candidates[it.pick]
}

// aiList is the panel of a list.
type aiList struct {
	open bool
	kind aiListKind
	text string // what was pasted, or asked
	// pictures are screenshots to send as they are, where the system reads
	// no text in them.
	pictures [][]byte
	shots    bool // the text is read from screenshots
	busy     bool
	stage    string // what it is doing, said
	err      string
	items    []aiListItem
	cancel   context.CancelFunc
	gen      int
	tokens   int
}

// aiListSearch and aiListDetails are NetEase's, but for the tests'.
var (
	aiListSearch  songmatch.Search  = netease.Search
	aiListDetails songmatch.Details = netease.SongDetails
)

// openAIList opens the panel on text, to find the songs in it, or, for
// aiListAsk, ready to ask.
func (a *app) openAIList(kind aiListKind, text string) {
	l := &a.ai.list
	l.stop()
	*l = aiList{open: true, kind: kind, text: text, gen: l.gen + 1}
	a.redraw()
}

// stop cancels what the list is doing.
func (l *aiList) stop() {
	if l.cancel != nil {
		l.cancel()
		l.cancel = nil
	}
	l.busy = false
}

// aiListTracks are the songs the list holds, in order.
func (l *aiList) tracks() []netease.Track {
	var out []netease.Track
	for i := range l.items {
		if t := l.items[i].track(); t != nil {
			out = append(out, *t)
		}
	}
	return out
}

// looksLikeList reports whether text, typed or pasted into the search
// field, is a list of songs rather than a search: several lines, or
// several names apart.
func looksLikeList(text string) bool {
	lines := 0
	for _, l := range strings.Split(text, "\n") {
		if strings.TrimSpace(l) != "" {
			lines++
		}
	}
	return lines >= 3 || strings.Count(text, "、")+strings.Count(text, "，")+strings.Count(text, ",") >= 3
}

// aiPasteChunk is how many lines go to the AI at once: a long list goes
// in parts, each found as soon as it comes.
const aiPasteChunk = 60

// pasteChunks parts text into chunks of lines.
func pasteChunks(text string) []string {
	var chunks []string
	var lines []string
	for _, l := range strings.Split(text, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			lines = append(lines, l)
		}
		if len(lines) == aiPasteChunk {
			chunks, lines = append(chunks, strings.Join(lines, "\n")), nil
		}
	}
	if len(lines) > 0 {
		chunks = append(chunks, strings.Join(lines, "\n"))
	}
	return chunks
}

// aiPastePrompt asks for the songs in some text.
func aiPastePrompt(text string) ai.Request {
	return ai.Request{
		System: "你是歌单整理助手。用户会粘贴一段文字（歌单截图识别出的文字、聊天记录、笔记、别的平台导出的列表等），" +
			"找出里面提到的每一首歌，按出现的顺序列出歌名和歌手。去掉序号、时长、表情、广告等杂项；" +
			"没写歌手就留空，不要猜；同一首歌只列一次；不是歌的内容不要列。" +
			`只输出 JSON，格式：{"songs":[{"title":"歌名","artist":"歌手"}]}`,
		Messages: []ai.Message{{Role: ai.User, Text: text}},
	}
}

// parseSongs reads the songs an answer lists.
func parseSongs(text string) ([]songmatch.Query, error) {
	var got struct {
		Songs []struct {
			Title  string `json:"title"`
			Artist string `json:"artist"`
		} `json:"songs"`
	}
	if err := ai.ParseJSON(text, &got); err != nil {
		return nil, errors.New("AI 的回答读不懂")
	}
	var out []songmatch.Query
	for _, s := range got.Songs {
		if t := strings.TrimSpace(s.Title); t != "" {
			out = append(out, songmatch.Query{Title: t, Artist: strings.TrimSpace(s.Artist)})
		}
	}
	return out, nil
}

// findPasted asks the AI for the songs in what was pasted, part by part,
// and matches each as it comes.
func (a *app) findPasted() {
	l := &a.ai.list
	client := a.aiClient()
	chunks := pasteChunks(l.text)
	if len(l.pictures) > 0 {
		chunks = []string{""}
	}
	if client == nil || len(chunks) == 0 || l.busy {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), aiListTimeout)
	l.items, l.err, l.busy, l.cancel, l.tokens = nil, "", true, cancel, 0
	gen := l.gen
	go func() {
		defer cancel()
		var matching sync.WaitGroup
		for i, chunk := range chunks {
			a.post(func() {
				if l.gen == gen {
					l.stage = "正在整理文字"
					if len(chunks) > 1 {
						l.stage += fmt.Sprintf("（%d/%d）", i+1, len(chunks))
					}
				}
			})
			request := aiPastePrompt(chunk)
			if len(l.pictures) > 0 {
				request.Messages[0] = ai.Message{Role: ai.User, Text: "这些是歌单截图。", Images: l.pictures}
			}
			resp, err := client.Stream(ctx, request, nil)
			var songs []songmatch.Query
			if err == nil {
				songs, err = parseSongs(resp.Text)
			} else if ctx.Err() == nil {
				err = errors.New(aiErrorText(err))
			}
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				a.post(func() {
					if l.gen == gen {
						l.err = err.Error()
					}
				})
				break
			}
			a.addAIListSongs(ctx, gen, songs, usageOf(resp), &matching)
		}
		matching.Wait()
		a.post(func() {
			if l.gen == gen {
				l.busy, l.stage = false, ""
			}
		})
	}()
}

// usageOf is how many tokens an answer took, where told.
func usageOf(r ai.Response) int {
	if r.Usage == nil {
		return 0
	}
	if r.Usage.TotalTokens > 0 {
		return r.Usage.TotalTokens
	}
	return r.Usage.InputTokens + r.Usage.OutputTokens
}

// aiMatchSlots is how many songs are looked up on NetEase at once.
const aiMatchSlots = 4

// addAIListSongs puts songs in the list and matches each on NetEase, four
// at a time, filling it in as it comes.
func (a *app) addAIListSongs(ctx context.Context, gen int, songs []songmatch.Query, tokens int, matching *sync.WaitGroup) {
	l := &a.ai.list
	start := make(chan int, 1)
	a.post(func() {
		if l.gen != gen {
			start <- -1
			return
		}
		l.tokens += tokens
		l.stage = "正在网易云对照"
		at := len(l.items)
		for _, q := range songs {
			l.items = append(l.items, aiListItem{q: q})
		}
		start <- at
	})
	at := <-start
	if at < 0 {
		return
	}
	slots := make(chan struct{}, aiMatchSlots)
	for i, q := range songs {
		matching.Add(1)
		go func() {
			defer matching.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			m, err := songmatch.Find(ctx, q, aiListSearch, aiListDetails)
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				m = songmatch.Match{Query: q}
			}
			a.post(func() {
				if l.gen == gen && at+i < len(l.items) {
					it := &l.items[at+i]
					it.m, it.matched = m, true
				}
			})
		}()
	}
}

// aiListView is the panel.
func (a *app) aiListView(c *ui.Context) {
	l := &a.ai.list
	p := a.pal
	if !l.open && l.busy {
		l.stop()
	}
	a.dialog(c, "ai-list", 0.35, &l.open, func(panel ui.Element) {
		a.dialogPane(panel, 26, false)
		ink := a.inkOn(false)
		panel.Width(560).TextColor(ink.text)
		vendor := a.aiVendorName()
		title, sub := "从文字导入歌单", "AI 找出文字里的歌，再到网易云逐首对上"
		if l.shots {
			title, sub = "从截图导入歌单", "截图里的字在这台电脑上认出来，AI 找出里面的歌，再到网易云逐首对上"
		}
		if l.kind == aiListAsk {
			title, sub = "问 AI 要歌", "说说想听什么，AI 去网易云搜来给你"
		}
		dialogHeader(c, ink, title, sub, func() { l.open = false })
		started := l.busy || len(l.items) > 0 || l.err != ""
		ui.Column(c).Padding(0, 28).Gap(10).Children(func() {
			if !started {
				ui.TextArea(c.Key("text"), &l.text).Placeholder("每行一首，或者直接粘贴一段文字").Label("要导入的文字").Height(200).FontSize(13.5)
				return
			}
			a.aiListRows(c, ink)
		})
		dialogFooter(c, func() {
			note := "会发给" + vendor + "：你粘贴的文字（截图在本机识别，只发文字）"
			if l.kind == aiListAsk {
				note = "会发给" + vendor + "：你这句话"
				if a.settings.AITopArtists && a.profile != nil {
					note += "和你常听的 20 位歌手名"
				}
			}
			if len(l.pictures) > 0 {
				note = "这台电脑认不了字，发给" + vendor + "的是截图本身"
			}
			switch {
			case l.err != "":
				note = l.err
			case l.busy:
				note = l.stage
				if n := len(l.items); n > 0 {
					note += fmt.Sprintf(" · 已找到 %d 首", n)
				}
			case started:
				note = a.aiListSummary()
			}
			color := ink.muted
			if l.err != "" {
				color = p.accent
			}
			ui.Text(c, note).FontSize(12).TextColor(color).Grow(1).Shrink(1).MinWidth(0).MaxLines(2).LineHeight(1.35)
			if !started {
				if l.kind == aiListAsk {
					if primaryButton(c.Key("go"), "开始", nil, p, strings.TrimSpace(l.text) == "").Clicked() {
						a.askAI()
					}
					return
				}
				if settingButton(c.Key("shots"), ink, "选择截图…", nil, false, false).Clicked() {
					a.pickShots()
				}
				if primaryButton(c.Key("go"), "开始整理", nil, p, strings.TrimSpace(l.text) == "").Clicked() {
					a.findPasted()
				}
				return
			}
			if l.busy {
				if settingButton(c.Key("stop"), ink, "停止", nil, false, false).Clicked() {
					l.stop()
					l.stage = ""
				}
			}
			tracks := l.tracks()
			if settingButton(c.Key("play"), ink, "播放", iconPlay, len(tracks) == 0, false).Clicked() {
				a.playList(tracks, false)
			}
			// AI 漫游: on from these, more asked for as they end (#418).
			if l.kind == aiListAsk && settingButton(c.Key("roam"), ink, "一直放下去", nil, len(tracks) == 0 || l.busy, false).Tooltip("快放完时再问 AI 要一批，放满一小时自动停下").Clicked() {
				a.roamAI()
			}
			if b := primaryButton(c.Key("keep"), "加入歌单…", nil, p, len(tracks) == 0); b.Clicked() {
				a.addAllMenu(b, false, tracks)
			}
		})
	})
}

// aiListSummary says how the list came out.
func (a *app) aiListSummary() string {
	var n, unsure, missing int
	for i := range a.ai.list.items {
		it := &a.ai.list.items[i]
		switch {
		case it.gone:
		case !it.matched || it.m.Track == nil:
			missing++
		default:
			n++
			if it.m.Confidence != songmatch.Sure && !it.sure {
				unsure++
			}
		}
	}
	s := fmt.Sprintf("对上 %d 首", n)
	if unsure > 0 {
		s += fmt.Sprintf("，%d 首拿不准", unsure)
	}
	if missing > 0 {
		s += fmt.Sprintf("，%d 首没找到", missing)
	}
	if t := a.ai.list.tokens; t > 0 {
		s += fmt.Sprintf(" · 用了 %d tokens", t)
	}
	return s
}

// aiListRows are the songs, each as the AI named it and what NetEase has.
func (a *app) aiListRows(c *ui.Context, ink paneInk) {
	l := &a.ai.list
	p := a.pal
	ui.Scroll(c.Key("rows")).MaxHeight(380).Gap(2).Children(func() {
		if len(l.items) == 0 && l.busy {
			ui.Text(c, map[bool]string{false: "AI 正在读你粘贴的文字…", true: "AI 正在挑歌…"}[l.kind == aiListAsk]).FontSize(13).TextColor(ink.muted).Padding(12, 4)
		}
		for i := range l.items {
			it := &l.items[i]
			if it.gone {
				continue
			}
			row := ui.Row(c.Key(fmt.Sprint("song", i))).Height(48).Padding(0, 4, 0, 8).Gap(10).Radius(14).AlignItems(ui.Center)
			if row.Hovered() {
				row.Background(row.AnimateColor("bg", p.hover, motionHover))
			} else {
				row.Background(row.AnimateColor("bg", ui.Transparent, motionHover))
			}
			row.Children(func() {
				name, sub, faint := it.q.Title, it.q.Artist, true
				if t := it.track(); t != nil {
					name, sub, faint = t.Name, t.ArtistNames(), false
				}
				ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(2).Children(func() {
					tx := ui.Text(c, name).FontSize(13.5).SingleLine()
					if faint {
						tx.TextColor(ink.muted)
					}
					if sub != "" {
						ui.Text(c, sub).FontSize(11.5).TextColor(ink.muted).SingleLine()
					}
				})
				// Its state in a column of its own width, the rows not to
				// shift as they are matched.
				ui.Row(c).Width(84).Justify(ui.End).AlignItems(ui.Center).Children(func() { a.aiListState(c, ink, it) })
				if iconButton(c.Key("remove"), iconX, 13, ink.muted, "从列表里去掉").Size(26, 26).Clicked() {
					it.gone = true
				}
			})
		}
	})
}

// aiListState is what the row says of its match, and the menu changing it:
// 对照中, 拿不准 ⌄ or the choice of others, 没找到.
func (a *app) aiListState(c *ui.Context, ink paneInk, it *aiListItem) {
	p := a.pal
	switch {
	case !it.matched:
		ui.Text(c, "对照中…").FontSize(12).TextColor(ink.faint)
		return
	case len(it.m.Candidates) == 0:
		ui.Text(c, "没找到").FontSize(12).TextColor(ink.faint)
		return
	}
	label, color := "换一首", ink.muted
	if it.m.Confidence != songmatch.Sure && !it.sure {
		label, color = "拿不准", p.accent
	}
	if len(it.m.Candidates) < 2 && color == ink.muted {
		return
	}
	b := settingAction(c.Key("pick"), ink, color, label, nil, false, false).Height(28).Tooltip("换成别的搜索结果")
	if b.Clicked() {
		var acts []menuAction
		for j := range it.m.Candidates {
			t := &it.m.Candidates[j]
			acts = append(acts, menuAction{label: t.Name + " - " + t.ArtistNames(), title: t.Name, note: t.ArtistNames(),
				checked: j == it.pick, do: func() { it.pick, it.sure = j, true }})
		}
		a.menuBelow(b, false, [][]menuAction{acts}, nil)
	}
}

// aiListTimeout bounds a list: past it, what is still asked is given up.
const aiListTimeout = 5 * time.Minute

// pastedList is the list of songs the search field holds, for the AI to
// read, or "" for a search: pasted, its lines run together in the field,
// so they are taken from the clipboard as they were.
func (a *app) pastedList(q string) string {
	if !a.aiReady() || q == "" {
		return ""
	}
	pc := &a.ai.pasted
	if pc.q != q {
		pc.q, pc.text = q, ""
		clip := mygo.Clipboard.ReadText()
		switch {
		case looksLikeList(clip) && strings.Join(strings.Fields(clip), "") == strings.Join(strings.Fields(q), ""):
			pc.text = clip
		case looksLikeList(q):
			pc.text = q
		}
	}
	return pc.text
}

// newPlaylistMenu is what the sidebar's + offers: a new playlist, or, with
// an AI, one made of a list of songs in text.
func (a *app) newPlaylistMenu(b ui.Element) {
	if !a.aiReady() {
		a.newPlaylist(nil)
		return
	}
	a.menuBelow(b, false, [][]menuAction{{
		{label: "新建歌单…", icon: iconPlus, do: func() { a.newPlaylist(nil) }},
		{label: "从文字导入…", icon: iconAI, do: func() {
			a.growFrom("ai-list", b, 13)
			a.openAIList(aiListPaste, "")
		}},
	}}, nil)
}
