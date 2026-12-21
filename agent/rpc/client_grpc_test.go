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

package rpc

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cenkalti/backoff/v7"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wsoltysiak-byte/cheetah/v3/rpc"
	"github.com/wsoltysiak-byte/cheetah/v3/rpc/proto"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestSetConnectionRetryTimeout(t *testing.T) {
	tc := []struct {
		name    string
		timeout time.Duration
	}{
		{"finite", 5 * time.Minute},
		{"zero means infinite", 0},
	}

	for _, c := range tc {
		t.Run(c.name, func(t *testing.T) {
			cl := &client{}
			SetConnectionRetryTimeout(c.timeout)(cl)
			assert.Equal(t, c.timeout, cl.connectionRetryTimeout)
		})
	}
}

func TestIsConnected(t *testing.T) {
	cl := &client{conn: newTestConn(t)}
	defer cl.conn.Close()

	t.Run("idle connection reports connected", func(t *testing.T) {
		assert.True(t, cl.IsConnected())
	})

	t.Run("closed connection reports not connected", func(t *testing.T) {
		assert.NoError(t, cl.conn.Close())
		assert.False(t, cl.IsConnected())
	})
}

func TestClassifyRPCErrUnauthenticatedIsRetryable(t *testing.T) {
	t.Parallel()

	err := status.Error(codes.Unauthenticated, "expired token")
	classified := classifyRPCErr(t.Context(), err)

	assert.Equal(t, codes.Unauthenticated, status.Code(classified))
	assert.False(t, errors.Is(classified, backoff.ErrPermanent))
}

func TestRetryRPCUnauthenticatedHonorsFiniteTimeout(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	c := &client{connectionRetryTimeout: time.Nanosecond}
	var attempts int

	_, err := retryRPC(ctx, c, "test", func() (struct{}, error) {
		attempts++
		return struct{}{}, classifyRPCErr(ctx, status.Error(codes.Unauthenticated, "expired token"))
	})

	require.Error(t, err)
	assert.ErrorIs(t, err, backoff.ErrMaxElapsedTime)
	assert.Equal(t, 1, attempts)
}

func TestRetryRPCUnauthenticatedRetriesUntilContextCancellation(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	c := &client{connectionRetryTimeout: 0}
	var attempts int

	_, err := retryRPC(ctx, c, "test", func() (struct{}, error) {
		attempts++
		if attempts == 3 {
			cancel(nil)
		}
		return struct{}{}, classifyRPCErr(ctx, status.Error(codes.Unauthenticated, "expired token"))
	})

	require.NoError(t, err)
	assert.Equal(t, 3, attempts)
}

type logRecorderClient struct {
	proto.CheetahClient

	beforeLog func(context.Context)
	statusRPC chan struct{}
	mu        sync.Mutex
	batches   int
	lines     []int32
}

