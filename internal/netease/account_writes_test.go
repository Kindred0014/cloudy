package netease

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/cookiejar"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func fakeWriteLogins(t *testing.T) func(string) *AccountWrites {
	t.Helper()
	previous := httpClient
	jar, _ := cookiejar.New(nil)
	httpClient = &http.Client{Jar: jar}
	t.Cleanup(func() { httpClient = previous })
	return func(name string) *AccountWrites {
		jar.SetCookies(siteURL, []*http.Cookie{
			{Name: "MUSIC_U", Value: name, Path: "/"},
			{Name: "__csrf", Value: "csrf-" + name, Path: "/"},
		})
		s := CaptureAccountWrites()
		t.Cleanup(s.Cancel)
		return s
	}
}

func fakeWriteResponse(r *http.Request, body string) *http.Response {
	header := make(http.Header)
	header.Set("Set-Cookie", "MUSIC_U=late-reply; Path=/")
	return &http.Response{StatusCode: 200, Header: header, Body: io.NopCloser(strings.NewReader(body)), Request: r}
}

func stubWriteTransport(t *testing.T, transport songContextTransport) {
	t.Helper()
	previous := http.DefaultTransport
	http.DefaultTransport = transport
	t.Cleanup(func() { http.DefaultTransport = previous })
}

func requireWriteLogin(t *testing.T, name string) {
	t.Helper()
	if !slices.ContainsFunc(httpClient.Jar.Cookies(siteURL), func(c *http.Cookie) bool {
		return c.Name == "MUSIC_U" && c.Value == name
	}) {
		t.Fatal("a scoped reply changed the live session")
	}
}

// A heart keeps the queued account's cookie and CSRF even as the live jar changes.
func TestAccountWritesLikeKeepsSession(t *testing.T) {
	login := fakeWriteLogins(t)
	first := login("fake-a")
	second := login("fake-b")
	var sent []string
	stubWriteTransport(t, func(r *http.Request) (*http.Response, error) {
		cookie, err := r.Cookie("MUSIC_U")
		if err != nil {
			return nil, err
		}
		if r.URL.Path != "/weapi/song/like" || r.URL.Query().Get("csrf_token") != "csrf-"+cookie.Value {
			t.Errorf("unexpected heart request %s", r.URL)
		}
		sent = append(sent, cookie.Value)
		return fakeWriteResponse(r, `{"code":200}`), nil
	})
	for _, s := range []*AccountWrites{first, second} {
		if err := s.Like(123, true); err != nil {
			t.Fatal(err)
		}
	}
	if strings.Join(sent, ",") != "fake-a,fake-b" {
		t.Fatalf("heart sessions: %v", sent)
	}
	requireWriteLogin(t, "fake-b")
}

type checkedWriteContext struct {
	context.Context
	once    sync.Once
	checked chan struct{}
}

func (c *checkedWriteContext) Err() error {
	err := c.Context.Err()
	c.once.Do(func() { close(c.checked) })
	return err
}

// A cancelled playlist edit must check again when the edit lock opens.
func TestAccountWritesStopAfterEditLock(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*AccountWrites) error
	}{
		{"heart", func(s *AccountWrites) error { return s.Like(123, false) }},
		{"add", func(s *AccountWrites) error { return s.AddToPlaylist(7, 123) }},
		{"remove", func(s *AccountWrites) error { return s.RemoveFromPlaylist(7, 123) }},
		{"move", func(s *AccountWrites) error { _, err := s.MovePlaylistSongs(7, []int64{2}, AtTop); return err }},
	} {
		t.Run(tc.name, func(t *testing.T) { testWriteStopsAfterEditLock(t, tc.edit) })
	}
}

func testWriteStopsAfterEditLock(t *testing.T, edit func(*AccountWrites) error) {
	t.Helper()
	login := fakeWriteLogins(t)
	first := login("fake-a")
	checked := make(chan struct{})
	first.ctx = &checkedWriteContext{Context: first.ctx, checked: checked}
	stubWriteTransport(t, func(*http.Request) (*http.Response, error) {
		t.Error("a cancelled edit reached the transport")
		return nil, errors.New("unexpected request")
	})
	playlistEdits.Lock()
	done := make(chan error, 1)
	go func() { done <- edit(first) }()
	select {
	case <-checked:
		login("fake-b")
		first.Cancel()
	case <-time.After(3 * time.Second):
		playlistEdits.Unlock()
		<-done
		t.Fatal("the edit did not enter the queue")
	}
	playlistEdits.Unlock()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("the cancelled edit returned %v", err)
	}
}

// Room status, later writes and replies all stay within the same login.
func TestAccountWritesTogetherKeepsSession(t *testing.T) {
	login := fakeWriteLogins(t)
	first := login("fake-a")
	room := first.Together()
	var sent []string
	stubWriteTransport(t, func(r *http.Request) (*http.Response, error) {
		cookie, err := r.Cookie("MUSIC_U")
		if err != nil {
			return nil, err
		}
		sent = append(sent, r.URL.Path+" "+cookie.Value)
		return fakeWriteResponse(r, `{"code":200,"data":{"roomInfo":{"roomId":"fake-room"}}}`), nil
	})
	if _, err := room.Status(); err != nil {
		t.Fatal(err)
	}
	second := login("fake-b")
	if _, err := room.Create(); err != nil {
		t.Fatal(err)
	}
	first.Cancel()
	if err := room.Invite("fake-room", 7); !errors.Is(err, context.Canceled) {
		t.Fatalf("old invitation returned %v", err)
	}
	if _, err := room.Accept("fake-room", 7); !errors.Is(err, context.Canceled) {
		t.Fatalf("old join returned %v", err)
	}
	if _, err := second.Together().Status(); err != nil {
		t.Fatal(err)
	}
	const want = "/eapi/listen/together/status/get fake-a,/eapi/listen/together/room/create fake-a,/eapi/listen/together/status/get fake-b"
	if strings.Join(sent, ",") != want {
		t.Fatalf("room requests: %v", sent)
	}
	requireWriteLogin(t, "fake-b")
}

// Ending a login cancels room requests already passed to the transport.
func TestAccountWritesTogetherCancelsInFlight(t *testing.T) {
	first := fakeWriteLogins(t)("fake-a")
	stubWriteTransport(t, func(r *http.Request) (*http.Response, error) {
		first.Cancel()
		err := r.Context().Err()
		if !errors.Is(err, context.Canceled) {
			t.Errorf("transport context after cancellation: %v", err)
			return nil, errors.New("uncancelled request")
		}
		return nil, err
	})
	if _, err := first.Together().Status(); !errors.Is(err, context.Canceled) {
		t.Fatalf("room status returned %v", err)
	}
}
