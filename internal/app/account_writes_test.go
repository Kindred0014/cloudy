package app

import (
	"slices"
	"testing"
	"time"

	"netease-music-mygo/internal/netease"
)

// The debounce keeps the account that clicked the heart.
func TestSingleLikeKeepsQueuedAccount(t *testing.T) {
	a := newTestApp()
	a.profile = &netease.Profile{UserID: 1}
	first, next := new(netease.AccountWrites), new(netease.AccountWrites)
	a.accountWrites = first
	oldLike := likeSong
	defer func() { likeSong = oldLike }()
	calls := make(chan *netease.AccountWrites, 1)
	likeSong = func(account *netease.AccountWrites, _ int64, _ bool) error {
		calls <- account
		return nil
	}
	a.toggleLike(&netease.Track{ID: 8})
	a.accountWrites = next
	flushTestLike(a, 8)
	if got := wait(t, calls, "queued heart"); got != first {
		t.Fatal("the queued heart did not keep its account")
	}
}

// What is left of a batch of hearts is not sent as another account (#120).
func TestBatchLikesEndWithLogin(t *testing.T) {
	for _, pause := range []time.Duration{0, 50 * time.Millisecond} {
		a := newTestApp()
		a.profile = &netease.Profile{UserID: 1}
		a.liked = map[int64]bool{}
		oldPause, oldLike := batchLikePause, likeSong
		started, gate := make(chan int64, 9), make(chan bool)
		batchLikePause = pause
		likeSong = func(_ *netease.AccountWrites, id int64, _ bool) error { started <- id; <-gate; return nil }
		a.likeAll([]netease.Track{{ID: 1}, {ID: 2}, {ID: 3}})
		<-started
		a.nextLogin()
		gate <- true
		select {
		case id := <-started:
			t.Errorf("pause %v: song %d went to the next account", pause, id)
			gate <- true
		case <-time.After(300 * time.Millisecond):
		}
		batchLikePause, likeSong = oldPause, oldLike
	}
}

// A batch keeps the queued account for every heart until the login ends.
func TestBatchLikesSendAll(t *testing.T) {
	a := newTestApp()
	a.profile = &netease.Profile{UserID: 1}
	a.liked = map[int64]bool{}
	account := new(netease.AccountWrites)
	a.accountWrites = account
	oldPause, oldLike := batchLikePause, likeSong
	defer func() { batchLikePause, likeSong = oldPause, oldLike }()
	started := make(chan int64, 9)
	next := make(chan struct{}, 1)
	defer close(next)
	batchLikePause = 0
	likeSong = func(got *netease.AccountWrites, id int64, _ bool) error {
		if got != account {
			t.Errorf("song %d used another account", id)
		}
		started <- id
		if id == 1 {
			<-next
		}
		return nil
	}
	a.likeAll([]netease.Track{{ID: 1}, {ID: 2}, {ID: 3}})
	for want := int64(1); want <= 3; want++ {
		select {
		case id := <-started:
			if id != want {
				t.Fatalf("sent %d, not %d", id, want)
			}
			if id == 1 {
				a.accountWrites = new(netease.AccountWrites)
				next <- struct{}{}
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("song %d was not sent", want)
		}
	}
}

// A playlist made as the account changes is not shown to the next, nor are
// songs added to it as that account.
func TestPlaylistCreatedForEarlierLogin(t *testing.T) {
	a := newTestApp()
	a.profile = &netease.Profile{UserID: 1}
	old := addToPlaylist
	defer func() { addToPlaylist = old }()
	type addition struct {
		account *netease.AccountWrites
		pid     int64
	}
	added := make(chan addition, 1)
	addToPlaylist = func(account *netease.AccountWrites, pid int64, _ ...int64) error {
		added <- addition{account, pid}
		return nil
	}
	a.naming.open, a.naming.busy = true, true
	gen := a.accountGen
	a.nextLogin()
	if a.naming.open || a.naming.busy {
		t.Fatal("switching accounts left the earlier playlist dialog open")
	}
	a.naming = nameDialog{open: true, busy: true, name: "new account"}
	a.playlistCreated(gen, &netease.Playlist{ID: 9}, nil, &netease.Track{ID: 1}, nil)
	if len(a.mine) != 0 || a.playlists[9] != nil {
		t.Fatal("the next account has the earlier one's playlist")
	}
	if !a.naming.open || !a.naming.busy || a.naming.name != "new account" {
		t.Fatal("the earlier request changed the next account's playlist dialog")
	}
	select {
	case <-added:
		t.Fatal("a song was added as the next account")
	case <-time.After(100 * time.Millisecond):
	}

	account := new(netease.AccountWrites)
	a.accountWrites = account
	a.playlistCreated(a.accountGen, &netease.Playlist{ID: 9}, nil, &netease.Track{ID: 1}, nil)
	select {
	case got := <-added:
		if got != (addition{account, 9}) || len(a.mine) != 1 || a.route.id != 9 {
			t.Fatalf("addition %+v, mine %d, route %+v", got, len(a.mine), a.route)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the song was not added to the playlist made for it")
	}
}

// Bulk add sends all eligible songs in the account that requested the add.
func TestPlaylistBulkAddUsesQueuedAccount(t *testing.T) {
	a := editTestApp()
	want := new(netease.AccountWrites)
	a.accountWrites = want
	old := addToPlaylist
	defer func() { addToPlaylist = old }()
	done := make(chan struct{}, 1)
	addToPlaylist = func(account *netease.AccountWrites, pid int64, ids ...int64) error {
		if account != want || pid != 10 || !slices.Equal(ids, []int64{3, 4}) {
			t.Error("bulk add lost the queued account or its selection")
		}
		done <- struct{}{}
		return nil
	}
	a.addAllTo(10, []netease.Track{{ID: 3}, {ID: 4}, {ID: 3}, {ID: 5, ProgramID: 1}})
	a.accountWrites = new(netease.AccountWrites)
	wait(t, done, "bulk playlist add")
}
