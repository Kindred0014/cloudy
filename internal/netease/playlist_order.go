package netease

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strconv"
	"sync"
	"time"
)

// Moving songs within the listener's own playlists. NetEase takes a whole
// new order, so it is made from the order it has at that moment, never from
// the songs the app lists, which may be fewer; and what it kept is read
// back.

// playlistEdits lets one edit of the playlists' songs happen at a time: a
// song added, or liked, while an order is on its way would be missing from
// it.
var playlistEdits sync.Mutex

// ErrPlaylistOrder is what moving songs gives when the playlist did not come
// to be in that order.
var ErrPlaylistOrder = errors.New("netease: the playlist is not in the order asked for")

// ErrPlaylistOrderConflict means the playlist's songs changed during a move.
var ErrPlaylistOrderConflict = errors.New("netease: playlist membership changed while ordering")

// The places songs may move to, besides before a song: AtTop and AtEnd.
const (
	AtEnd int64 = 0
	AtTop int64 = -1
)

// These ask NetEase; tests replace them.
var (
	askTrackIDs = trackIDs
	sendOrder   = func(pid int64, ids []int64) error {
		var res struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		}
		b, _ := json.Marshal(ids)
		data := map[string]any{"op": "update", "pid": strconv.FormatInt(pid, 10), "trackIds": string(b)}
		if err := eapiPost("/api/playlist/manipulate/tracks", data, &res); err != nil {
			return err
		}
		if res.Code != 200 {
			return fmt.Errorf("netease: order playlist songs: code %d %s", res.Code, res.Message)
		}
		return nil
	}
	// orderWait is how long NetEase has to show an order, between looks.
	orderWait = 700 * time.Millisecond
)

// trackIDs is the IDs of all songs of playlist pid, as NetEase has them now.
func trackIDs(pid int64) ([]int64, error) {
	var res struct {
		Code     int      `json:"code"`
		Playlist Playlist `json:"playlist"`
	}
	// The time keeps an answer from before from being given again.
	q := url.Values{"id": {strconv.FormatInt(pid, 10)}, "n": {"0"}, "t": {strconv.FormatInt(time.Now().UnixMilli(), 10)}}
	if err := get("/api/v6/playlist/detail", q, &res); err != nil {
		return nil, err
	}
	p := &res.Playlist
	if p.ID != pid || len(p.TrackIDs) != p.TrackCount {
		return nil, fmt.Errorf("netease: playlist %d came with %d of %d songs", p.ID, len(p.TrackIDs), p.TrackCount)
	}
	ids := make([]int64, len(p.TrackIDs))
	for i, t := range p.TrackIDs {
		ids[i] = t.ID
	}
	return ids, nil
}

// MovePlaylistSongs moves songs of the listener's playlist pid, in their
// order, to before the song before, or to AtTop or AtEnd. It returns the
// order the playlist has then, or a conflict if its membership changed.
func MovePlaylistSongs(pid int64, songs []int64, before int64) ([]int64, error) {
	playlistEdits.Lock()
	defer playlistEdits.Unlock()
	had, err := askTrackIDs(pid)
	if err != nil {
		return nil, err
	}
	members := make(map[int64]int, len(had))
	for _, id := range had {
		members[id]++
	}
	for _, id := range songs {
		if members[id] == 0 {
			return nil, ErrPlaylistOrderConflict
		}
	}
	want, ok := MoveIDs(had, songs, before)
	if !ok {
		return nil, ErrPlaylistOrderConflict
	}
	if slices.Equal(want, had) {
		return had, nil
	}
	sendErr := sendOrder(pid, want)
	if sendErr != nil {
		var timeout net.Error
		if !errors.As(sendErr, &timeout) || !timeout.Timeout() {
			return nil, sendErr
		}
	}
	// A timed-out write may have reached NetEase. Only read it back.
	for read := range 4 {
		if read > 0 {
			time.Sleep(orderWait)
		}
		var got []int64
		got, err = askTrackIDs(pid)
		if err != nil {
			continue
		}
		if slices.Equal(got, want) {
			return got, nil
		}
		if !samePlaylistMembers(got, members, len(had)) {
			return nil, ErrPlaylistOrderConflict
		}
	}
	if sendErr != nil {
		return nil, sendErr
	}
	if err != nil {
		return nil, err
	}
	return nil, ErrPlaylistOrder
}

// MoveIDs is ids with those of moving taken out and put, in the order of
// moving, before the one before, or at AtTop or AtEnd. False when before is
// not in it.
func MoveIDs(ids, moving []int64, before int64) ([]int64, bool) {
	in := make(map[int64]bool, len(ids))
	for _, id := range ids {
		in[id] = true
	}
	move := make(map[int64]bool, len(moving))
	var put []int64
	for _, id := range moving {
		if in[id] && !move[id] {
			move[id] = true
			put = append(put, id)
		}
	}
	rest := slices.DeleteFunc(slices.Clone(ids), func(id int64) bool { return move[id] })
	at := len(rest)
	switch before {
	case AtEnd:
	case AtTop:
		at = 0
	default:
		if at = slices.Index(rest, before); at < 0 {
			return nil, false
		}
	}
	return slices.Insert(rest, at, put...), true
}

// samePlaylistMembers compares the songs of two orders, including any repetitions.
func samePlaylistMembers(ids []int64, members map[int64]int, size int) bool {
	if len(ids) != size {
		return false
	}
	seen := make(map[int64]int, len(ids))
	for _, id := range ids {
		seen[id]++
		if seen[id] > members[id] {
			return false
		}
	}
	return true
}
