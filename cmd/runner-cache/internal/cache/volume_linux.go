//go:build linux

package cache

import (
	"fmt"
	"math"
	"syscall"
)

func volumeSize(dir string) (int64, error) {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(dir, &stat); err != nil {
		return 0, err
	}
	if stat.Bsize < 0 {
		return 0, fmt.Errorf("the volume of %s reports the block size %d", dir, stat.Bsize)
	}
	size := stat.Blocks * uint64(stat.Bsize)
	if size > math.MaxInt64 {
		return math.MaxInt64, nil
	}
	return int64(size), nil
}
