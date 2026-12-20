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

package pool

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wsoltysiak-byte/cheetah/v3/pipeline/backend/types"
)

type fakeRuntime struct {
	mu      sync.Mutex
	next    int
	calls   []string
	live    map[string]bool
	failOn  map[string]error // op name -> error
	removes map[string]int
	block   chan struct{} // when set, Remove waits for it
}

func newRuntime() *fakeRuntime {
	return &fakeRuntime{live: map[string]bool{}, failOn: map[string]error{}, removes: map[string]int{}}
}

func (r *fakeRuntime) record(op, id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, op+" "+id)
	return r.failOn[op]
}

func (r *fakeRuntime) log() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.calls)
}

func (r *fakeRuntime) liveCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, ok := range r.live {
		if ok {
			n++
		}
	}
	return n
}

func (r *fakeRuntime) Create(_ context.Context, _ Spec) (string, error) {
	r.mu.Lock()
	r.next++
	id := fmt.Sprintf("c%d", r.next)
	err := r.failOn["create"]
	if err == nil {
		r.live[id] = true
	}
	r.calls = append(r.calls, "create "+id)
	r.mu.Unlock()
	if err != nil {
		return "", err
	}
	return id, nil
}

func (r *fakeRuntime) Start(_ context.Context, id string) error { return r.record("start", id) }
func (r *fakeRuntime) Connect(_ context.Context, id string, c types.Conn) error {
	return r.record("connect:"+c.Name, id)
}

func (r *fakeRuntime) Disconnect(_ context.Context, id, network string) error {
	return r.record("disconnect:"+network, id)
}
func (r *fakeRuntime) Reset(_ context.Context, id string) error { return r.record("reset", id) }

