// Copyright 2026 Woodpecker Authors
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

// Package pool manages isolated, stopped Docker containers for command steps.
package pool

import (
	"context"
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/wsoltysiak-byte/cheetah/v3/pipeline/backend/types"
)

const cleanupTimeout = 10 * time.Second

var namedVolume = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)

// Config bounds the pool, including in-flight reservations and active leases.
// Images is an allowlist of exact image references; an empty list allows none.
type Config struct {
	MaxSize  int
	PerImage int
	IdleTTL  time.Duration
	Images   []string
}

func (c Config) Validate() error {
	switch {
	case c.MaxSize <= 0:
		return errors.New("warm pool max size must be positive")
	case c.PerImage <= 0:
		return errors.New("warm pool per-image limit must be positive")
	case c.IdleTTL <= 0:
		return errors.New("warm pool idle TTL must be positive")
	default:
		return nil
	}
}

// Key identifies containers whose prepared state can be shared.
// RepoID must come from trusted server metadata, not step-supplied values.
type Key struct {
	RepoID         int64
	Image          string
	ImageID        string
	WorkspaceScope string
	WorkspaceDir   string
}

// Spec describes immutable container state. A named workspace volume must be
// scoped to its owning workflow. It cannot be changed after container creation.
type Spec struct {
	Key             Key
	WorkspaceVolume string
}

func (s Spec) valid() bool {
	k := s.Key
	if k.RepoID <= 0 || k.ImageID == "" || strings.TrimSpace(k.ImageID) != k.ImageID || strings.TrimSpace(k.WorkspaceScope) != k.WorkspaceScope {
		return false
	}
	if k.WorkspaceDir != "" && (!path.IsAbs(k.WorkspaceDir) || path.Clean(k.WorkspaceDir) != k.WorkspaceDir || k.WorkspaceDir == "/" || strings.ContainsRune(k.WorkspaceDir, '\x00')) {
		return false
	}
	if s.WorkspaceVolume == "" {
		return k.WorkspaceScope == ""
	}
	return k.WorkspaceScope != "" && k.WorkspaceDir != "" && namedVolume.MatchString(s.WorkspaceVolume)
}

// Runtime prepares containers without step-specific state. Reset must stop the
// container, killing all step processes and clearing its disposable state.
// Remove must force-remove the container and treat an absent container as success.
type Runtime interface {
	Create(context.Context, Spec) (string, error)
	Start(context.Context, string) error
	Connect(context.Context, string, types.Conn) error
	Disconnect(context.Context, string, string) error
	Reset(context.Context, string) error
	Remove(context.Context, string) error
}

type state uint8

const (
	busy state = iota // one caller owns all runtime operations on this entry
	leased
	idle
	discarded // removal failed; never lease again, but still count against limits
)

type entry struct {
	spec     Spec
	id       string
	networks []string // accessed only by the caller that owns a busy entry
	state    state
	deadline time.Time // idle expiration or next removal retry
	settled  chan struct{}
}

type Pool struct {
	runtime  Runtime
	maxSize  int
	perImage int
	idleTTL  time.Duration
	images   map[string]struct{}

	mu         sync.Mutex
	entries    map[*entry]struct{}
	closed     bool
	wake       chan struct{}
	stopReaper context.CancelCauseFunc
	done       chan struct{}
}

// New starts a pool with a validated configuration. The context controls the
// reaper; callers must Close the pool to drain it.
func New(ctx context.Context, runtime Runtime, conf Config) *Pool {
	reaperCtx, stopReaper := context.WithCancelCause(ctx)
	p := &Pool{
		runtime:    runtime,
		maxSize:    conf.MaxSize,
		perImage:   conf.PerImage,
		idleTTL:    conf.IdleTTL,
		images:     make(map[string]struct{}, len(conf.Images)),
		entries:    make(map[*entry]struct{}),
		wake:       make(chan struct{}, 1),
		stopReaper: stopReaper,
		done:       make(chan struct{}),
	}
	for _, image := range conf.Images {
		if image = strings.TrimSpace(image); image != "" {
			p.images[image] = struct{}{}
		}
	}
	go p.reap(reaperCtx)
	return p
}

func (p *Pool) Allows(image string) bool {
	_, ok := p.images[image]
	return ok
}