func (l *logRecorderClient) Log(ctx context.Context, in *proto.LogRequest, _ ...grpc.CallOption) (*proto.Empty, error) {
	if l.beforeLog != nil {
		l.beforeLog(ctx)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.batches++
	for _, entry := range in.GetLogEntries() {
		l.lines = append(l.lines, entry.GetLine())
	}
	return &proto.Empty{}, ctx.Err()
}

func (l *logRecorderClient) Update(context.Context, *proto.UpdateRequest, ...grpc.CallOption) (*proto.Empty, error) {
	l.statusRPC <- struct{}{}
	return &proto.Empty{}, nil
}

func (l *logRecorderClient) Done(context.Context, *proto.DoneRequest, ...grpc.CallOption) (*proto.Empty, error) {
	l.statusRPC <- struct{}{}
	return &proto.Empty{}, nil
}

// sent returns the number of Log calls and the total number of entries sent.
func (l *logRecorderClient) sent() (batches, entries int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.batches, len(l.lines)
}

func TestTerminalRPCFlushesLogs(t *testing.T) {
	for _, tc := range []struct {
		name   string
		finish func(*client, context.Context) error
	}{
		{"step", func(c *client, ctx context.Context) error {
			return c.Update(ctx, "workflow", rpc.StepState{StepUUID: "step", Exited: true, Finished: 1})
		}},
		{"workflow", func(c *client, ctx context.Context) error {
			return c.Done(ctx, "workflow", rpc.WorkflowState{Finished: 1})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn := newTestConn(t)
			defer conn.Close()

			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancelCause(t.Context())
				defer cancel(nil)

				releaseLog := make(chan struct{})
				recorder := &logRecorderClient{
					beforeLog: func(context.Context) { <-releaseLog },
					statusRPC: make(chan struct{}, 1),
				}
				c := &client{conn: conn, client: recorder, logEntryBufferSize: 4}
				c.startLogWorker(ctx)

				c.EnqueueLog(&rpc.LogEntry{StepUUID: "step", Line: 1})
				synctest.Wait() // The worker has buffered a line, but the idle timer has not fired.

				c.EnqueueLog(&rpc.LogEntry{StepUUID: "step", Line: 2})
				c.EnqueueLog(&rpc.LogEntry{StepUUID: "step", Line: 3})
				finished := make(chan error, 1)
				start := time.Now()
				go func() { finished <- tc.finish(c, ctx) }()

				synctest.Wait()
				assert.Empty(t, recorder.statusRPC, "terminal RPC must wait for the log RPC")
				assert.Empty(t, finished)
				close(releaseLog)

				require.NoError(t, <-finished)
				synctest.Wait()
				assert.Len(t, recorder.statusRPC, 1)
				assert.Equal(t, []int32{1, 2, 3}, recorder.lines)
				assert.Equal(t, start, time.Now(), "flush must not wait for either timer")
			})
		})
	}
}

func TestConcurrentLogFlushesCoalesce(t *testing.T) {
	const steps = 32
	for _, tc := range []struct {
		name      string
		entrySize int
		batches   int
	}{
		{name: "one batch", batches: 1},
		{name: "full batches and a tail", entrySize: maxLogBatchSize / 10, batches: 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancelCause(t.Context())
				defer cancel(nil)

				// Hold the initial RPC so all producers have time to enqueue
				// their entries and flush markers before the worker can drain.
				initial, coalesced := make(chan struct{}), make(chan struct{})
				gates := []chan struct{}{initial, coalesced}
				recorder := &logRecorderClient{beforeLog: func(ctx context.Context) {
					if len(gates) > 0 {
						gate := gates[0]
						gates = gates[1:]
						select {
						case <-gate:
						case <-ctx.Done():
						}
					}
				}}
				c := &client{client: recorder, logEntryBufferSize: 2 * steps}
				c.startLogWorker(ctx)

				c.EnqueueLog(&rpc.LogEntry{StepUUID: "initial"})
				go c.flushLogs(ctx)
				synctest.Wait()

				data := make([]byte, tc.entrySize)
				finished := make(chan struct{}, steps)
				for i := 1; i <= steps; i++ {
					go func() {
						c.EnqueueLog(&rpc.LogEntry{StepUUID: strconv.Itoa(i), Line: i, Data: data})
						c.flushLogs(ctx)

						recorder.mu.Lock()
						assert.Contains(t, recorder.lines, int32(i), "flush returned before its entry was sent")
						recorder.mu.Unlock()
						finished <- struct{}{}
					}()
				}
				synctest.Wait()
				close(initial)
				synctest.Wait()
				assert.Empty(t, finished, "flushes should wait for the coalesced upload")
				close(coalesced)

				for range steps {
					<-finished
				}
				batches, entries := recorder.sent()
				assert.Equal(t, tc.batches+1, batches, "includes the initial RPC")
				assert.Equal(t, steps+1, entries)
			})
		})
	}
}

func TestProcessLogsFlushesAfterIdle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancelCause(t.Context())
		defer cancel(nil)

		recorder := &logRecorderClient{}
		c := &client{client: recorder}
		c.startLogWorker(ctx)

		c.EnqueueLog(&rpc.LogEntry{StepUUID: "step", Line: 1})
		time.Sleep(logIdleFlushDelay / 2)
		c.EnqueueLog(&rpc.LogEntry{StepUUID: "step", Line: 2})
		time.Sleep(logIdleFlushDelay / 2)
		synctest.Wait()
		batches, entries := recorder.sent()
		assert.Zero(t, batches, "the second entry should reset the idle timer")
		assert.Zero(t, entries)

		time.Sleep(logIdleFlushDelay / 2)
		synctest.Wait()
		batches, entries = recorder.sent()
		assert.Equal(t, 1, batches)
		assert.Equal(t, 2, entries)
	})
}

func TestFlushLogsCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, stopWorker := context.WithCancelCause(t.Context())
		defer stopWorker(nil)
		flushCtx, stopFlush := context.WithCancelCause(ctx)
		defer stopFlush(nil)

		recorder := &logRecorderClient{
			beforeLog: func(ctx context.Context) { <-ctx.Done() },
		}
		c := &client{client: recorder, logEntryBufferSize: 1}
		c.startLogWorker(ctx)

		// Trigger a log RPC and keep it in flight while other goroutines
		// try to enqueue and flush. The caller's cancellation must not
		// stop the worker or require the upload to unblock first.
		c.EnqueueLog(&rpc.LogEntry{StepUUID: "step", Line: 1})
		initialFlush := make(chan struct{})
		go func() {
			c.flushLogs(flushCtx)
			close(initialFlush)
		}()
		synctest.Wait()

		c.EnqueueLog(&rpc.LogEntry{StepUUID: "step", Line: 2})
		var pending sync.WaitGroup
		for i := range 8 {
			pending.Go(func() { c.EnqueueLog(&rpc.LogEntry{StepUUID: "step", Line: i + 3}) })
			pending.Go(func() { c.flushLogs(t.Context()) })
		}
		blockedFlush := make(chan struct{})
		pending.Go(func() {
			c.flushLogs(flushCtx)
			close(blockedFlush)
		})
		synctest.Wait()

		stopFlush(nil)
		synctest.Wait()
		select {
		case <-initialFlush:
		default:
			t.Error("canceled flush still waiting for the log RPC")
		}
		select {
		case <-blockedFlush:
		default:
			t.Error("canceled flush still waiting to enqueue")
		}

		stopWorker(nil)
		pending.Wait()
	})
}

func TestProcessLogsFlushesContinuousStream(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancelCause(t.Context())
		defer cancel(nil)

		recorder := &logRecorderClient{}
		c := &client{client: recorder, logEntryBufferSize: 10}
		c.startLogWorker(ctx)

		// Keep the stream busier than the idle timeout for over two periods.
		const interval = logIdleFlushDelay / 2
		const total = int(2*maxLogFlushPeriod/interval) + 1
		for i := range total {
			c.EnqueueLog(&rpc.LogEntry{StepUUID: "step", Line: i, Data: []byte("line")})
			time.Sleep(interval)
			synctest.Wait()
		}

		// While output is still streaming, logs must have been flushed
		// periodically instead of being held back until the stream goes quiet.
		batches, entries := recorder.sent()
		assert.Equal(t, 2, batches)
		assert.GreaterOrEqual(t, entries, total-1)

		// Once the stream is idle everything must be delivered.
		time.Sleep(logIdleFlushDelay)
		synctest.Wait()
		_, entries = recorder.sent()
		assert.Equal(t, total, entries)

		cancel(nil)
		synctest.Wait()
	})
}

func newTestWindow(window time.Duration) *failureWindowBackOff {
	b := newFailureWindowBackOff(window)
	b.BackOff = backoff.NewConstantBackOff(time.Millisecond)
	return b
}

// failAfter runs a failing attempt that lasts d.
func failAfter(b *failureWindowBackOff, d time.Duration) {
	started := time.Now()
	time.Sleep(d)
	b.attemptFailed(started)
}

