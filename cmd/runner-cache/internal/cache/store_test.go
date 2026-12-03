package cache

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func putObject(t *testing.T, store *Store, key string, size int) bool {
	t.Helper()
	tmp, err := store.TempFile()
	require.NoError(t, err)
	_, err = tmp.WriteString(strings.Repeat("x", size))
	require.NoError(t, err)
	require.NoError(t, tmp.Close())
	return store.Put(t.Context(), tmp.Name(), key, int64(size))
}

func use(t *testing.T, store *Store, key string) func() {
	t.Helper()
	file, release, ok := store.Open(t.Context(), key)
	require.True(t, ok, key)
	require.NoError(t, file.Close())
	return release
}

func Test_Put_EvictsTheLeastRecentlyUsedObjects(t *testing.T) {
	store, err := OpenStore(t.TempDir(), 300, newMetrics())
	require.NoError(t, err)
	require.True(t, putObject(t, store, "a", 100))
	require.True(t, putObject(t, store, "b", 100))
	require.True(t, putObject(t, store, "c", 100))
	use(t, store, "a")()

	require.True(t, putObject(t, store, "d", 150))

	assert.True(t, store.Has("a"))
	assert.False(t, store.Has("b"))
	assert.False(t, store.Has("c"))
	assert.True(t, store.Has("d"))
	assert.Equal(t, int64(250), store.Size())
}

func Test_Put_KeepsObjectsInUse(t *testing.T) {
	store, err := OpenStore(t.TempDir(), 200, newMetrics())
	require.NoError(t, err)
	require.True(t, putObject(t, store, "a", 100))
	require.True(t, putObject(t, store, "b", 100))
	releaseA := use(t, store, "a")
	defer releaseA()
	releaseB := use(t, store, "b")
	defer releaseB()

	assert.False(t, putObject(t, store, "c", 100), "no room while both objects are read")
	assert.True(t, store.Has("a"))
	assert.True(t, store.Has("b"))
}

func Test_Put_OfAnObjectLargerThanTheStore_StoresNothing(t *testing.T) {
	store, err := OpenStore(t.TempDir(), 100, newMetrics())
	require.NoError(t, err)
	require.True(t, putObject(t, store, "a", 50))

	assert.False(t, putObject(t, store, "big", 101))

	assert.True(t, store.Has("a"))
	entries, err := os.ReadDir(store.dir + "/" + tmpDir)
	require.NoError(t, err)
	assert.Empty(t, entries, "the temp file is removed")
}

func Test_PruneUnusedSince_RemovesOldObjectsThatNobodyReads(t *testing.T) {
	store, err := OpenStore(t.TempDir(), 1000, newMetrics())
	require.NoError(t, err)
	for _, key := range []string{"old", "old-in-use", "recent"} {
		require.True(t, putObject(t, store, key, 10))
	}
	cutoff := time.Now().Add(-time.Minute)
	release := use(t, store, "old-in-use")
	defer release()
	store.objects["old"].used = cutoff.Add(-time.Hour)
	store.objects["old-in-use"].used = cutoff.Add(-time.Hour)

	store.PruneUnusedSince(t.Context(), cutoff)

	assert.False(t, store.Has("old"))
	assert.True(t, store.Has("old-in-use"))
	assert.True(t, store.Has("recent"))
}

func Test_OpenStore_KnowsTheObjectsAndTheirLastUseAfterARestart(t *testing.T) {
	dir := t.TempDir()
	store, err := OpenStore(dir, 1000, newMetrics())
	require.NoError(t, err)
	require.True(t, putObject(t, store, "providers/a.json", 10))
	require.True(t, putObject(t, store, "zips/b.zip", 20))
	used := time.Now().Add(-48 * time.Hour)
	require.NoError(t, os.Chtimes(store.path("zips/b.zip"), used, used))

	reopened, err := OpenStore(dir, 1000, newMetrics())
	require.NoError(t, err)
	reopened.PruneUnusedSince(t.Context(), time.Now().Add(-24*time.Hour))

	assert.True(t, reopened.Has("providers/a.json"))
	assert.False(t, reopened.Has("zips/b.zip"))
	assert.Equal(t, int64(10), reopened.Size())
}
