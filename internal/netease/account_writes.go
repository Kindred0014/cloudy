package netease

import (
	"context"
	"errors"
	"net/http"
)

// AccountWrites keeps the credentials of a signed-in account for queued
// operations. Replies cannot change the active cookie jar.
type AccountWrites struct {
	ctx     context.Context
	cancel  context.CancelFunc
	client  *http.Client
	cookies []*http.Cookie
}

var errNoAccountSession = errors.New("netease: no account session")

type accountPost func(path string, data map[string]any, out any) error

// CaptureAccountWrites is called when the signed-in profile takes effect.
func CaptureAccountWrites() *AccountWrites {
	cookies := httpClient.Jar.Cookies(siteURL)
	for _, cookie := range cookies {
		if cookie.Name == "MUSIC_U" && cookie.Value != "" {
			ctx, cancel := context.WithCancel(context.Background())
			client := *httpClient
			client.Jar = nil
			return &AccountWrites{ctx: ctx, cancel: cancel, client: &client, cookies: cookies}
		}
	}
	return nil
}

// Cancel stops this account's pending requests when its login ends.
func (s *AccountWrites) Cancel() {
	if s != nil {
		s.cancel()
	}
}

func (s *AccountWrites) err() error {
	if s == nil {
		return errNoAccountSession
	}
	return s.ctx.Err()
}

func (s *AccountWrites) eapiPost(path string, data map[string]any, out any) error {
	if err := s.err(); err != nil {
		return err
	}
	return eapiSend(s.ctx, eapiAs{cookies: s.cookies}, path, data, out)
}

func (s *AccountWrites) weapiPost(path string, data map[string]any, out any) error {
	if err := s.err(); err != nil {
		return err
	}
	return weapiSend(s.ctx, s.client, s.cookies, path, data, out)
}

// Like changes a heart in the captured account.
func (s *AccountWrites) Like(id int64, like bool) error {
	if err := s.err(); err != nil {
		return err
	}
	return likeWith(s.weapiPost, id, like)
}

// Together returns the room client for this login, including room reads
// that lead to writes such as checking status before joining.
func (s *AccountWrites) Together() TogetherClient {
	return TogetherClient{post: s.eapiPost}
}
