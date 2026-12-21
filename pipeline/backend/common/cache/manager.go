// Copyright 2026 Cheetah Authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//      http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package cache

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/wsoltysiak-byte/cheetah/v3/pipeline/backend/types"
)

const (
	lockFile    = ".lock"
	usedFile    = ".used"
	leasesDir   = "leases"
	evictPrefix = ".evict-"

	// Leases are refreshed whenever a step of the workflow starts. A lease that
	// was not refreshed for this long belongs to an agent that died mid-build.
	leaseTTL             = 7 * 24 * time.Hour
	enforceMinInterval   = time.Minute
	cacheDirPermissions  = 0o777
	cacheRootPermissions = 0o711
)

// Manager resolves cache mounts and tracks which cache entries running workflows use.
// A nil Manager means caching is disabled.
type Manager struct {
	mode  string
	limit int64
	specs []spec
	roots []string

	mu          sync.Mutex
	tasks       map[string]map[entryRef]struct{}
	lastEnforce time.Time
	minInterval time.Duration
	now         func() time.Time
}

// Acquire resolves the cache mounts for a step, creates their directories and
// leases them to the workflow until Release, so eviction never removes them.
// It returns no mounts for steps without server-provided cache metadata or for
// untrusted steps when the untrusted mode is off.
func (m *Manager) Acquire(taskUUID string, step *types.Step, arch string) ([]Mount, error) {
	resolved, err := m.resolve(step, arch)
	if err != nil || len(resolved) == 0 {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	unlock, err := lockRoots(m.roots)
	if err != nil {
		return nil, err
	}
	defer unlock()

	now := m.clock()
	lease := leaseName(taskUUID)
	if m.tasks == nil {
		m.tasks = make(map[string]map[entryRef]struct{})
	}
	if m.tasks[taskUUID] == nil {
		m.tasks[taskUUID] = make(map[entryRef]struct{})
	}
	mounts := make([]Mount, len(resolved))
	for i, r := range resolved {
		entry := filepath.Join(r.root, r.name)
		if err := os.MkdirAll(filepath.Join(entry, leasesDir), 0o700); err != nil {
			return nil, fmt.Errorf("create cache entry: %w", err)
		}
		// Record the lease before the entry can be reached by a container.
		m.tasks[taskUUID][r.entryRef] = struct{}{}
		if err := touch(filepath.Join(entry, leasesDir, lease), now); err != nil {
			return nil, fmt.Errorf("lease cache entry: %w", err)
		}
		if err := touch(filepath.Join(entry, usedFile), now); err != nil {
			return nil, fmt.Errorf("mark cache entry used: %w", err)
		}
		if err := mkdirInside(r.root, r.relative); err != nil {
			return nil, fmt.Errorf("create cache directory: %w", err)
		}
		mounts[i] = r.Mount
	}
	return mounts, nil
}

// HasLease reports whether the workflow still holds cache entries.
func (m *Manager) HasLease(taskUUID string) bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.tasks[taskUUID]) != 0
}

// Release drops the workflow's leases once none of its containers can use the
// cache anymore, then enforces the size cap by evicting the least recently
// used idle entries.
func (m *Manager) Release(taskUUID string) error {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	entries := m.tasks[taskUUID]
	if len(entries) == 0 {
		return nil
	}

	unlock, err := lockRoots(m.roots)
	if err != nil {
		return err
	}
	now, lease := m.clock(), leaseName(taskUUID)
	var errs []error
	for ref := range entries {
		entry := filepath.Join(ref.root, ref.name)
		if err := touch(filepath.Join(entry, usedFile), now); err != nil {
			errs = append(errs, err)
		}
		if err := os.Remove(filepath.Join(entry, leasesDir, lease)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
			continue
		}
		delete(entries, ref)
	}
	unlock()
	if len(entries) == 0 {
		delete(m.tasks, taskUUID)
	}
	if len(errs) != 0 {
		return fmt.Errorf("release cache leases: %w", errors.Join(errs...))
	}
	return m.enforce()
}

type entry struct {
	entryRef
	size     int64
	lastUsed time.Time
}

