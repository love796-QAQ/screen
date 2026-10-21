//go:build !linux

package updates

import (
	"fmt"
	"io"
	"os"
)

func checkSpace(p string, n uint64) error { return fmt.Errorf("installer requires Linux") }

func acquireLock(p string) (func(), error) { return nil, fmt.Errorf("installer requires Linux") }

func readLimited(p string, limit int64, trusted bool) ([]byte, error) {
	f, e := os.Open(p)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	b, e := io.ReadAll(io.LimitReader(f, limit+1))
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("file too large")
	}
	return b, e
}
func ensureRootDir(p string) error { return fmt.Errorf("installer requires Linux") }
