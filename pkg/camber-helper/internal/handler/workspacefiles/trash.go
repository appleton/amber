package workspacefiles

import (
	"crypto/rand"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	m "github.com/appleton/camber/pkg/camber-helper/methods"
)

// Publish trash metadata before moving the file. A cross-volume rename
// returns an error with the source intact.
func (s *Session) trash(p m.WorkspaceTrashParams) (any, error) {
	root, err := fileRoot(m.WorkspaceFilePath(p))
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if _, err = resolve(root, p.Path); err != nil {
		return nil, err
	}
	dir, err := resolve(root, filepath.Dir(p.Path))
	if err != nil {
		return nil, err
	}
	parent, err := root.OpenFile(dir, os.O_RDONLY|syscall.O_DIRECTORY, 0)
	if err != nil {
		return nil, err
	}
	defer parent.Close()

	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	files := filepath.Join(home, ".Trash")
	name := filepath.Base(p.Path)
	target := name
	var info string
	if runtime.GOOS == "linux" {
		data := s.trashDataHome
		if !filepath.IsAbs(data) {
			data = filepath.Join(home, ".local", "share")
		}
		files = filepath.Join(data, "Trash", "files")
		infoDir := filepath.Join(data, "Trash", "info")
		if err := os.MkdirAll(infoDir, 0700); err != nil {
			return nil, err
		}
		// Unique, bounded storage names; the original name is in the trashinfo.
		target = rand.Text()
		info = filepath.Join(infoDir, target+".trashinfo")
	}
	if err := os.MkdirAll(files, 0700); err != nil {
		return nil, err
	}
	dest, err := os.Open(files)
	if err != nil {
		return nil, err
	}
	defer dest.Close()
	if info != "" {
		original := url.URL{Path: filepath.Join(p.Root, p.Path)}
		metadata := fmt.Sprintf("[Trash Info]\nPath=%s\nDeletionDate=%s\n", original.EscapedPath(), time.Now().Format("2006-01-02T15:04:05"))
		f, err := os.OpenFile(info, os.O_EXCL|os.O_WRONLY|os.O_CREATE, 0600)
		if err != nil {
			return nil, err
		}
		_, writeErr := f.WriteString(metadata)
		err = f.Close()
		if writeErr != nil || err != nil {
			_ = os.Remove(info)
			if writeErr != nil {
				return nil, writeErr
			}
			return nil, err
		}
	}
	err = renameExclusive(parent, name, dest, target)
	if os.IsExist(err) && runtime.GOOS == "darwin" {
		target = rand.Text()
		err = renameExclusive(parent, name, dest, target)
	}
	if err != nil {
		if info != "" {
			_ = os.Remove(info)
		}
		return nil, err
	}
	return m.WorkspaceTrashOutput{RecoveryPath: filepath.Join(files, target)}, nil
}