func TestFailureWindowBackOff(t *testing.T) {
	t.Parallel()

	t.Run("stops once the window elapsed since the first failure", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			b := newTestWindow(time.Minute)
			failAfter(b, 0)
			assert.Equal(t, time.Millisecond, b.NextBackOff())
			time.Sleep(59 * time.Second)
			assert.Equal(t, time.Millisecond, b.NextBackOff())
			time.Sleep(2 * time.Second)
			assert.Equal(t, backoff.Stop, b.NextBackOff())
		})
	})

	t.Run("reset starts over", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			b := newTestWindow(time.Minute)
			failAfter(b, 0)
			time.Sleep(2 * time.Minute)
			assert.Equal(t, backoff.Stop, b.NextBackOff())
			b.Reset()
			assert.Equal(t, time.Millisecond, b.NextBackOff())
		})
	})

	t.Run("an attempt that outlived the window starts a new streak", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			b := newTestWindow(time.Minute)
			failAfter(b, 0)
			failAfter(b, 3*time.Hour)
			assert.Equal(t, time.Millisecond, b.NextBackOff())
			failAfter(b, 30*time.Second)
			assert.Equal(t, time.Millisecond, b.NextBackOff())
			failAfter(b, 31*time.Second)
			assert.Equal(t, backoff.Stop, b.NextBackOff(), "new streak is bounded by the window too")
		})
	})

	t.Run("zero window never stops", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			b := newTestWindow(0)
			failAfter(b, 0)
			time.Sleep(24 * time.Hour)
			assert.Equal(t, time.Millisecond, b.NextBackOff())
		})
	})
}

func TestRetryRPCWindowStartsAtFirstFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := &client{connectionRetryTimeout: time.Minute}
		var attempts int

		_, err := retryRPC(t.Context(), c, "test", func() (struct{}, error) {
			attempts++
			if attempts == 1 {
				time.Sleep(5 * time.Minute) // long poll
				return struct{}{}, classifyRPCErr(t.Context(), status.Error(codes.Unavailable, "server restarting"))
			}
			return struct{}{}, nil
		})

		require.NoError(t, err)
		assert.Equal(t, 2, attempts)
	})
}

func TestRetryRPCLongAttemptStartsNewFailureStreak(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := &client{connectionRetryTimeout: time.Minute}
		var attempts int

		_, err := retryRPC(t.Context(), c, "test", func() (struct{}, error) {
			attempts++
			switch attempts {
			case 1:
				return struct{}{}, classifyRPCErr(t.Context(), status.Error(codes.Unavailable, "server restarting"))
			case 2:
				time.Sleep(5 * time.Minute) // reconnected long poll
				return struct{}{}, classifyRPCErr(t.Context(), status.Error(codes.Unavailable, "server restarting again"))
			default:
				return struct{}{}, nil
			}
		})

		require.NoError(t, err)
		assert.Equal(t, 3, attempts)
	})
}

func TestRetryRPCGivesUpAfterWindow(t *testing.T) {
	t.Parallel()

	const window = time.Minute
	tc := []struct {
		name               string
		err                error
		classify           bool
		firstAttempt       time.Duration
		wantConnectionLost bool
	}{
		// the guard error is returned by the operations as-is
		{"not connected guard", errNotConnected, false, 0, true},
		{"transport unavailable", status.Error(codes.Unavailable, "connection refused"), true, 0, false},
		{"unauthenticated", status.Error(codes.Unauthenticated, "expired token"), true, 0, false},
		{"after a long poll", status.Error(codes.Unavailable, "connection refused"), true, 5 * time.Minute, false},
	}

	for _, tt := range tc {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				c := &client{connectionRetryTimeout: window}
				var attempts int
				var firstFailure time.Time

				_, err := retryRPC(t.Context(), c, "test", func() (struct{}, error) {
					attempts++
					if attempts == 1 {
						time.Sleep(tt.firstAttempt)
						firstFailure = time.Now()
					}
					if tt.classify {
						return struct{}{}, classifyRPCErr(t.Context(), tt.err)
					}
					return struct{}{}, tt.err
				})

				require.Error(t, err)
				assert.Greater(t, attempts, 1, "must retry before giving up")
				assert.LessOrEqual(t, time.Since(firstFailure), window)
				// next backoff is at most 10s plus 50% jitter
				assert.Greater(t, time.Since(firstFailure), window-15*time.Second, "must not give up early")
				if tt.wantConnectionLost {
					assert.ErrorIs(t, err, ErrConnectionLost)
				} else {
					assert.ErrorIs(t, err, backoff.ErrMaxElapsedTime)
					assert.NotErrorIs(t, err, ErrConnectionLost)
				}
			})
		})
	}
}
