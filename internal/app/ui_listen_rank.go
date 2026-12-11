package app

import (
	"fmt"

	"github.com/egoist/mygo/ui"

	"netease-music-mygo/internal/netease"
)

const (
	listenRankWeek = 0
	listenRankAll  = 1
)

// listenRankBucket holds one tab's ranking fetched from NetEase, in memory
// only for the current visit.
type listenRankBucket struct {
	tracks  []netease.Track
	plays   map[int64]int
	loading bool
	loaded  bool
	err     string
	gen     int
}

// listenRankState is the in-memory state of the 听歌排行 page.
type listenRankState struct {
	tab         int // listenRankWeek (default) or listenRankAll
	scrolledTab int
	all         listenRankBucket
	week        listenRankBucket
}

func (a *app) listenRankBucket(tab int) *listenRankBucket {
	if tab == listenRankWeek {
		return &a.listenRank.week
	}
	return &a.listenRank.all
}

func (a *app) trackPlays(id int64) int {
	if a.route.page != pageListenRank {
		return 0
	}
	return a.listenRankBucket(a.listenRank.tab).plays[id]
}

// openListenRank clears previous results on page entry and requests the
// active tab from NetEase.
func (a *app) openListenRank() {
	allGen := a.listenRank.all.gen + 1
	weekGen := a.listenRank.week.gen + 1
	a.listenRank.scrolledTab = a.listenRank.tab
	a.listenRank.all = listenRankBucket{gen: allGen}
	a.listenRank.week = listenRankBucket{gen: weekGen}
	a.loadListenRank(a.listenRank.tab)
}

// ensureListenRank loads tab if it has not been fetched yet during this visit.
func (a *app) ensureListenRank(tab int) {
	b := a.listenRankBucket(tab)
	if b.loaded || b.loading || b.err != "" {
		return
	}
	a.loadListenRank(tab)
}

func (a *app) loadListenRank(tab int) {
	if a.profile == nil {
		return
	}
	b := a.listenRankBucket(tab)
	if b.loading {
		return
	}
	b.loading = true
	b.err = ""
	b.gen++
	gen := b.gen
	uid, accountGen := a.profile.UserID, a.accountGen
	go func() {
		var (
			rows []netease.Ranked
			err  error
		)
		if tab == listenRankWeek {
			rows, err = netease.WeekRanking(uid)
		} else {
			rows, err = netease.AllRanking(uid)
		}
		a.post(func() {
			if accountGen != a.accountGen {
				return
			}
			b := a.listenRankBucket(tab)
			if gen != b.gen {
				return
			}
			b.loading = false
			if err != nil {
				b.err = "听歌排行加载失败"
				return
			}
			tracks := make([]netease.Track, len(rows))
			plays := make(map[int64]int, len(rows))
			for i, r := range rows {
				tracks[i] = r.Track
				if r.Plays > 0 {
					plays[r.Track.ID] = r.Plays
				}
			}
			b.tracks = tracks
			b.plays = plays
			b.loaded = true
			b.err = ""
		})
	}()
}

// listenRankPage shows NetEase's 听歌排行: 所有时间 and 最近一周.
func (a *app) listenRankPage(c *ui.Context) {
	if a.profile == nil {
		a.centered(c, "登录后才能查看听歌排行", nil)
		return
	}
	if a.listenRank.scrolledTab != a.listenRank.tab {
		a.trackList = ui.ListState{}
		a.listenRank.scrolledTab = a.listenRank.tab
	}
	tab := a.listenRank.tab
	b := a.listenRankBucket(tab)
	header := func(c *ui.Context) {
		p := a.pal
		sub := "所有时间"
		if tab == listenRankWeek {
			sub = "最近一周"
		}
		if len(b.tracks) > 0 {
			sub = fmt.Sprintf("%s · %d 首", sub, len(b.tracks))
		}
		ui.Row(c.Key("head")).Gap(20).AlignItems(ui.End).Justify(ui.SpaceBetween).Margin(0, 0, 18, 0).Children(func() {
			ui.Column(c).Gap(4).Shrink(1).MinWidth(0).Children(func() {
				ui.Text(c, sub).FontSize(12).FontWeight(600).TextColor(p.muted).LetterSpacing(0.4).MaxLines(1)
				ui.Text(c, "听歌排行").FontSize(30).FontWeight(700).LetterSpacing(-0.6).MaxLines(1)
			})
			picked := a.listenRank.tab
			if a.segmented(c.Key("tabs"), &picked, "最近一周", "所有时间") && picked != a.listenRank.tab {
				a.listenRank.tab = picked
				a.ensureListenRank(picked)
			}
		})
		if len(b.tracks) > 0 {
			ui.Row(c).Gap(10).Margin(0, 0, 18, 0).Children(func() {
				if pillButton(c.Key("play"), iconPlay, "播放全部", p.accent, p.onAccent).Clicked() {
					a.playList(b.tracks, false)
				}
				if pillButton(c.Key("shuffle"), iconShuffle, "随机播放", p.hover.Over(p.bg), p.text).Clicked() {
					a.playList(b.tracks, true)
				}
			})
		}
	}
	if b.loading && len(b.tracks) == 0 {
		a.trackSkeleton(c, a.pageShimmer(c), true, header)
		return
	}
	if b.err != "" && len(b.tracks) == 0 {
		a.listenRankEmpty(c, header, b.err, func() { a.loadListenRank(tab) })
		return
	}
	if len(b.tracks) == 0 {
		msg := "还没有听歌排行记录"
		if tab == listenRankWeek {
			msg = "最近一周还没有听歌记录"
		}
		a.listenRankEmpty(c, header, msg, nil)
		return
	}
	a.trackRows(c, b.tracks, true, header)
}

func (a *app) listenRankEmpty(c *ui.Context, header func(*ui.Context), msg string, retry func()) {
	top, _ := a.insets(c)
	ui.Column(c).Grow(1).Children(func() {
		ui.Column(c).Padding(top+pageGap, pagePad-12, 0, pagePad-12).Children(func() {
			header(c)
		})
		a.centered(c, msg, retry)
	})
}
