//go:build unix && !linux

package cache

import (
	"math"
	"syscall"
)

func volumeSize(dir string) (int64, error) {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(dir, &stat); err != nil {
		return 0, err
	}
	size := stat.Blocks * uint64(stat.Bsize)
	if size > math.MaxInt64 {
		return math.MaxInt64, nil
	}
	return int64(size), nil
}