// enforce evicts least recently used entries without leases until the managed
// cache fits the cap. Sizes are measured without holding locks; leases and last
// use are rechecked under the lock right before an entry is evicted.
func (m *Manager) enforce() error {
	now := m.clock()
	if m.limit <= 0 || now.Sub(m.lastEnforce) < m.interval() {
		return nil
	}
	m.lastEnforce = now

	var (
		entries []entry
		total   int64
		errs    []error
	)
	for _, root := range m.roots {
		dirs, err := os.ReadDir(root)
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				errs = append(errs, err)
			}
			continue
		}
		for _, d := range dirs {
			switch {
			case strings.HasPrefix(d.Name(), evictPrefix):
				// Left over by an eviction that was interrupted.
				errs = append(errs, removeTree(filepath.Join(root, d.Name())))
			case d.IsDir() && !strings.HasPrefix(d.Name(), "."):
				e := entry{root: root, name: d.Name()}
				e.size = treeSize(filepath.Join(root, d.Name()))
				e.lastUsed = lastUsed(filepath.Join(root, d.Name()))
				entries = append(entries, e)
				total += e.size
			}
		}
	}
	if total <= m.limit {
		return errors.Join(errs...)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].lastUsed.Before(entries[j].lastUsed) })

	unlock, err := lockRoots(m.roots)
	if err != nil {
		return errors.Join(append(errs, err)...)
	}
	var evicted []string
	for _, e := range entries {
		if total <= m.limit {
			break
		}
		dir := filepath.Join(e.root, e.name)
		if m.inUse(dir, now) || lastUsed(dir).After(e.lastUsed) {
			continue
		}
		target := filepath.Join(e.root, evictPrefix+randomSuffix())
		if err := os.Rename(dir, target); err != nil {
			errs = append(errs, err)
			continue
		}
		evicted = append(evicted, target)
		total -= e.size
	}
	unlock()

	for _, dir := range evicted {
		errs = append(errs, removeTree(dir))
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("evict build caches: %w", err)
	}
	return nil
}

// inUse reports whether any workflow holds a live lease on the entry.
func (m *Manager) inUse(dir string, now time.Time) bool {
	leases, err := os.ReadDir(filepath.Join(dir, leasesDir))
	if err != nil {
		return !errors.Is(err, fs.ErrNotExist)
	}
	for _, l := range leases {
		info, err := l.Info()
		if err != nil || now.Sub(info.ModTime()) < leaseTTL {
			return true
		}
	}
	return false
}

func (m *Manager) clock() time.Time {
	if m.now != nil {
		return m.now()
	}
	return time.Now()
}

func (m *Manager) interval() time.Duration {
	if m.now != nil {
		return m.minInterval
	}
	return enforceMinInterval
}

func leaseName(taskUUID string) string {
	return digest("lease", taskUUID)[:32]
}

func randomSuffix() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// lockRoots takes the inter-process lock of every cache root in sorted order.
func lockRoots(roots []string) (func(), error) {
	files := make([]*os.File, 0, len(roots))
	unlock := func() {
		for _, f := range files {
			f.Close()
		}
	}
	for _, root := range roots {
		if err := os.MkdirAll(root, cacheRootPermissions); err != nil {
			unlock()
			return nil, fmt.Errorf("create cache root: %w", err)
		}
		f, err := os.OpenFile(filepath.Join(root, lockFile), os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			unlock()
			return nil, fmt.Errorf("open cache lock: %w", err)
		}
		files = append(files, f)
		if err := lock(f); err != nil {
			unlock()
			return nil, fmt.Errorf("lock cache root: %w", err)
		}
	}
	return unlock, nil
}

// mkdirInside creates root/relative without following symlinks that a cache
// user may have planted in place of a directory.
func mkdirInside(root, relative string) error {
	dir := root
	for part := range strings.SplitSeq(relative, string(filepath.Separator)) {
		dir = filepath.Join(dir, part)
		if err := os.Mkdir(dir, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
		info, err := os.Lstat(dir)
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return fmt.Errorf("%s is not a directory", dir)
		}
	}
	// Steps often run as non-root users, so the mounted directory itself must be writable.
	return os.Chmod(dir, cacheDirPermissions)
}

func touch(path string, now time.Time) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Chtimes(path, now, now)
}

func lastUsed(dir string) time.Time {
	info, err := os.Stat(filepath.Join(dir, usedFile))
	if err != nil {
		return time.Time{}
	}
	return info.ModTime()
}

// treeSize sums the apparent size of the regular files below dir without following symlinks.
func treeSize(dir string) int64 {
	var size int64
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return nil
		}
		if info, err := d.Info(); err == nil {
			size += info.Size()
		}
		return nil
	})
	return size
}

// removeTree removes dir even if tools (e.g. the Go module cache) made parts of it read-only.
func removeTree(dir string) error {
	if err := os.RemoveAll(dir); err == nil {
		return nil
	}
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			_ = os.Chmod(path, 0o700)
		}
		return nil
	})
	return os.RemoveAll(dir)
}
