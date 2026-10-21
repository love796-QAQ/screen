//go:build linux

package updates

import (
	"fmt"
	"golang.org/x/sys/unix"
	"io"
	"os"
	"syscall"
)

func checkSpace(p string, n uint64) error {
	var s syscall.Statfs_t
	if e := syscall.Statfs(p, &s); e != nil {
		return e
	}
	if s.Bavail*uint64(s.Bsize) < n {
		return fmt.Errorf("insufficient free space")
	}
	return nil
}

func acquireLock(p string) (func(), error) {
	f, e := os.OpenFile(p, os.O_CREATE|os.O_RDWR, 0600)
	if e != nil {
		return nil, e
	}
	if e = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); e != nil {
		f.Close()
		return nil, fmt.Errorf("update already running")
	}
	return func() { unix.Flock(int(f.Fd()), unix.LOCK_UN); f.Close() }, nil
}

func readLimited(p string, limit int64, trusted bool) ([]byte, error) {
	fd, e := unix.Open(p, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if e != nil {
		return nil, e
	}
	f := os.NewFile(uintptr(fd), p)
	defer f.Close()
	var st unix.Stat_t
	if e = unix.Fstat(fd, &st); e != nil {
		return nil, e
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG {
		return nil, fmt.Errorf("not a regular file: %s", p)
	}
	if trusted && (st.Uid != uint32(os.Geteuid()) || st.Mode&0022 != 0) {
		return nil, fmt.Errorf("untrusted root file: %s", p)
	}
	b, e := io.ReadAll(io.LimitReader(f, limit+1))
	if e != nil {
		return nil, e
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("file too large: %s", p)
	}
	return b, nil
}
func ensureRootDir(p string) error {
	if e := os.Mkdir(p, 0755); e != nil && !os.IsExist(e) {
		return e
	}
	var st unix.Stat_t
	if e := unix.Lstat(p, &st); e != nil {
		return e
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR || st.Uid != 0 || st.Mode&0022 != 0 {
		return fmt.Errorf("untrusted root state directory: %s", p)
	}
	return nil
}
