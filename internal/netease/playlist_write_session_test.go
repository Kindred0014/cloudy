package netease

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"testing"
)

// Playlist writes, including a retry, use the captured cookies and leave the live jar alone.
func TestPlaylistWritesKeepAccount(t *testing.T) {
	login := fakeWriteLogins(t)
	first := login("fake-a")
	login("fake-b")
	var paths []string
	stubWriteTransport(t, func(r *http.Request) (*http.Response, error) {
		cookie, err := r.Cookie("MUSIC_U")
		if err != nil || cookie.Value != "fake-a" {
			t.Fatal("playlist write used the wrong account")
		}
		if r.URL.Path == "/weapi/playlist/manipulate/tracks" && r.URL.Query().Get("csrf_token") != "csrf-fake-a" {
			t.Error("playlist edit lost the captured CSRF")
		}
		paths = append(paths, r.URL.Path)
		if len(paths) == 1 {
			return fakeWriteResponse(r, `{"code":512}`), nil
		}
		return fakeWriteResponse(r, `{"code":200,"id":7}`), nil
	})
	if err := first.AddToPlaylist(7, 1, 2); err != nil {
		t.Fatal(err)
	}
	if err := first.RemoveFromPlaylist(7, 1); err != nil {
		t.Fatal(err)
	}
	if pl, err := first.CreatePlaylist("fake-playlist"); err != nil || pl.ID != 7 {
		t.Fatalf("create returned %v, %v", pl, err)
	}
	if err := first.RenamePlaylist(7, "renamed"); err != nil {
		t.Fatal(err)
	}
	if err := first.DeletePlaylist(7); err != nil {
		t.Fatal(err)
	}
	if want := []string{
		"/weapi/playlist/manipulate/tracks", "/weapi/playlist/manipulate/tracks",
		"/weapi/playlist/manipulate/tracks", "/eapi/playlist/create",
		"/eapi/playlist/update/name", "/eapi/playlist/remove",
	}; !slices.Equal(paths, want) {
		t.Fatalf("playlist requests: %v", paths)
	}
	requireWriteLogin(t, "fake-b")
}

// A late retry response must not trigger another edit after the account switches.
func TestPlaylistAddRetryStopsOnSwitch(t *testing.T) {
	login := fakeWriteLogins(t)
	first := login("fake-a")
	calls := 0
	stubWriteTransport(t, func(r *http.Request) (*http.Response, error) {
		calls++
		if calls != 1 {
			t.Fatal("an old playlist retry reached the transport")
		}
		login("fake-b")
		first.Cancel()
		return fakeWriteResponse(r, `{"code":512}`), nil
	})
	if err := first.AddToPlaylist(7, 1, 2); !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatalf("add returned %v after %d requests", err, calls)
	}
}

// Reorder reads and writes stay in one account, and a switch stops the next request.
func TestPlaylistMoveKeepsAccount(t *testing.T) {
	for _, stop := range []bool{false, true} {
		name := "before switch cancellation"
		if stop {
			name = "after switch cancellation"
		}
		t.Run(name, func(t *testing.T) {
			login := fakeWriteLogins(t)
			first := login("fake-a")
			var methods []string
			stubWriteTransport(t, func(r *http.Request) (*http.Response, error) {
				c, err := r.Cookie("MUSIC_U")
				if err != nil || c.Value != "fake-a" {
					t.Fatal("reorder used the wrong account")
				}
				methods = append(methods, r.Method)
				switch len(methods) {
				case 1:
					login("fake-b")
					if stop {
						first.Cancel()
					}
					return fakeWriteResponse(r, `{"code":200,"playlist":{"id":7,"trackCount":2,"trackIds":[{"id":1},{"id":2}]}}`), nil
				case 2:
					return fakeWriteResponse(r, `{"code":200}`), nil
				default:
					return fakeWriteResponse(r, `{"code":200,"playlist":{"id":7,"trackCount":2,"trackIds":[{"id":2},{"id":1}]}}`), nil
				}
			})
			got, err := first.MovePlaylistSongs(7, []int64{2}, AtTop)
			if stop {
				if !errors.Is(err, context.Canceled) || !slices.Equal(methods, []string{"GET"}) {
					t.Fatalf("cancelled move sent %v and returned %v", methods, err)
				}
			} else if err != nil || !slices.Equal(got, []int64{2, 1}) ||
				!slices.Equal(methods, []string{"GET", "POST", "GET"}) {
				t.Fatalf("move sent %v and returned %v, %v", methods, got, err)
			}
			requireWriteLogin(t, "fake-b")
		})
	}
}
