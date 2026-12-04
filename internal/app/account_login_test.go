package app

import (
	"context"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"netease-music-mygo/internal/netease"
)

// A confirmation queued before closing, refreshing or changing methods
// cannot install the credentials after that action.
func TestSupersededLoginCannotCommit(t *testing.T) {
	click := func(label string) func(*testing.T, *ui.Tester) {
		return func(t *testing.T, tt *ui.Tester) {
			t.Helper()
			if err := tt.Click(label); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, tc := range []struct {
		name    string
		cookie  bool
		refresh bool
		act     func(*testing.T, *ui.Tester)
	}{
		{name: "Escape", act: func(_ *testing.T, tt *ui.Tester) { tt.Key(0, ui.KeyEscape) }},
		{name: "backdrop", act: func(_ *testing.T, tt *ui.Tester) { tt.ClickAt(5, 5) }},
		{name: "refresh", refresh: true, act: click("刷新二维码")},
		{name: "switch to Cookie", act: click("没有手机 App？使用 Cookie 登录")},
		{name: "switch back to QR", cookie: true, act: click("返回扫码登录")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := newTestApp()
			a.settings = defaultSettings()
			a.motion = motionOff
			a.login = loginState{open: true, cookie: tc.cookie}
			if tc.refresh {
				a.login.status = netease.QRExpired
			}
			ctx, gen := a.login.startRequest()
			t.Cleanup(a.login.stopRequest)
			tt := ui.NewTester(a.loginDialog, 1000, 700)
			tt.Advance(time.Second)
			tc.act(t, tt)
			tt.Frame()
			if ctx.Err() != context.Canceled {
				t.Fatal("the old login request was not canceled")
			}
			a.finishLogin(gen, tc.cookie, &netease.Profile{UserID: 10}, func() error {
				t.Fatal("a superseded login installed credentials")
				return nil
			})
			if a.profile != nil || a.login.finished {
				t.Fatal("a superseded result changed the signed-in account")
			}
		})
	}
}

// A late startup reply cannot restore or clear credentials after sign-in.
func TestBootCannotApplyAfterLogin(t *testing.T) {
	current := &netease.Profile{UserID: 20}
	a := &app{profile: current}
	gen := a.accountGen
	a.nextLogin()
	for _, prof := range []*netease.Profile{nil, {UserID: 10}} {
		a.finishBoot(gen, func() *netease.Profile {
			t.Fatal("startup changed the current session")
			return prof
		})
		if a.profile != current {
			t.Fatal("startup changed the current account")
		}
	}
}
