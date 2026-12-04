package netease

import "time"

// The package functions retain the active-session API for existing callers.
// Room workflows use the client from AccountWrites across all their calls.
var activeTogether = TogetherClient{post: eapiPost}

func TogetherStatus() (TogetherState, error) { return activeTogether.Status() }

func TogetherCheck(roomID string) (TogetherJoinable, error) { return activeTogether.Check(roomID) }

func TogetherCreate() (TogetherRoom, error) { return activeTogether.Create() }

func TogetherAccept(roomID string, inviter int64) (TogetherRoom, error) {
	return activeTogether.Accept(roomID, inviter)
}

func TogetherSync(roomID string) (TogetherSnapshot, error) { return activeTogether.Sync(roomID) }

func TogetherHeartbeat(roomID string, song int64, playing bool, progress time.Duration) (TogetherBeat, error) {
	return activeTogether.Heartbeat(roomID, song, playing, progress)
}

func TogetherSend(roomID string, r TogetherReport) error { return activeTogether.Send(roomID, r) }

func TogetherReplace(roomID string, display, random []int64, mode string, versions []TogetherVersion) error {
	return activeTogether.Replace(roomID, display, random, mode, versions)
}

func TogetherEnd(roomID string) (TogetherTotals, error) { return activeTogether.End(roomID) }

func TogetherInvite(roomID string, user int64) error { return activeTogether.Invite(roomID, user) }