func (r *fakeRuntime) Remove(ctx context.Context, id string) error {
	if r.block != nil {
		select {
		case <-r.block:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if err := r.record("remove", id); err != nil {
		return err
	}
	r.mu.Lock()
	r.live[id] = false
	r.removes[id]++
	r.mu.Unlock()
	return nil
}

func testSpec(repo int64, image string) Spec {
	return Spec{Key: Key{RepoID: repo, Image: image, ImageID: "sha256:" + image}}
}

func testPool(rt Runtime, mutate func(*Config)) *Pool {
	conf := Config{MaxSize: 4, PerImage: 2, IdleTTL: time.Hour, Images: []string{"alpine", "busybox"}}
	if mutate != nil {
		mutate(&conf)
	}
	p := New(rt, conf)
	return p
}

var net1 = []types.Conn{{Name: "n1"}}

func TestConfigValidate(t *testing.T) {
	good := Config{MaxSize: 2, PerImage: 1, IdleTTL: time.Second}
	require.NoError(t, good.Validate())
	for _, c := range []Config{
		{MaxSize: 0, PerImage: 1, IdleTTL: time.Second},
		{MaxSize: 2, PerImage: 0, IdleTTL: time.Second},
		{MaxSize: 2, PerImage: 1},
	} {
		assert.Error(t, c.Validate(), "%+v", c)
	}
}

func TestAllowsExactTrimmed(t *testing.T) {
	p := testPool(newRuntime(), func(c *Config) { c.Images = []string{" alpine:3 ", ""} })
	defer p.Close(context.Background())
	assert.True(t, p.Allows("alpine:3"))
	assert.False(t, p.Allows(" alpine:3 "))
	assert.False(t, p.Allows("alpine"))
	assert.False(t, p.Allows(""))
}

func TestAcquireIneligible(t *testing.T) {
	rt := newRuntime()
	p := testPool(rt, nil)
	defer p.Close(context.Background())
	bad := []Spec{
		testSpec(1, "other"),
		testSpec(0, "alpine"),
		testSpec(-1, "alpine"),
		{Key: Key{RepoID: 1, Image: "alpine"}},
		{Key: Key{RepoID: 1, Image: "alpine", ImageID: "id", WorkspaceScope: "t"}},
		{Key: Key{RepoID: 1, Image: "alpine", ImageID: "id"}, WorkspaceVolume: "vol"},
		{Key: Key{RepoID: 1, Image: "alpine", ImageID: "id", WorkspaceScope: "t"}, WorkspaceVolume: "vol"},
		{Key: Key{RepoID: 1, Image: "alpine", ImageID: "id", WorkspaceScope: "t", WorkspaceDir: "rel"}, WorkspaceVolume: "vol"},
		{Key: Key{RepoID: 1, Image: "alpine", ImageID: "id", WorkspaceScope: "t", WorkspaceDir: "/a/../b"}, WorkspaceVolume: "vol"},
		{Key: Key{RepoID: 1, Image: "alpine", ImageID: "id", WorkspaceScope: "t", WorkspaceDir: "/w"}, WorkspaceVolume: "/host/path"},
	}
	for i, s := range bad {
		l, err := p.Acquire(t.Context(), s, nil)
		assert.NoError(t, err, i)
		assert.Nil(t, l, i)
	}
	assert.Empty(t, rt.log())
}

func TestReuseExactKeyOnly(t *testing.T) {
	rt := newRuntime()
	p := testPool(rt, func(c *Config) { c.MaxSize = 10; c.PerImage = 10 })
	defer p.Close(context.Background())
	ctx := t.Context()

	l1, err := p.Acquire(ctx, testSpec(1, "alpine"), net1)
	require.NoError(t, err)
	require.NotNil(t, l1)
	require.NoError(t, l1.Release(ctx, true))

	l2, err := p.Acquire(ctx, testSpec(1, "alpine"), net1)
	require.NoError(t, err)
	assert.Equal(t, l1.ID(), l2.ID())
	require.NoError(t, l2.Release(ctx, true))

	other := []Spec{testSpec(2, "alpine"), testSpec(1, "busybox")}
	changed := testSpec(1, "alpine")
	changed.Key.ImageID = "sha256:new"
	dir := testSpec(1, "alpine")
	dir.Key.WorkspaceDir = "/w"
	other = append(other, changed, dir)
	seen := map[string]bool{l1.ID(): true}
	for _, s := range other {
		l, err := p.Acquire(ctx, s, nil)
		require.NoError(t, err)
		require.NotNil(t, l)
		assert.False(t, seen[l.ID()], "reused container across keys")
		seen[l.ID()] = true
	}
}

func TestLifecycleOrdering(t *testing.T) {
	rt := newRuntime()
	p := testPool(rt, nil)
	defer p.Close(context.Background())
	ctx := t.Context()

	l, err := p.Acquire(ctx, testSpec(1, "alpine"), []types.Conn{{Name: "a"}, {Name: "b"}})
	require.NoError(t, err)
	assert.Equal(t, []string{"create c1", "start c1", "connect:a c1", "connect:b c1"}, rt.log())

	require.NoError(t, l.Release(ctx, true))
	assert.Equal(t, []string{
		"create c1", "start c1", "connect:a c1", "connect:b c1",
		"reset c1", "disconnect:a c1", "disconnect:b c1",
	}, rt.log())

	l, err = p.Acquire(ctx, testSpec(1, "alpine"), nil)
	require.NoError(t, err)
	require.NoError(t, l.Release(ctx, false))
	log := rt.log()
	assert.Equal(t, []string{"start c1", "remove c1"}, log[len(log)-2:])
}

func TestReleaseIdempotent(t *testing.T) {
	rt := newRuntime()
	p := testPool(rt, nil)
	defer p.Close(context.Background())
	l, err := p.Acquire(t.Context(), testSpec(1, "alpine"), net1)
	require.NoError(t, err)
	require.NoError(t, l.Release(t.Context(), false))
	require.NoError(t, l.Release(t.Context(), true))
	assert.Equal(t, 1, rt.removes[l.ID()])
	assert.Zero(t, rt.liveCount())
}

func TestStartAndConnectFailuresCleanUp(t *testing.T) {
	for _, op := range []string{"start", "connect:n1"} {
		t.Run(op, func(t *testing.T) {
			rt := newRuntime()
			rt.failOn[op] = errors.New("boom")
			p := testPool(rt, nil)
			defer p.Close(context.Background())
			l, err := p.Acquire(t.Context(), testSpec(1, "alpine"), net1)
			require.Error(t, err)
			assert.Nil(t, l)
			assert.Zero(t, rt.liveCount())
			assert.Equal(t, "remove c1", rt.log()[len(rt.log())-1])
			if op == "connect:n1" {
				assert.Contains(t, rt.log(), "disconnect:n1 c1")
			}
			// Capacity was returned.
			delete(rt.failOn, op)
			l, err = p.Acquire(t.Context(), testSpec(1, "alpine"), nil)
			require.NoError(t, err)
			assert.NotNil(t, l)
		})
	}
}

func TestCreateFailureReleasesCapacity(t *testing.T) {
	rt := newRuntime()
	rt.failOn["create"] = errors.New("no")
	p := testPool(rt, func(c *Config) { c.MaxSize = 1; c.PerImage = 1 })
	defer p.Close(context.Background())
	_, err := p.Acquire(t.Context(), testSpec(1, "alpine"), nil)
	require.Error(t, err)
	delete(rt.failOn, "create")
	l, err := p.Acquire(t.Context(), testSpec(1, "alpine"), nil)
	require.NoError(t, err)
	assert.NotNil(t, l)
}

func TestResetOrDetachFailureTaints(t *testing.T) {
	for _, op := range []string{"reset", "disconnect:n1"} {
		t.Run(op, func(t *testing.T) {
			rt := newRuntime()
			p := testPool(rt, nil)
			defer p.Close(context.Background())
			l, err := p.Acquire(t.Context(), testSpec(1, "alpine"), net1)
			require.NoError(t, err)
			rt.failOn[op] = errors.New("boom")
			require.Error(t, l.Release(t.Context(), true))
			assert.Zero(t, rt.liveCount())
			if op == "reset" {
				// Detach is still attempted before removal.
				assert.Contains(t, rt.log(), "disconnect:n1 c1")
			}
			delete(rt.failOn, op)
			l2, err := p.Acquire(t.Context(), testSpec(1, "alpine"), nil)
			require.NoError(t, err)
			assert.NotEqual(t, l.ID(), l2.ID())
		})
	}
}

func TestCanceledReleaseDoesNotCache(t *testing.T) {
	rt := newRuntime()
	p := testPool(rt, nil)
	defer p.Close(context.Background())
	ctx, cancel := context.WithCancel(t.Context())
	l, err := p.Acquire(ctx, testSpec(1, "alpine"), net1)
	require.NoError(t, err)
	cancel()
	require.NoError(t, l.Release(ctx, true))
	assert.Zero(t, rt.liveCount())
	assert.NotContains(t, rt.log(), "reset c1")
	assert.Contains(t, rt.log(), "disconnect:n1 c1")
}

func TestCancelDuringResetDoesNotCache(t *testing.T) {
	rt := newRuntime()
	p := testPool(rt, nil)
	defer p.Close(context.Background())
	ctx, cancel := context.WithCancel(t.Context())
	l, err := p.Acquire(ctx, testSpec(1, "alpine"), nil)
	require.NoError(t, err)
	rt2 := &cancelOnReset{fakeRuntime: rt, cancel: cancel}
	p.runtime = rt2
	require.NoError(t, l.Release(ctx, true))
	assert.Zero(t, rt.liveCount())
}

type cancelOnReset struct {
	*fakeRuntime
	cancel context.CancelFunc
}

func (r *cancelOnReset) Reset(ctx context.Context, id string) error {
	r.cancel()
	return r.fakeRuntime.Reset(ctx, id)
}

func TestAcquireCanceledBeforeStart(t *testing.T) {
	rt := newRuntime()
	p := testPool(rt, nil)
	defer p.Close(context.Background())
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	l, err := p.Acquire(ctx, testSpec(1, "alpine"), nil)
	require.ErrorIs(t, err, context.Canceled)
	assert.Nil(t, l)
	assert.Empty(t, rt.log())
}

func TestCapacity(t *testing.T) {
	rt := newRuntime()
	p := testPool(rt, func(c *Config) { c.MaxSize = 3; c.PerImage = 2 })
	defer p.Close(context.Background())
	ctx := t.Context()

	a, _ := p.Acquire(ctx, testSpec(1, "alpine"), nil)
	b, _ := p.Acquire(ctx, testSpec(2, "alpine"), nil)
	require.NotNil(t, a)
	require.NotNil(t, b)
	// Per-image cap counts leased entries and spans repositories.
	l, err := p.Acquire(ctx, testSpec(3, "alpine"), nil)
	require.NoError(t, err)
	assert.Nil(t, l)

	c, _ := p.Acquire(ctx, testSpec(1, "busybox"), nil)
	require.NotNil(t, c)
	// Global cap.
	l, err = p.Acquire(ctx, testSpec(2, "busybox"), nil)
	require.NoError(t, err)
	assert.Nil(t, l)

	// Idle entries still count; a matching key can reuse its slot.
	require.NoError(t, a.Release(ctx, true))
	l, err = p.Acquire(ctx, testSpec(3, "alpine"), nil)
	require.NoError(t, err)
	assert.Nil(t, l)
	l, err = p.Acquire(ctx, testSpec(1, "alpine"), nil)
	require.NoError(t, err)
	require.NotNil(t, l)
	assert.Equal(t, a.ID(), l.ID())

	// Removing frees capacity.
	require.NoError(t, b.Release(ctx, false))
	l, err = p.Acquire(ctx, testSpec(3, "alpine"), nil)
	require.NoError(t, err)
	assert.NotNil(t, l)
}

func TestConcurrentAcquireNeverExceedsCap(t *testing.T) {
	rt := newRuntime()
	p := testPool(rt, func(c *Config) { c.MaxSize = 3; c.PerImage = 3 })
	defer p.Close(context.Background())
	var wg sync.WaitGroup
	var mu sync.Mutex
	got := 0
	for i := range 40 {
		wg.Go(func() {
			l, err := p.Acquire(t.Context(), testSpec(int64(i+1), "alpine"), nil)
			assert.NoError(t, err)
			if l != nil {
				mu.Lock()
				got++
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	assert.Equal(t, 3, got)
	assert.Equal(t, 3, rt.liveCount())
}

func TestConcurrentSameKeyNeverSharesContainer(t *testing.T) {
	rt := newRuntime()
	p := testPool(rt, func(c *Config) { c.MaxSize = 8; c.PerImage = 8 })
	defer p.Close(context.Background())
	var wg sync.WaitGroup
	var mu sync.Mutex
	active := map[string]bool{}
	for range 16 {
		wg.Go(func() {
			for range 20 {
				l, err := p.Acquire(t.Context(), testSpec(1, "alpine"), nil)
				assert.NoError(t, err)
				if l == nil {
					continue
				}
				mu.Lock()
				assert.False(t, active[l.ID()], "container leased twice")
				active[l.ID()] = true
				mu.Unlock()
				mu.Lock()
				delete(active, l.ID())
				mu.Unlock()
				assert.NoError(t, l.Release(t.Context(), true))
			}
		})
	}
	wg.Wait()
}

func TestIdleTTLExpiresAutomatically(t *testing.T) {
	rt := newRuntime()
	p := testPool(rt, func(c *Config) { c.IdleTTL = 30 * time.Millisecond })
	defer p.Close(context.Background())
	l, err := p.Acquire(t.Context(), testSpec(1, "alpine"), nil)
	require.NoError(t, err)
	require.NoError(t, l.Release(t.Context(), true))
	assert.Eventually(t, func() bool { return rt.liveCount() == 0 }, 5*time.Second, 5*time.Millisecond)

	// Capacity is released by expiration.
	assert.Eventually(t, func() bool {
		p.mu.Lock()
		defer p.mu.Unlock()
		return len(p.entries) == 0
	}, 5*time.Second, 5*time.Millisecond)
}

func TestExpiredIdleIsNotReusedOnAcquire(t *testing.T) {
	rt := newRuntime()
	p := testPool(rt, nil)
	defer p.Close(context.Background())
	l, err := p.Acquire(t.Context(), testSpec(1, "alpine"), nil)
	require.NoError(t, err)
	require.NoError(t, l.Release(t.Context(), true))
	p.mu.Lock()
	for e := range p.entries {
		e.deadline = time.Now().Add(-time.Second)
	}
	p.mu.Unlock()

	l2, err := p.Acquire(t.Context(), testSpec(1, "alpine"), nil)
	require.NoError(t, err)
	require.NotNil(t, l2)
	assert.NotEqual(t, l.ID(), l2.ID())
	assert.Equal(t, 1, rt.removes[l.ID()])
}

func TestFailedRemovalKeepsCapacityAndRetries(t *testing.T) {
	rt := newRuntime()
	p := testPool(rt, func(c *Config) { c.MaxSize = 1; c.PerImage = 1; c.IdleTTL = 20 * time.Millisecond })
	defer p.Close(context.Background())
	l, err := p.Acquire(t.Context(), testSpec(1, "alpine"), nil)
	require.NoError(t, err)
	rt.failOn["remove"] = errors.New("busy")
	require.Error(t, l.Release(t.Context(), false))

	// The undeleted container still occupies the only slot and is never handed out.
	l2, err := p.Acquire(t.Context(), testSpec(1, "alpine"), nil)
	require.NoError(t, err)
	assert.Nil(t, l2)

	rt.mu.Lock()
	delete(rt.failOn, "remove")
	rt.mu.Unlock()
	assert.Eventually(t, func() bool { return rt.liveCount() == 0 }, 5*time.Second, 5*time.Millisecond)
	assert.Eventually(t, func() bool {
		l, err := p.Acquire(t.Context(), testSpec(1, "alpine"), nil)
		return err == nil && l != nil && l.ID() != "c1"
	}, 5*time.Second, 5*time.Millisecond)
}

func TestFailedRemovalRetriedByClose(t *testing.T) {
	rt := newRuntime()
	p := testPool(rt, nil)
	l, err := p.Acquire(t.Context(), testSpec(1, "alpine"), nil)
	require.NoError(t, err)
	rt.mu.Lock()
	rt.failOn["remove"] = errors.New("busy")
	rt.mu.Unlock()
	require.Error(t, l.Release(t.Context(), false))
	require.Error(t, p.Close(t.Context()))
	rt.mu.Lock()
	delete(rt.failOn, "remove")
	rt.mu.Unlock()
	require.NoError(t, p.Close(t.Context()))
	assert.Zero(t, rt.liveCount())
}

func TestWorkspaceScopeConsistency(t *testing.T) {
	rt := newRuntime()
	p := testPool(rt, func(c *Config) { c.MaxSize = 8; c.PerImage = 8 })
	defer p.Close(context.Background())
	ctx := t.Context()
	scoped := func(repo int64, scope, vol string) Spec {
		s := testSpec(repo, "alpine")
		s.Key.WorkspaceScope = scope
		s.Key.WorkspaceDir = "/w"
		s.WorkspaceVolume = vol
		return s
	}
	a, err := p.Acquire(ctx, scoped(1, "t1", "vol1"), nil)
	require.NoError(t, err)
	require.NotNil(t, a)
	for _, s := range []Spec{
		scoped(1, "t1", "vol2"), // scope with another volume
		scoped(1, "t2", "vol1"), // volume in another scope
		scoped(2, "t1", "vol1"), // scope with another repo
	} {
		l, err := p.Acquire(ctx, s, nil)
		require.NoError(t, err)
		assert.Nil(t, l, "%+v", s)
	}
	require.NoError(t, a.Release(ctx, true))
	b, err := p.Acquire(ctx, scoped(1, "t1", "vol1"), nil)
	require.NoError(t, err)
	assert.Equal(t, a.ID(), b.ID())
}

func TestEvictScope(t *testing.T) {
	rt := newRuntime()
	p := testPool(rt, func(c *Config) { c.MaxSize = 8; c.PerImage = 8 })
	defer p.Close(context.Background())
	ctx := t.Context()
	scoped := func(scope, vol string) Spec {
		s := testSpec(1, "alpine")
		s.Key.WorkspaceScope = scope
		s.Key.WorkspaceDir = "/w"
		s.WorkspaceVolume = vol
		return s
	}
	idle, _ := p.Acquire(ctx, scoped("t1", "v1"), net1)
	leased, _ := p.Acquire(ctx, scoped("t1", "v1"), nil)
	other, _ := p.Acquire(ctx, scoped("t2", "v2"), nil)
	free, _ := p.Acquire(ctx, testSpec(1, "alpine"), nil)
	require.NoError(t, idle.Release(ctx, true))

	require.NoError(t, p.EvictScope(ctx, "t1"))
	assert.Equal(t, 2, rt.liveCount())
	assert.Equal(t, 1, rt.removes[idle.ID()])
	assert.Equal(t, 1, rt.removes[leased.ID()])
	assert.Zero(t, rt.removes[other.ID()])
	assert.Zero(t, rt.removes[free.ID()])

	// A late release after eviction does not touch the removed container.
	before := len(rt.log())
	require.NoError(t, leased.Release(ctx, true))
	assert.Len(t, rt.log(), before)
	require.NoError(t, p.EvictScope(ctx, ""))
}

func TestCloseDrainsAndRejects(t *testing.T) {
	rt := newRuntime()
	p := testPool(rt, nil)
	ctx := t.Context()
	idle, _ := p.Acquire(ctx, testSpec(1, "alpine"), net1)
	active, _ := p.Acquire(ctx, testSpec(2, "alpine"), nil)
	require.NoError(t, idle.Release(ctx, true))

	require.NoError(t, p.Close(ctx))
	require.NoError(t, p.Close(ctx))
	assert.Zero(t, rt.liveCount())
	l, err := p.Acquire(ctx, testSpec(1, "alpine"), nil)
	require.NoError(t, err)
	assert.Nil(t, l)
	require.NoError(t, active.Release(ctx, true))
	assert.Equal(t, 1, rt.removes[active.ID()])
}

func TestCloseWaitsForInFlightAcquire(t *testing.T) {
	rt := newRuntime()
	gate := &gatedStart{fakeRuntime: rt, entered: make(chan struct{}), proceed: make(chan struct{})}
	p := testPool(gate, nil)
	type result struct {
		l   *Lease
		err error
	}
	res := make(chan result, 1)
	go func() {
		l, err := p.Acquire(t.Context(), testSpec(1, "alpine"), nil)
		res <- result{l, err}
	}()
	<-gate.entered

	closed := make(chan error, 1)
	go func() { closed <- p.Close(t.Context()) }()
	select {
	case <-closed:
		t.Fatal("Close returned while an acquire was in flight")
	case <-time.After(50 * time.Millisecond):
	}
	close(gate.proceed)
	r := <-res
	assert.Nil(t, r.l)
	require.NoError(t, <-closed)
	assert.Zero(t, rt.liveCount())
}

type gatedStart struct {
	*fakeRuntime
	entered chan struct{}
	proceed chan struct{}
}

func (g *gatedStart) Start(ctx context.Context, id string) error {
	close(g.entered)
	<-g.proceed
	return g.fakeRuntime.Start(ctx, id)
}

func TestCloseHonorsContext(t *testing.T) {
	rt := newRuntime()
	p := testPool(rt, nil)
	l, err := p.Acquire(t.Context(), testSpec(1, "alpine"), nil)
	require.NoError(t, err)
	require.NoError(t, l.Release(t.Context(), true))
	rt.block = make(chan struct{})
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	require.Error(t, p.Close(ctx))
	// The failed removal is retained and retried.
	rt.block = nil
	require.NoError(t, p.Close(t.Context()))
	assert.Zero(t, rt.liveCount())
}
