//go:build !unix

package cache

import "errors"

func volumeSize(string) (int64, error) {
	return 0, errors.New("a percentage needs a unix system, give -max-size in bytes")
}
