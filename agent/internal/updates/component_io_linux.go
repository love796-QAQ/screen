//go:build linux

package updates

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path"
	"strings"

	"golang.org/x/sys/unix"
)

type componentData struct {
	Data   []byte
	Mode   os.FileMode
	UID    int
	GID    int
	Exists bool
}

func validateComponentName(name string) ([]string, error) {
	if name == "" || strings.Contains(name, "\\") || path.IsAbs(name) || path.Clean(name) != name {
		return nil, fmt.Errorf("invalid component path")
	}
	parts := strings.Split(name, "/")
	for _, part := range parts {
		if part == "" || part == "." || part == ".." {
			return nil, fmt.Errorf("invalid component path")
		}
	}
	return parts, nil
}

func openComponentRoot(root string) (int, error) {
	if root == "" || !path.IsAbs(root) || strings.Contains(root, "\\") {
		return -1, fmt.Errorf("component root must be an absolute Linux path")
	}
	fd, err := unix.Open("/", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, err
	}
	clean := path.Clean(root)
	for _, part := range strings.Split(strings.Trim(clean, "/"), "/") {
		if part == "" {
			continue
		}
		next, openErr := unix.Openat(fd, part, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		_ = unix.Close(fd)
		if openErr != nil {
			return -1, openErr
		}
		fd = next
	}
	return fd, nil
}

func openComponentParent(root, name string, create bool, uid, gid int) (int, string, error) {
	parts, err := validateComponentName(name)
	if err != nil {
		return -1, "", err
	}
	fd, err := openComponentRoot(root)
	if err != nil {
		return -1, "", err
	}
	for _, part := range parts[:len(parts)-1] {
		next, openErr := unix.Openat(fd, part, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if openErr == unix.ENOENT && create {
			mkdirErr := unix.Mkdirat(fd, part, 0755)
			created := mkdirErr == nil
			if mkdirErr != nil && mkdirErr != unix.EEXIST {
				_ = unix.Close(fd)
				return -1, "", mkdirErr
			}
			next, openErr = unix.Openat(fd, part, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
			if openErr == nil && created {
				if syncErr := unix.Fsync(fd); syncErr != nil {
					_ = unix.Close(next)
					_ = unix.Close(fd)
					return -1, "", syncErr
				}
				if chmodErr := unix.Fchmod(next, 0755); chmodErr != nil {
					_ = unix.Close(next)
					_ = unix.Close(fd)
					return -1, "", chmodErr
				}
				if uid != -1 || gid != -1 {
					if chownErr := unix.Fchown(next, uid, gid); chownErr != nil {
						_ = unix.Close(next)
						_ = unix.Close(fd)
						return -1, "", fmt.Errorf("set owner for component directory %s: %w", part, chownErr)
					}
				}
				if syncErr := unix.Fsync(next); syncErr != nil {
					_ = unix.Close(next)
					_ = unix.Close(fd)
					return -1, "", syncErr
				}
			}
		}
		if openErr != nil {
			_ = unix.Close(fd)
			return -1, "", openErr
		}
		_ = unix.Close(fd)
		fd = next
	}
	return fd, parts[len(parts)-1], nil
}

func readComponent(root, name string, limit int64) (componentData, error) {
	var result componentData
	if limit < 0 {
		return result, fmt.Errorf("negative component size limit")
	}
	parent, base, err := openComponentParent(root, name, false, -1, -1)
	if err == unix.ENOENT {
		return result, nil
	}
	if err != nil {
		return result, err
	}
	defer unix.Close(parent)
	fd, err := unix.Openat(parent, base, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err == unix.ENOENT {
		return result, nil
	}
	if err != nil {
		return result, err
	}
	f := os.NewFile(uintptr(fd), base)
	defer f.Close()
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return result, err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG {
		return result, fmt.Errorf("component is not a regular file: %s", name)
	}
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return result, err
	}
	if int64(len(b)) > limit {
		return result, fmt.Errorf("component exceeds size limit: %s", name)
	}
	result = componentData{Data: b, Mode: os.FileMode(st.Mode & 0777), UID: int(st.Uid), GID: int(st.Gid), Exists: true}
	return result, nil
}

func writeComponent(root, name string, data []byte, mode os.FileMode, uid, gid int) error {
	parent, base, err := openComponentParent(root, name, true, uid, gid)
	if err != nil {
		return err
	}
	defer unix.Close(parent)
	var old unix.Stat_t
	err = unix.Fstatat(parent, base, &old, unix.AT_SYMLINK_NOFOLLOW)
	if err == nil && old.Mode&unix.S_IFMT != unix.S_IFREG {
		return fmt.Errorf("existing component is not a regular file: %s", name)
	}
	if err != nil && err != unix.ENOENT {
		return err
	}

	var nonce [12]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	tmp := ".component-" + hex.EncodeToString(nonce[:]) + ".tmp"
	fd, err := unix.Openat(parent, tmp, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return err
	}
	removeTemp := true
	defer func() {
		if fd >= 0 {
			_ = unix.Close(fd)
		}
		if removeTemp {
			_ = unix.Unlinkat(parent, tmp, 0)
		}
	}()
	if uid != -1 || gid != -1 {
		if err := unix.Fchown(fd, uid, gid); err != nil {
			return err
		}
	}
	if err := unix.Fchmod(fd, uint32(mode.Perm())); err != nil {
		return err
	}
	for len(data) > 0 {
		n, writeErr := unix.Write(fd, data)
		if writeErr != nil {
			return writeErr
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		data = data[n:]
	}
	if err := unix.Fsync(fd); err != nil {
		return err
	}
	if err := unix.Close(fd); err != nil {
		fd = -1
		return err
	}
	fd = -1
	if err := unix.Renameat(parent, tmp, parent, base); err != nil {
		return err
	}
	removeTemp = false
	return unix.Fsync(parent)
}

func removeComponent(root, name string) error {
	parent, base, err := openComponentParent(root, name, false, -1, -1)
	if err == unix.ENOENT {
		return nil
	}
	if err != nil {
		return err
	}
	defer unix.Close(parent)
	var st unix.Stat_t
	err = unix.Fstatat(parent, base, &st, unix.AT_SYMLINK_NOFOLLOW)
	if err == unix.ENOENT {
		return nil
	}
	if err != nil {
		return err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG {
		return fmt.Errorf("component is not a regular file: %s", name)
	}
	if err := unix.Unlinkat(parent, base, 0); err != nil {
		return err
	}
	return unix.Fsync(parent)
}
