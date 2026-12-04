package netease

import (
	"context"
	"fmt"
	"net/http"
	"net/http/cookiejar"
)

// LoginAttempt owns the cookies received while asking who is signing in.
// Requests made by an attempt can only update its own jar.
type LoginAttempt struct {
	client http.Client
}

func NewLoginAttempt() *LoginAttempt {
	jar, _ := cookiejar.New(nil)
	client := *httpClient
	client.Jar = jar
	return &LoginAttempt{client: client}
}

// Restore reads the saved session into this attempt so it can be checked.
func (s *LoginAttempt) Restore() bool {
	b, err := readSession()
	if err != nil {
		diagf("restore session: none (%v)", err)
		return false
	}
	cookies := parseCookie(string(b))
	s.client.Jar.SetCookies(siteURL, cookies)
	diagf("restore session: %s", diagCookies(cookies))
	return len(cookies) > 0
}

// VerifyCookie checks a pasted session without changing the signed-in account.
func (s *LoginAttempt) VerifyCookie(ctx context.Context, text string) (*Profile, error) {
	cookies := parseCookie(text)
	if len(cookies) == 0 {
		return nil, ErrBadCookie
	}
	s.client.Jar.SetCookies(siteURL, cookies)
	prof, err := s.Account(ctx)
	if err == nil && prof == nil {
		err = ErrBadCookie
	}
	return prof, err
}

func (s *LoginAttempt) Account(ctx context.Context) (*Profile, error) {
	var res struct {
		Profile *Profile `json:"profile"`
	}
	req, err := http.NewRequestWithContext(ctx, "GET", apiBase+"/api/nuser/account/get", nil)
	if err != nil {
		return nil, err
	}
	if err := doWithClient(&s.client, req, &res); err != nil {
		return nil, err
	}
	// NetEase can end the session while answering the profile request.
	for _, c := range s.client.Jar.Cookies(siteURL) {
		if c.Name == "MUSIC_U" && c.Value != "" {
			return res.Profile, nil
		}
	}
	return nil, nil
}

// Commit makes the verified attempt the current session. The app calls it
// on the main thread after checking that the result is still current.
// Restoring an existing session does not need to write the keychain again.
func (s *LoginAttempt) Commit(save bool) error {
	var music, csrf *http.Cookie
	for _, c := range s.client.Jar.Cookies(siteURL) {
		switch c.Name {
		case "MUSIC_U":
			music = c
		case "__csrf":
			csrf = c
		}
	}
	if music == nil || music.Value == "" {
		return ErrBadCookie
	}
	music.Path = "/"
	cookies := []*http.Cookie{music}
	if csrf != nil {
		csrf.Path = "/"
		cookies = append(cookies, csrf)
	}
	currentCookies := cookies
	if csrf == nil {
		// A new account may not have provided a CSRF cookie yet.
		currentCookies = append(currentCookies, &http.Cookie{Name: "__csrf", Path: "/", MaxAge: -1})
	}
	httpClient.Jar.SetCookies(siteURL, currentCookies)
	if save {
		return saveSessionCookies(cookies)
	}
	return nil
}

// QRKey starts the QR code login. The code shows LoginURL(key).
func (s *LoginAttempt) QRKey(ctx context.Context) (string, error) {
	var res struct {
		Code   int    `json:"code"`
		Unikey string `json:"unikey"`
	}
	if err := eapiSend(ctx, eapiAs{login: &s.client}, "/api/login/qrcode/unikey", map[string]any{"type": 3}, &res); err != nil {
		return "", err
	}
	if res.Unikey == "" {
		return "", fmt.Errorf("netease: no QR key (code %d)", res.Code)
	}
	return res.Unikey, nil
}

func LoginURL(key string) string { return "https://music.163.com/login?codekey=" + key }

// QR login states, as NetEase reports them.
const (
	QRExpired   = 800
	QRWaiting   = 801
	QRScanned   = 802
	QRConfirmed = 803
)

// QRCheck reports the state of the login. Confirmation sets the cookies
// in this attempt's jar.
func (s *LoginAttempt) QRCheck(ctx context.Context, key string) (code int, msg, nickname, avatar string, err error) {
	var res struct {
		Code      int    `json:"code"`
		Message   string `json:"message"`
		Nickname  string `json:"nickname"`
		AvatarURL string `json:"avatarUrl"`
	}
	err = eapiSend(ctx, eapiAs{login: &s.client}, "/api/login/qrcode/client/login", map[string]any{"key": key, "type": 3}, &res)
	return res.Code, res.Message, res.Nickname, res.AvatarURL, err
}