// Acquire starts a container and connects the requested networks. A nil lease
// with no error means the caller should use the normal cold start path.
func (p *Pool) Acquire(ctx context.Context, spec Spec, networks []types.Conn) (*Lease, error) {
	if !p.Allows(spec.Key.Image) || !spec.valid() {
		return nil, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	expired, _ := p.takeExpired()
	for _, e := range expired {
		// Failed removals remain accounted for and are retried by the reaper.
		_ = p.removeForCleanup(ctx, e)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	e := p.reserve(spec)
	if e == nil {
		return nil, nil
	}

	err := p.prepare(ctx, e, networks)
	if err == nil {
		p.mu.Lock()
		err = ctx.Err()
		if !p.closed && err == nil {
			e.settle(leased)
			p.mu.Unlock()
			return &Lease{pool: p, entry: e}, nil
		}
		p.mu.Unlock()
	}
	return nil, errors.Join(err, p.detachForCleanup(ctx, e), p.removeForCleanup(ctx, e))
}

func (p *Pool) reserve(spec Spec) *entry {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil
	}

	now := time.Now()
	var match *entry
	var count int
	for e := range p.entries {
		if spec.WorkspaceVolume != "" && e.spec.WorkspaceVolume != "" {
			// A live scope cannot change owners or volumes, and a named
			// volume cannot belong to two live scopes.
			sameScope := e.spec.Key.WorkspaceScope == spec.Key.WorkspaceScope
			sameVolume := e.spec.WorkspaceVolume == spec.WorkspaceVolume
			if sameScope != sameVolume || (sameScope && e.spec.Key.RepoID != spec.Key.RepoID) {
				return nil
			}
		}
		if e.spec.Key.Image == spec.Key.Image {
			count++
			if e.state == idle && e.deadline.After(now) && e.spec == spec {
				match = e
			}
		}
	}
	if match != nil {
		match.state = busy
		return match
	}
	if len(p.entries) >= p.maxSize || count >= p.perImage {
		return nil
	}
	e := &entry{spec: spec, state: busy}
	p.entries[e] = struct{}{}
	return e
}

func (p *Pool) prepare(ctx context.Context, e *entry, networks []types.Conn) error {
	if e.id == "" {
		var err error
		e.id, err = p.runtime.Create(ctx, e.spec)
		if err != nil {
			return fmt.Errorf("create warm container: %w", err)
		}
		if e.id == "" {
			return errors.New("create warm container: missing container ID")
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := p.runtime.Start(ctx, e.id); err != nil {
		return fmt.Errorf("start warm container: %w", err)
	}
	if len(networks) != 0 {
		e.networks = make([]string, 0, len(networks))
	}
	for _, network := range networks {
		if err := ctx.Err(); err != nil {
			return err
		}
		// Connect may have reached Docker even when it reports an error.
		e.networks = append(e.networks, network.Name)
		if err := p.runtime.Connect(ctx, e.id, network); err != nil {
			return fmt.Errorf("connect warm container to %q: %w", network.Name, err)
		}
	}
	return nil
}

// Lease grants exclusive use of one started container until Release.
type Lease struct {
	pool  *Pool
	entry *entry
	once  sync.Once
	err   error
}

func (l *Lease) ID() string { return l.entry.id }

// Release returns a clean, stopped container to the pool or removes it.
// Subsequent calls return the first release result without touching the container.
func (l *Lease) Release(ctx context.Context, reusable bool) error {
	l.once.Do(func() { l.err = l.pool.release(ctx, l.entry, reusable) })
	return l.err
}

func (p *Pool) release(ctx context.Context, e *entry, reusable bool) error {
	p.mu.Lock()
	if e.state != leased {
		// Shutdown already claimed this entry for removal.
		p.mu.Unlock()
		return nil
	}
	e.state = busy
	reusable = reusable && !p.closed && ctx.Err() == nil
	p.mu.Unlock()

	var err error
	if reusable {
		cleanup, cancel := cleanupContext(ctx)
		if resetErr := p.runtime.Reset(cleanup, e.id); resetErr != nil {
			err = fmt.Errorf("reset warm container: %w", resetErr)
		}
		cancel()
	}
	err = errors.Join(err, p.detachForCleanup(ctx, e))
	if reusable && err == nil {
		p.mu.Lock()
		if !p.closed && ctx.Err() == nil {
			e.deadline = time.Now().Add(p.idleTTL)
			e.settle(idle)
			p.mu.Unlock()
			p.signalReaper()
			return nil
		}
		p.mu.Unlock()
	}
	return errors.Join(err, p.removeForCleanup(ctx, e))
}

func cleanupContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
}

func (p *Pool) detachForCleanup(ctx context.Context, e *entry) error {
	if len(e.networks) == 0 {
		return nil
	}
	cleanup, cancel := cleanupContext(ctx)
	defer cancel()
	return p.detach(cleanup, e)
}

func (p *Pool) detach(ctx context.Context, e *entry) (err error) {
	for _, network := range e.networks {
		if detachErr := p.runtime.Disconnect(ctx, e.id, network); detachErr != nil {
			err = errors.Join(err, fmt.Errorf("disconnect warm container from %q: %w", network, detachErr))
		}
	}
	e.networks = nil
	return err
}

func (p *Pool) removeForCleanup(ctx context.Context, e *entry) error {
	if e.id == "" {
		return p.remove(ctx, e)
	}
	cleanup, cancel := cleanupContext(ctx)
	defer cancel()
	return p.remove(cleanup, e)
}

func (p *Pool) remove(ctx context.Context, e *entry) error {
	var err error
	if e.id != "" {
		err = p.runtime.Remove(ctx, e.id)
	}
	p.mu.Lock()
	if err == nil {
		delete(p.entries, e)
	} else {
		e.deadline = time.Now().Add(p.idleTTL)
	}
	e.settle(discarded)
	p.mu.Unlock()
	if err != nil {
		p.signalReaper()
		return fmt.Errorf("remove warm container %q: %w", e.id, err)
	}
	return nil
}

// settle ends the busy operation. Hold the pool mutex when calling it.
func (e *entry) settle(next state) {
	e.state = next
	if e.settled != nil {
		close(e.settled)
		e.settled = nil
	}
}

func (p *Pool) takeExpired() (expired []*entry, next time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil, time.Time{}
	}
	now := time.Now()
	for e := range p.entries {
		if e.state != idle && e.state != discarded {
			continue
		}
		if !e.deadline.After(now) {
			e.state = busy
			expired = append(expired, e)
		} else if next.IsZero() || e.deadline.Before(next) {
			next = e.deadline
		}
	}
	return expired, next
}

func (p *Pool) signalReaper() {
	select {
	case p.wake <- struct{}{}:
	default:
	}
}

func (p *Pool) reap(ctx context.Context) {
	defer close(p.done)
	timer := time.NewTimer(p.idleTTL)
	timer.Stop()
	defer timer.Stop()
	for {
		expired, next := p.takeExpired()
		if len(expired) != 0 {
			for _, e := range expired {
				_ = p.removeForCleanup(ctx, e)
			}
			continue
		}
		var alarm <-chan time.Time
		if !next.IsZero() {
			timer.Reset(time.Until(next))
			alarm = timer.C
		}
		select {
		case <-ctx.Done():
			return
		case <-p.wake:
			timer.Stop()
		case <-alarm:
		}
	}
}

// EvictScope force-removes containers tied to the named workflow workspace.
// The caller must serialize starts and releases for the scope with eviction.
func (p *Pool) EvictScope(ctx context.Context, scope string) error {
	if scope == "" {
		return nil
	}
	return p.evict(ctx, scope)
}

// Close prevents new leases, stops idle expiration, and drains the pool. Any
// failed removals are retained and can be retried by another call to Close.
func (p *Pool) Close(ctx context.Context) error {
	p.mu.Lock()
	if !p.closed {
		p.closed = true
		p.stopReaper(nil)
	}
	p.mu.Unlock()

	err := p.evict(ctx, "")
	select {
	case <-p.done:
		return err
	case <-ctx.Done():
		return errors.Join(err, ctx.Err())
	}
}

func (p *Pool) evict(ctx context.Context, scope string) (err error) {
	p.mu.Lock()
	var ready, pending []*entry
	for e := range p.entries {
		if scope != "" && scope != e.spec.Key.WorkspaceScope {
			continue
		}
		if e.state == busy {
			pending = append(pending, e)
		} else {
			e.state = busy
			ready = append(ready, e)
		}
	}
	p.mu.Unlock()

	for _, e := range ready {
		err = errors.Join(err, p.detach(ctx, e), p.remove(ctx, e))
	}
	for _, e := range pending {
		err = errors.Join(err, p.evictPending(ctx, e))
	}
	return err
}

func (p *Pool) evictPending(ctx context.Context, e *entry) error {
	for {
		p.mu.Lock()
		if _, ok := p.entries[e]; !ok {
			p.mu.Unlock()
			return nil
		}
		if e.state != busy {
			e.state = busy
			p.mu.Unlock()
			return errors.Join(p.detach(ctx, e), p.remove(ctx, e))
		}
		if e.settled == nil {
			e.settled = make(chan struct{})
		}
		settled := e.settled
		p.mu.Unlock()
		select {
		case <-settled:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}
