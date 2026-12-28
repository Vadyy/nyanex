package main

import (
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
)

// Caller holds h.mu. The request supplies an ID, never a filesystem path.
// Detach the disk and transcript before removing approval, and restore both
// if persisting the registry fails. Neither operation can race VM startup.
func (h *Hub) removeProject(p Project) (err error) {
	if b, e := hex.DecodeString(p.ID); e != nil || len(b) != 16 || hex.EncodeToString(b) != p.ID {
		return errors.New("invalid project ID")
	}
	tmp, err := os.MkdirTemp(h.dir, ".removing-")
	if err != nil {
		return err
	}
	paths := []string{filepath.Join(h.dir, "projects", p.ID), filepath.Join(h.dir, "chats", p.ID+".json"), filepath.Join(h.dir, "chats", p.ID+".images")}
	var moved []string
	for _, path := range paths {
		err = os.Rename(path, filepath.Join(tmp, filepath.Base(path)))
		if os.IsNotExist(err) {
			err = nil
			continue
		}
		if err != nil {
			break
		}
		moved = append(moved, path)
	}
	if err == nil {
		err = h.commit(func(s *State) { delete(s.Projects, p.ID) })
	}
	if err != nil {
		for _, path := range moved {
			if e := os.Rename(filepath.Join(tmp, filepath.Base(path)), path); e != nil {
				return errors.Join(err, e)
			}
		}
		os.Remove(tmp)
		return err
	}
	delete(h.sessions, p.ID)
	return os.RemoveAll(tmp)
}
