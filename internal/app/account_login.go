package app

import (
	"context"
	"errors"
	"strings"
	"time"

	"rsc.io/qr"

	"netease-music-mygo/internal/netease"
)

// loginState is an interactive login under way.
type loginState struct {
	open     bool
	gen      int
	cancel   context.CancelFunc
	code     *qr.Code
	status   int // a QR state, or 0 while the code loads
	scanner  string
	avatar   string
	err      string
	finished bool

	cookie     bool
	cookieText string
	cookieBusy bool
	cookieErr  string
}

func (l *loginState) startRequest() (context.Context, int) {
	l.stopRequest()
	ctx, cancel := context.WithCancel(context.Background())
	l.cancel = cancel
	l.gen++
	return ctx, l.gen
}

func (l *loginState) stopRequest() {
	if l.cancel != nil {
		l.cancel()
		l.cancel = nil
	}
}

func (l *loginState) current(gen int, cookie bool) bool {
	return l.open && l.gen == gen && l.cookie == cookie && !l.finished
}

func (a *app) openLogin() {
	a.closePrivateMessages()
	a.login.stopRequest()
	a.login = loginState{open: true, gen: a.login.gen}
	ctx, gen := a.login.startRequest()
	if a.win == nil {
		a.login.stopRequest()
		return
	}
	go func() {
		attempt := netease.NewLoginAttempt()
		key, err := attempt.QRKey(ctx)
		var code *qr.Code
		if err == nil {
			code, err = qr.Encode(netease.LoginURL(key), qr.M)
		}
		a.post(func() {
			if !a.login.current(gen, false) {
				return
			}
			if err != nil {
				a.login.err = "无法获取二维码，请检查网络"
				a.login.stopRequest()
				return
			}
			a.login.code, a.login.status = code, netease.QRWaiting
			go a.pollLogin(ctx, gen, key, attempt)
		})
	}()
}

// pollLogin waits two seconds between checks and stops when the request ends.
func (a *app) pollLogin(ctx context.Context, gen int, key string, attempt *netease.LoginAttempt) {
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		code, msg, name, avatar, err := attempt.QRCheck(ctx, key)
		var prof *netease.Profile
		if err == nil && code == netease.QRConfirmed && ctx.Err() == nil {
			prof, _ = attempt.Account(ctx)
		}
		a.post(func() {
			l := &a.login
			if !l.current(gen, false) || err != nil {
				return
			}
			switch code {
			case netease.QRConfirmed:
				l.status = code
				if prof == nil {
					l.err = "无法验证扫码登录，请刷新二维码"
				} else {
					a.finishLogin(gen, false, prof, func() error { return attempt.Commit(true) })
				}
			case netease.QRExpired, netease.QRWaiting, netease.QRScanned:
				l.status = code
				if name != "" {
					l.scanner, l.avatar = name, avatar
				}
			default:
				l.err = msg
				if l.err == "" {
					l.err = "登录失败，请稍后再试"
				}
			}
			if l.status == netease.QRExpired || l.err != "" {
				l.stopRequest()
			}
		})
		if err == nil && code != netease.QRWaiting && code != netease.QRScanned {
			return
		}
		timer.Reset(2 * time.Second)
	}
}

func (a *app) importCookie() {
	l := &a.login
	if !l.open || !l.cookie || l.cookieBusy || strings.TrimSpace(l.cookieText) == "" || a.win == nil {
		return
	}
	l.cookieBusy, l.cookieErr = true, ""
	ctx, gen := l.startRequest()
	text := l.cookieText
	go func() {
		attempt := netease.NewLoginAttempt()
		prof, err := attempt.VerifyCookie(ctx, text)
		a.post(func() {
			if !l.current(gen, true) {
				return
			}
			l.stopRequest()
			l.cookieBusy = false
			switch {
			case errors.Is(err, netease.ErrBadCookie):
				l.cookieErr = "Cookie 无效或已过期，请重新复制 MUSIC_U"
			case prof == nil:
				l.cookieErr = "无法验证 Cookie，请检查网络"
			default:
				a.finishLogin(gen, true, prof, func() error { return attempt.Commit(true) })
			}
		})
	}()
}

// finishLogin is the only place an interactive result can install a session.
// The generation check and the local write run together on the main thread.
func (a *app) finishLogin(gen int, cookie bool, prof *netease.Profile, commit func() error) {
	l := &a.login
	if !l.current(gen, cookie) {
		return
	}
	l.stopRequest()
	if errors.Is(commit(), netease.ErrBadCookie) {
		if cookie {
			l.cookieErr = "Cookie 无效或已过期，请重新复制 MUSIC_U"
		} else {
			l.err = "无法验证扫码登录，请刷新二维码"
		}
		return
	}
	// If the keychain cannot save the session, it still lasts until we quit.
	l.cookieText, l.finished = "", true
	l.scanner, l.avatar = prof.Nickname, prof.AvatarURL
	a.signedIn(prof)
	a.pickUp(prof.UserID)
	time.AfterFunc(1200*time.Millisecond, func() {
		a.post(func() {
			if gen == a.login.gen {
				a.closeLogin()
			}
		})
	})
}

func (a *app) closeLogin() {
	a.login.open = false
	a.login.stopRequest()
}

// boot validates the saved session without exposing it to another login.
// A sign-in or sign-out while the network is coming up supersedes it.
func (a *app) boot() {
	a.homeLoading = true
	gen := a.accountGen
	go func() {
		attempt := netease.NewLoginAttempt()
		var prof *netease.Profile
		var expired bool
		if attempt.Restore() {
			prof, expired = accountAtBoot(func() (*netease.Profile, error) {
				return attempt.Account(context.Background())
			})
		}
		a.post(func() {
			a.finishBoot(gen, func() *netease.Profile {
				if expired {
					netease.ClearSession()
				} else if prof != nil && attempt.Commit(false) != nil {
					return nil
				}
				return prof
			})
		})
	}()
}

func (a *app) finishBoot(gen int, apply func() *netease.Profile) {
	if a.accountGen != gen {
		return
	}
	a.signedIn(apply())
}

// A first boot request can fail because the computer is still connecting.
var bootRetries = struct {
	every time.Duration
	tries int
}{3 * time.Second, 40}

func accountAtBoot(account func() (*netease.Profile, error)) (prof *netease.Profile, expired bool) {
	for try := 0; ; try++ {
		p, err := account()
		switch {
		case err == nil:
			return p, p == nil
		case try+1 >= bootRetries.tries:
			return nil, false
		}
		time.Sleep(bootRetries.every)
	}
}
