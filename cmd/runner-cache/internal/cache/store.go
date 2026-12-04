package cache

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

const (
	objectsDir = "objects"
	tmpDir     = "tmp"
)

// Store keeps objects as files under dir. The mtime of a file is the last use of its object, which survives a restart.
type Store struct {
	dir     string
	maxSize int64
	metrics *metrics

	mu      sync.Mutex
	objects map[string]*object
	size    int64
}

type object struct {
	size    int64
	used    time.Time
	readers int
}

func OpenStore(dir string, maxSize int64, m *metrics) (*Store, error) {
	s := &Store{dir: dir, maxSize: maxSize, metrics: m, objects: map[string]*object{}}
	// A temp file of an earlier process is a fetch that never finished.
	if err := os.RemoveAll(filepath.Join(dir, tmpDir)); err != nil {
		return nil, err
	}
	for _, sub := range []string{objectsDir, tmpDir} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o750); err != nil {
			return nil, err
		}
	}
	root := filepath.Join(dir, objectsDir)
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		key, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		s.objects[filepath.ToSlash(key)] = &object{size: info.Size(), used: info.ModTime()}
		s.size += info.Size()
		return nil
	})
	s.metrics.storedBytes.Set(float64(s.size))
	return s, err
}

// Open returns the stored object and marks it as used. release ends the use, and pruning keeps the object until then.
func (s *Store) Open(ctx context.Context, key string) (file *os.File, release func(), ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	obj, ok := s.objects[key]
	if !ok {
		return nil, nil, false
	}
	file, err := os.Open(s.path(key))
	if err != nil {
		slog.WarnContext(ctx, "opening a cached object failed, dropping it", "key", key, "error", err)
		s.drop(key, obj)
		return nil, nil, false
	}
	now := time.Now()
	obj.used = now
	obj.readers++
	if err := os.Chtimes(s.path(key), now, now); err != nil {
		slog.WarnContext(ctx, "marking a cached object as used failed", "key", key, "error", err)
	}
	return file, sync.OnceFunc(func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		obj.readers--
	}), true
}

func (s *Store) Has(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.objects[key]
	return ok
}

func (s *Store) TempFile() (*os.File, error) {
	return os.CreateTemp(filepath.Join(s.dir, tmpDir), "fetch-")
}

// Put moves the temp file into the store under key, after it evicted the least recently used objects that leave too
// little room. An object larger than the store is not stored, and Put removes its temp file.
func (s *Store) Put(ctx context.Context, tmp, key string, size int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	previous := s.objects[key]
	var replaced int64
	if previous != nil {
		replaced = previous.size
	}
	if size > s.maxSize || !s.evictFor(ctx, size-replaced, key) {
		_ = os.Remove(tmp)
		return false
	}
	path := s.path(key)
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		slog.WarnContext(ctx, "storing a cached object failed", "key", key, "error", err)
		_ = os.Remove(tmp)
		return false
	}
	if err := os.Rename(tmp, path); err != nil {
		slog.WarnContext(ctx, "storing a cached object failed", "key", key, "error", err)
		_ = os.Remove(tmp)
		return false
	}
	if previous != nil {
		s.size -= previous.size
	}
	s.objects[key] = &object{size: size, used: time.Now()}
	s.size += size
	s.metrics.storedBytes.Set(float64(s.size))
	return true
}

// PruneUnusedSince removes the objects whose last use is older than cutoff and that nobody reads.
func (s *Store) PruneUnusedSince(ctx context.Context, cutoff time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for key, obj := range s.objects {
		if obj.readers == 0 && obj.used.Before(cutoff) {
			s.evict(ctx, key)
		}
	}
}

// Size is the sum of the stored objects.
func (s *Store) Size() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.size
}

func (s *Store) path(key string) string {
	return filepath.Join(s.dir, objectsDir, filepath.FromSlash(key))
}

// evictFor reports false when the objects in use leave too little room.
func (s *Store) evictFor(ctx context.Context, size int64, keep string) bool {
	if s.size+size <= s.maxSize {
		return true
	}
	keys := make([]string, 0, len(s.objects))
	for key, obj := range s.objects {
		if obj.readers == 0 && key != keep {
			keys = append(keys, key)
		}
	}
	slices.SortFunc(keys, func(a, b string) int { return s.objects[a].used.Compare(s.objects[b].used) })
	for _, key := range keys {
		if s.size+size <= s.maxSize {
			break
		}
		s.evict(ctx, key)
	}
	return s.size+size <= s.maxSize
}

func (s *Store) evict(ctx context.Context, key string) {
	if err := os.Remove(s.path(key)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		slog.WarnContext(ctx, "evicting a cached object failed", "key", key, "error", err)
		return
	}
	s.drop(key, s.objects[key])
	s.metrics.evictions.Inc()
}

func (s *Store) drop(key string, obj *object) {
	delete(s.objects, key)
	s.size -= obj.size
	s.metrics.storedBytes.Set(float64(s.size))
}
