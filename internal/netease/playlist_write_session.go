package netease

import "net/url"

// CreatePlaylist creates an empty playlist in the captured account.
func (s *AccountWrites) CreatePlaylist(name string) (*Playlist, error) {
	return createPlaylistWith(s.eapiPost, name)
}

// RenamePlaylist changes the name of a playlist in the captured account.
func (s *AccountWrites) RenamePlaylist(id int64, name string) error {
	return renamePlaylistWith(s.eapiPost, id, name)
}

// DeletePlaylist deletes a playlist in the captured account.
func (s *AccountWrites) DeletePlaylist(id int64) error {
	return deletePlaylistWith(s.eapiPost, id)
}

// AddToPlaylist adds songs at the top of a playlist in the captured account.
func (s *AccountWrites) AddToPlaylist(pid int64, songs ...int64) error {
	if err := s.err(); err != nil {
		return err
	}
	return manipulate(s.weapiPost, "add", pid, songs)
}

// RemoveFromPlaylist removes songs from a playlist in the captured account.
func (s *AccountWrites) RemoveFromPlaylist(pid int64, songs ...int64) error {
	if err := s.err(); err != nil {
		return err
	}
	return manipulate(s.weapiPost, "del", pid, songs)
}

// MovePlaylistSongs binds the initial read, order write and readbacks to
// the same account.
func (s *AccountWrites) MovePlaylistSongs(pid int64, songs []int64, before int64) ([]int64, error) {
	if err := s.err(); err != nil {
		return nil, err
	}
	read := func(pid int64) ([]int64, error) {
		return trackIDsWith(s.get, pid)
	}
	send := func(pid int64, ids []int64) error {
		return sendOrderWith(s.eapiPost, pid, ids)
	}
	restore := func(pid int64, ids []int64) error {
		return manipulateLockedWith(s.weapiPost, "add", pid, ids)
	}
	return movePlaylistSongsWith(s.ctx, pid, songs, before, read, send, restore)
}

func (s *AccountWrites) get(path string, query url.Values, out any) error {
	if err := s.err(); err != nil {
		return err
	}
	return getWith(s.ctx, s.client, s.cookies, path, query, out)
}
