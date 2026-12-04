package netease

import (
	"context"
	"errors"
	"slices"
	"testing"
)

func TestMoveIDs(t *testing.T) {
	ids := []int64{1, 2, 3, 4, 5}
	for _, c := range []struct {
		moving []int64
		before int64
		want   []int64
	}{
		{[]int64{4}, 2, []int64{1, 4, 2, 3, 5}},
		{[]int64{1}, 4, []int64{2, 3, 1, 4, 5}},
		{[]int64{2, 4}, AtTop, []int64{2, 4, 1, 3, 5}},
		{[]int64{2, 4}, AtEnd, []int64{1, 3, 5, 2, 4}},
		{[]int64{2, 9, 2}, AtEnd, []int64{1, 3, 4, 5, 2}},
	} {
		got, ok := MoveIDs(ids, c.moving, c.before)
		if !ok || !slices.Equal(got, c.want) {
			t.Errorf("%v before %d: %v", c.moving, c.before, got)
		}
	}
	if _, ok := MoveIDs(ids, []int64{1}, 9); ok {
		t.Error("moved before a song not there")
	}
	if !slices.Equal(ids, []int64{1, 2, 3, 4, 5}) {
		t.Errorf("changed the order given: %v", ids)
	}
}

// fakeOrder is a playlist as NetEase keeps it, taking an order as take says.
func fakeOrder(t *testing.T, has []int64, take func(has, order []int64) []int64) (sent *int) {
	t.Helper()
	ask, send, wait := askTrackIDs, sendOrder, orderWait
	t.Cleanup(func() { askTrackIDs, sendOrder, orderWait = ask, send, wait })
	sent = new(int)
	orderWait = 0
	askTrackIDs = func(int64) ([]int64, error) { return slices.Clone(has), nil }
	sendOrder = func(_ int64, ids []int64) error {
		*sent++
		has = take(has, ids)
		return nil
	}
	return sent
}

// Songs the app does not list keep their places.
func TestMovePlaylistSongs(t *testing.T) {
	sent := fakeOrder(t, []int64{1, 2, 3, 4}, func(_, order []int64) []int64 { return order })
	got, err := MovePlaylistSongs(7, []int64{4}, 2)
	if err != nil || !slices.Equal(got, []int64{1, 4, 2, 3}) {
		t.Fatalf("%v %v", got, err)
	}
	// Where it is already, nothing is sent.
	if _, err := MovePlaylistSongs(7, []int64{4}, 2); err != nil || *sent != 1 {
		t.Fatalf("sent %d times, %v", *sent, err)
	}
	if _, err := MovePlaylistSongs(7, []int64{4}, 99); !errors.Is(err, ErrPlaylistOrderConflict) || *sent != 1 {
		t.Fatalf("moved before a song not there: sent %d, err %v", *sent, err)
	}
	if _, err := MovePlaylistSongs(7, []int64{4, 99}, AtEnd); !errors.Is(err, ErrPlaylistOrderConflict) || *sent != 1 {
		t.Fatalf("moved part of a missing selection: sent %d, err %v", *sent, err)
	}
}

// An order the server did not keep is a different error from a membership change.
func TestMoveNotKept(t *testing.T) {
	fakeOrder(t, []int64{1, 2, 3}, func(has, _ []int64) []int64 { return has })
	if _, err := MovePlaylistSongs(7, []int64{3}, AtTop); !errors.Is(err, ErrPlaylistOrder) {
		t.Fatal(err)
	}
}

// Edits made elsewhere while an order is on its way are kept as the server has them.
func TestMovePlaylistMembershipConflict(t *testing.T) {
	for _, tc := range []struct {
		name string
		ids  []int64
	}{
		{"deleted", []int64{3, 2}},
		{"added", []int64{3, 1, 2, 4}},
		{"replaced", []int64{3, 4, 2}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sent := fakeOrder(t, []int64{1, 2, 3}, func(_, _ []int64) []int64 { return tc.ids })
			got, err := MovePlaylistSongs(7, []int64{3}, AtTop)
			has, readErr := askTrackIDs(7)
			if !errors.Is(err, ErrPlaylistOrderConflict) || got != nil || *sent != 1 ||
				readErr != nil || !slices.Equal(has, tc.ids) {
				t.Fatalf("order %v, err %v, sent %d, server %v (%v)", got, err, *sent, has, readErr)
			}
		})
	}
}

// A timed-out write may have taken effect, so its readback still detects
// both success and a concurrent deletion without sending the order again.
func TestMovePlaylistReadbackAfterTimeout(t *testing.T) {
	for _, tc := range []struct {
		name string
		ids  []int64
		err  error
	}{
		{"applied", []int64{3, 1, 2}, nil},
		{"deleted", []int64{3, 2}, ErrPlaylistOrderConflict},
		{"unchanged", []int64{1, 2, 3}, context.DeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sent := fakeOrder(t, []int64{1, 2, 3}, func(_, _ []int64) []int64 { return tc.ids })
			send := sendOrder
			sendOrder = func(pid int64, ids []int64) error {
				_ = send(pid, ids)
				return context.DeadlineExceeded
			}
			got, err := MovePlaylistSongs(7, []int64{3}, AtTop)
			if !errors.Is(err, tc.err) || tc.err == nil && !slices.Equal(got, tc.ids) || *sent != 1 {
				t.Fatalf("order %v, err %v, sent %d", got, err, *sent)
			}
		})
	}
}
