package netease

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"strings"
	"testing"
	"time"
)

// A canceled QR response arriving after Cookie login stays in its own jar.
func TestLoginAttemptKeepsLateQRIsolated(t *testing.T) {
	keys := &fakeKeychain{secrets: map[string][]byte{
		sessionSecret: []byte("MUSIC_U=original; __csrf=original-csrf"),
	}}
	useFakeKeychain(t, keys)
	jar, _ := cookiejar.New(nil)
	jar.SetCookies(siteURL, parseCookie("MUSIC_U=original; __csrf=original-csrf"))
	sent, reply := make(chan struct{}), make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	deviceOnce.Do(func() { deviceID = strings.Repeat("A", 52) })
	original := httpClient
	httpClient = &http.Client{Jar: jar, Transport: roundTrip(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case "/eapi/login/qrcode/unikey":
			if _, err := req.Cookie("MUSIC_U"); err == nil {
				return nil, errors.New("QR key request sent the active account")
			}
			return loginReply(req, `{"code":200,"unikey":"fake-key"}`, "NMTID=fake-qr-device"), nil
		case "/eapi/login/qrcode/client/login":
			close(sent)
			// A transport can return a response that was already on its way.
			select {
			case <-reply:
			case <-time.After(5 * time.Second):
				return nil, errors.New("test did not release the QR reply")
			}
			c, err := req.Cookie("NMTID")
			if err != nil || c.Value != "fake-qr-device" {
				return nil, errors.New("QR check lost the key request's cookies")
			}
			return loginReply(req, `{"code":803}`, "MUSIC_U=late-qr; Domain=music.163.com", "__csrf=late-csrf"), nil
		case "/api/nuser/account/get":
			c, err := req.Cookie("MUSIC_U")
			if err != nil {
				return nil, err
			}
			switch c.Value {
			case "pasted":
				if _, err := req.Cookie("__csrf"); err == nil {
					return nil, errors.New("Cookie validation inherited the active session's CSRF")
				}
				return loginReply(req, `{"code":200,"profile":{"userId":20}}`, "MUSIC_U=verified; Path=/"), nil
			case "late-qr":
				return loginReply(req, `{"code":200,"profile":{"userId":10}}`), nil
			case "invalid":
				return loginReply(req, `{"code":200,"profile":null}`, "MUSIC_U=; Max-Age=0; Path=/"), nil
			}
		}
		return nil, fmt.Errorf("unexpected login request %s", req.URL.Path)
	})}
	t.Cleanup(func() { httpClient = original })

	qr := NewLoginAttempt()
	key, err := qr.QRKey(ctx)
	if err != nil || key != "fake-key" {
		t.Fatalf("QR key %q, %v", key, err)
	}
	checked := make(chan struct{})
	var checkErr error
	go func() {
		defer close(checked)
		code, _, _, _, err := qr.QRCheck(ctx, key)
		if err == nil && code != QRConfirmed {
			err = fmt.Errorf("QR check code %d", code)
		}
		checkErr = err
	}()
	t.Cleanup(func() {
		select {
		case <-reply:
		default:
			close(reply)
		}
		// The replacement httpClient must outlive the polling request.
		select {
		case <-checked:
		case <-time.After(6 * time.Second):
			t.Error("QR check did not finish")
		}
	})
	select {
	case <-sent:
	case <-time.After(5 * time.Second):
		t.Fatal("QR check did not start")
	}
	cancel()
	cookie := NewLoginAttempt()
	prof, err := cookie.VerifyCookie(context.Background(), "MUSIC_U=pasted")
	if err != nil || prof == nil || prof.UserID != 20 {
		t.Fatalf("Cookie profile %+v, %v", prof, err)
	}
	if sessionIn(jar) != "original" {
		t.Fatal("Cookie validation changed the active session")
	}
	if err := cookie.Commit(true); err != nil {
		t.Fatal(err)
	}
	close(reply)
	select {
	case <-checked:
		if checkErr != nil {
			t.Fatal(checkErr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("QR check did not finish")
	}
	prof, err = qr.Account(context.Background())
	if err != nil || prof == nil || prof.UserID != 10 {
		t.Fatalf("QR validation used the wrong session: %+v, %v", prof, err)
	}
	if _, err := NewLoginAttempt().VerifyCookie(context.Background(), "MUSIC_U=invalid"); !errors.Is(err, ErrBadCookie) {
		t.Fatalf("invalid Cookie error %v", err)
	}
	if sessionIn(jar) != "verified" || string(keys.secrets[sessionSecret]) != "MUSIC_U=verified" {
		t.Fatal("the late QR response or failed Cookie verification changed the committed session")
	}
	for _, c := range jar.Cookies(siteURL) {
		if c.Name == "__csrf" {
			t.Fatal("the current session inherited a CSRF cookie from another account")
		}
	}
}

// A QR candidate can install its verified cookies and save them together.
func TestLoginAttemptCommitsVerifiedQR(t *testing.T) {
	keys := &fakeKeychain{secrets: map[string][]byte{}}
	useFakeKeychain(t, keys)
	deviceOnce.Do(func() { deviceID = strings.Repeat("A", 52) })
	jar, _ := cookiejar.New(nil)
	original := httpClient
	defer func() { httpClient = original }()
	httpClient = &http.Client{Jar: jar, Transport: roundTrip(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case "/eapi/login/qrcode/client/login":
			return loginReply(req, `{"code":803}`, "MUSIC_U=qr-user; Path=/", "__csrf=qr-csrf; Path=/"), nil
		case "/api/nuser/account/get":
			if c, err := req.Cookie("MUSIC_U"); err == nil && c.Value == "qr-user" {
				return loginReply(req, `{"code":200,"profile":{"userId":10}}`), nil
			}
		}
		return nil, fmt.Errorf("unexpected login request %s", req.URL.Path)
	})}

	attempt := NewLoginAttempt()
	ctx := context.Background()
	code, _, _, _, err := attempt.QRCheck(ctx, "fake-key")
	if err != nil || code != QRConfirmed {
		t.Fatalf("QR check %d, %v", code, err)
	}
	prof, err := attempt.Account(ctx)
	if err != nil || prof == nil || prof.UserID != 10 || sessionIn(jar) != "" || len(keys.secrets) != 0 {
		t.Fatalf("before commit: profile %+v, error %v, credentials already installed %t", prof, err, len(keys.secrets) != 0)
	}
	if err := attempt.Commit(true); err != nil {
		t.Fatal(err)
	}
	if sessionIn(jar) != "qr-user" || string(keys.secrets[sessionSecret]) != "MUSIC_U=qr-user; __csrf=qr-csrf" {
		t.Fatal("the verified QR pair was not committed")
	}
}

func loginReply(req *http.Request, body string, cookies ...string) *http.Response {
	return &http.Response{
		StatusCode: http.StatusOK,
		Request:    req,
		Header:     http.Header{"Set-Cookie": cookies},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}
