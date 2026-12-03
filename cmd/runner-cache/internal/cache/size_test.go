package cache

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_ParseMaxSize(t *testing.T) {
	dir := t.TempDir()
	volume, err := volumeSize(dir)
	require.NoError(t, err)

	for value, expected := range map[string]int64{"50%": volume / 2, "20Gi": 20 << 30, "1000": 1000} {
		size, err := ParseMaxSize(value, dir)
		require.NoError(t, err, value)
		assert.InDelta(t, expected, size, 1, value)
	}
	for _, value := range []string{"0%", "120%", "x%", "-5Gi", "lots"} {
		_, err := ParseMaxSize(value, dir)
		assert.Error(t, err, value)
	}
}
