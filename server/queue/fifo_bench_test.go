// Copyright 2026 Woodpecker Authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package queue

import (
	"container/list"
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"github.com/wsoltysiak-byte/cheetah/v3/server/model"
)

// BenchmarkQueueDispatch isolates one locked assignment on a fixed backlog,
// including any per-tick concurrency index construction but not task removal.
func BenchmarkQueueDispatch(b *testing.B) {
	benchmarkDisableDebugLogs(b)
	for _, shape := range []string{"unfiltered", "labels-tail", "saturated-prefix"} {
		for _, size := range []int{64, 512, 2048} {
			b.Run(fmt.Sprintf("%s/%d", shape, size), func(b *testing.B) {
				q, filter, want := benchmarkQueueBacklog(b, shape, size)
				w := &worker{filter: filter}
				q.workers[w] = struct{}{}
				b.ReportAllocs()
				for b.Loop() {
					q.Lock()
					element, gotWorker := q.assignToWorker(&concurrencyIndex{queue: q})
					q.Unlock()
					if element == nil || element.Value != want || gotWorker != w {
						b.Fatal("assigned the wrong task or worker")
					}
				}
			})
		}
	}
}

// BenchmarkQueuePoll measures actual Poll, Done and PushAtOnce cycles, with a
// fixed backlog rather than a queue that drains during the timed loop. The
// mixed case overlaps each push with the poll and completion on a second
// goroutine. All cases use the production scheduler's event-driven wake path.
func BenchmarkQueuePoll(b *testing.B) {
	benchmarkDisableDebugLogs(b)
	for _, shape := range []string{"unfiltered", "labels-tail", "saturated-prefix", "mixed-push-poll"} {
		for _, size := range []int{64, 512, 2048} {
			b.Run(fmt.Sprintf("%s/%d", shape, size), func(b *testing.B) {
				q, filter, want := benchmarkQueueBacklog(b, shape, size)
				if shape == "unfiltered" {
					want = nil // This case rotates through the entire queue.
				}
				ctx, cancel := context.WithCancelCause(b.Context())
				q.ctx = ctx
				stopped := make(chan struct{})
				go func() {
					defer close(stopped)
					q.process()
				}()
				b.Cleanup(func() {
					cancel(nil)
					<-stopped
				})

				mixed := shape == "mixed-push-poll"
				var push chan *model.Task
				var pushed chan error
				spare := &model.Task{ID: "spare"}
				if mixed {
					push = make(chan *model.Task, 1)
					pushed = make(chan error, 1)
					producerStopped := make(chan struct{})
					go func() {
						defer close(producerStopped)
						for task := range push {
							pushed <- q.PushAtOnce(ctx, []*model.Task{task})
						}
					}()
					b.Cleanup(func() {
						close(push)
						<-producerStopped
					})
				}

				b.ReportAllocs()
				for b.Loop() {
					if mixed {
						push <- spare
					}
					task, err := q.Poll(ctx, 1, filter)
					if err != nil {
						b.Fatal(err)
					}
					if want != nil && task != want {
						b.Fatalf("got task %s, want %s", task.ID, want.ID)
					}
					if err := q.Done(ctx, task.ID, model.StatusSuccess); err != nil {
						b.Fatal(err)
					}
					task.AgentID = 0 // PushAtOnce must enqueue, not restore a lease.
					if mixed {
						if err := <-pushed; err != nil {
							b.Fatal(err)
						}
						spare = task
					} else if err := q.PushAtOnce(ctx, []*model.Task{task}); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}

func benchmarkQueueBacklog(b *testing.B, shape string, size int) (q *fifo, filter func(*model.Task) (bool, int), want *model.Task) {
	b.Helper()
	q = &fifo{
		pending:       list.New(),
		waitingOnDeps: list.New(),
		running:       make(map[string]*entry),
		workers:       make(map[*worker]struct{}),
		extension:     time.Hour,
		wakeCh:        make(chan struct{}, 1),
	}
	filter = filterFnTrue
	var groups [8]string
	running := 0
	if shape == "saturated-prefix" {
		running = len(groups)
	}
	// The first size tasks are pending; the remaining tasks restore one lease per group.
	tasks := make([]*model.Task, size+running)
	for i := range running {
		groups[i] = fmt.Sprintf("group-%d", i)
		tasks[size+i] = &model.Task{ID: groups[i], ConcurrencyGroup: groups[i], AgentID: 2}
	}

	otherLabels := map[string]string{"platform": "other"}
	matchLabels := map[string]string{"platform": "linux"}
	for i := range size {
		tasks[i] = &model.Task{ID: fmt.Sprintf("task-%d", i), PipelineID: int64(i + 1), Created: int64(i + 1)}
		switch shape {
		case "labels-tail":
			tasks[i].Labels = otherLabels
		case "saturated-prefix":
			tasks[i].ConcurrencyGroup = groups[i%len(groups)]
			tasks[i].ConcurrencyLimit = 1
		}
	}
	switch shape {
	case "unfiltered":
		want = tasks[0]
	case "labels-tail":
		want = tasks[size-1]
		want.Labels = matchLabels
		filter = func(task *model.Task) (bool, int) { return task.Labels["platform"] == "linux", 10 }
	case "saturated-prefix":
		want = tasks[size-1]
		want.ConcurrencyGroup = ""
		want.ConcurrencyLimit = 0
	}
	if err := q.PushAtOnce(b.Context(), tasks); err != nil {
		b.Fatal(err)
	}
	return q, filter, want
}

func benchmarkDisableDebugLogs(b *testing.B) {
	level := zerolog.GlobalLevel()
	zerolog.SetGlobalLevel(zerolog.InfoLevel)
	b.Cleanup(func() { zerolog.SetGlobalLevel(level) })
}

// BenchmarkFilterWaiting measures steady-state filtering, including its own
// allocations, without fixture construction or the scheduler's timer.
func BenchmarkFilterWaiting(b *testing.B) {
	for _, shape := range []string{"independent", "running-fanout", "chain", "mixed"} {
		for _, size := range []int{100, 1000, 10000} {
			b.Run(fmt.Sprintf("%s/%d", shape, size), func(b *testing.B) {
				q := &fifo{
					pending:       list.New(),
					waitingOnDeps: list.New(),
					running:       make(map[string]*entry),
				}
				q.running["root"] = &entry{item: &model.Task{ID: "root"}}
				ready := 0
				for i := range size {
					task := &model.Task{ID: fmt.Sprintf("task-%d", i)}
					switch shape {
					case "running-fanout":
						task.Dependencies = []string{"root"}
					case "chain":
						if i > 0 {
							task.Dependencies = []string{fmt.Sprintf("task-%d", i-1)}
						}
					case "mixed":
						if i%2 != 0 {
							task.Dependencies = []string{"root"}
						}
					}
					if len(task.Dependencies) == 0 {
						ready++
					}
					q.pending.PushBack(task)
				}
				q.filterWaiting()
				b.ReportAllocs()
				for b.Loop() {
					q.filterWaiting()
				}
				if q.pending.Len() != ready || q.waitingOnDeps.Len() != size-ready {
					b.Fatal("filtering changed the steady-state partition")
				}
			})
		}
	}
}

// BenchmarkAssignToWorker measures one scheduling attempt, including index
// construction, on backlogs blocked by labels, reservations, or running slots.
func BenchmarkAssignToWorker(b *testing.B) {
	for _, shape := range []string{"unmatched", "reserved", "unlimited", "many-groups", "same-pipeline", "running-full", "no-workers", "shuffled"} {
		for _, size := range []int{100, 1000, 10000} {
			b.Run(fmt.Sprintf("%s/%d", shape, size), func(b *testing.B) {
				matched := shape == "reserved"
				q := &fifo{
					pending:       list.New(),
					waitingOnDeps: list.New(),
					running:       make(map[string]*entry),
					workers:       make(map[*worker]struct{}),
				}
				q.workers[&worker{filter: func(*model.Task) (bool, int) { return matched, 1 }}] = struct{}{}
				if shape == "unmatched" || shape == "reserved" {
					q.waitingOnDeps.PushBack(&model.Task{ID: "early", ConcurrencyGroup: "deploy", ConcurrencyLimit: 1})
				}
				if shape == "running-full" {
					q.running["active"] = &entry{item: &model.Task{ID: "active", ConcurrencyGroup: "deploy"}}
				}
				if shape == "no-workers" {
					clear(q.workers)
				}
				for i := range size {
					task := &model.Task{
						ID:               fmt.Sprintf("task-%d", i),
						PipelineID:       int64(i + 1),
						Created:          int64(i + 1),
						ConcurrencyGroup: "deploy",
						ConcurrencyLimit: 1,
					}
					switch shape {
					case "unlimited":
						task.ConcurrencyLimit = 0
					case "many-groups":
						task.ConcurrencyGroup = fmt.Sprintf("group-%d", i%32)
					case "same-pipeline":
						task.PipelineID = 1
					case "shuffled":
						// Coprime to every fixture size: a deterministic permutation
						// exercises sorting rather than an already ordered backlog.
						task.Created = int64((i*7919)%size + 1)
					}
					q.pending.PushBack(task)
				}
				b.ReportAllocs()
				for b.Loop() {
					if element, _ := q.assignToWorker(&concurrencyIndex{queue: q}); element != nil {
						b.Fatal("the backlog must stay blocked")
					}
				}
			})
		}
	}
}

// BenchmarkScheduleReady includes index construction and all starts in a tick.
// Fixture restoration is excluded, but assignment/removal/running-entry costs
// are timed.
func BenchmarkScheduleReady(b *testing.B) {
	benchmarkDisableDebugLogs(b)
	for _, limited := range []bool{false, true} {
		for _, size := range []int{100, 1000, 10000} {
			b.Run(fmt.Sprintf("limited=%t/%d", limited, size), func(b *testing.B) {
				q := &fifo{
					pending: list.New(), waitingOnDeps: list.New(),
					running: make(map[string]*entry), workers: make(map[*worker]struct{}),
				}
				tasks := make([]*model.Task, size)
				for i := range tasks {
					tasks[i] = &model.Task{ID: fmt.Sprintf("task-%d", i), PipelineID: int64(i), Created: int64(i)}
					if limited {
						tasks[i].ConcurrencyGroup = fmt.Sprintf("group-%d", i%8)
						tasks[i].ConcurrencyLimit = 8
					}
				}
				workers := make([]*worker, 64)
				for i := range workers {
					workers[i] = &worker{filter: filterFnTrue}
				}
				b.ReportAllocs()
				for b.Loop() {
					b.StopTimer()
					q.pending.Init()
					clear(q.running)
					clear(q.workers)
					for _, task := range tasks {
						q.pending.PushBack(task)
					}
					for _, worker := range workers {
						q.workers[worker] = struct{}{}
					}
					b.StartTimer()
					index := &concurrencyIndex{queue: q}
					assigned := 0
					for {
						element, worker := q.assignToWorker(index)
						if element == nil {
							break
						}
						task, _ := element.Value.(*model.Task)
						index.start(task)
						q.pending.Remove(element)
						delete(q.workers, worker)
						q.running[task.ID] = &entry{item: task, done: make(chan bool)}
						assigned++
					}
					if assigned != len(workers) {
						b.Fatalf("assigned %d tasks, want %d", assigned, len(workers))
					}
				}
			})
		}
	}
}
