package app

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"netease-music-mygo/internal/netease"
)

// Switching tabs inside the list header must not reset trackList mid-build
// and panic when changing from 最近一周 to 所有时间.
func TestListenRankSwitchTabDoesNotPanic(t *testing.T) {
	a := newTestApp()
	a.profile = &netease.Profile{UserID: 42, Nickname: "test"}
	a.route = route{page: pageListenRank}
	a.listenRank = listenRankState{
		tab: listenRankWeek,
		week: listenRankBucket{
			loaded: true,
			tracks: []netease.Track{
				{ID: 1, Name: "Week One", Duration: 180000},
				{ID: 2, Name: "Week Two", Duration: 200000},
			},
			plays: map[int64]int{1: 10, 2: 5},
		},
		all: listenRankBucket{
			loaded: true,
			tracks: []netease.Track{
				{ID: 3, Name: "All Song", Duration: 190000},
			},
			plays: map[int64]int{3: 3},
		},
	}

	tester := ui.NewTester(a.view, 1200, 800)
	tester.Frame()
	tester.Click("所有时间")
	tester.Frame()
	if a.listenRank.tab != listenRankAll {
		t.Fatalf("tab = %d, want %d", a.listenRank.tab, listenRankAll)
	}
}
