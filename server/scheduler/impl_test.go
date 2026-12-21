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

package scheduler

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/oklog/ulid/v2"
	"github.com/stretchr/testify/require"
	pipeline_errors "github.com/wsoltysiak-byte/cheetah/v3/pipeline/errors"
	"github.com/wsoltysiak-byte/cheetah/v3/server/model"
	"github.com/wsoltysiak-byte/cheetah/v3/server/pubsub"
	"github.com/wsoltysiak-byte/cheetah/v3/server/pubsub/memory"
)

type recordingEventPublisher struct {
	pubsub.PubSub
	publishes int
}

func (p *recordingEventPublisher) Publish(ctx context.Context, topics pubsub.Topics, message pubsub.Message) error {
	p.publishes++
	return p.PubSub.Publish(ctx, topics, message)
}

func TestPublishPipelineEvent(t *testing.T) {
	broker := memory.New()
	publisher := &recordingEventPublisher{PubSub: broker}
	checker, ok := broker.(pubsub.SubscriberChecker)
	require.True(t, ok, "the memory broker must report subscribers")
	ctx := t.Context()
	sched := NewScheduler(ctx, nil, nil, struct {
		*recordingEventPublisher
		pubsub.SubscriberChecker
	}{publisher, checker})
	repo := &model.Repo{ID: 42, Visibility: model.VisibilityPrivate}
	pipeline := &model.Pipeline{ID: 123, Status: model.StatusRunning}
	// JSON rejects channels. The event is only marshaled when it may be delivered.
	invalid := &model.Pipeline{Errors: []*pipeline_errors.PipelineError{{Data: make(chan struct{})}}}
	require.NoError(t, sched.PublishPipelineEvent(ctx, repo, invalid))
	require.NoError(t, sched.PublishPipelineEvent(ctx, repo, pipeline))
	require.Zero(t, publisher.publishes)

	subCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	messages := make(chan pubsub.Message, 1)
	closed := make(chan error, 1)
	go func() {
		closed <- sched.Subscribe(subCtx, pubsub.Topics{pubsub.GetRepoTopic(repo): {}}, func(message pubsub.Message) {
			select {
			case messages <- message:
			case <-subCtx.Done():
			}
		})
	}()
	require.Eventually(t, checker.HasSubscribers, time.Second, time.Millisecond)

	var unsupported *json.UnsupportedTypeError
	require.ErrorAs(t, sched.PublishPipelineEvent(ctx, repo, invalid), &unsupported)
	require.NoError(t, sched.PublishPipelineEvent(ctx, repo, pipeline))
	select {
	case message := <-messages:
		_, err := ulid.ParseStrict(message.ID)
		require.NoError(t, err)
		var event model.Event
		require.NoError(t, json.Unmarshal(message.Data, &event))
		require.Equal(t, repo.ID, event.Repo.ID)
		require.Equal(t, pipeline.ID, event.Pipeline.ID)
		require.Equal(t, pipeline.Status, event.Pipeline.Status)
	case <-time.After(time.Second):
		t.Fatal("subscriber did not receive the pipeline event")
	}

	cancel(nil)
	require.NoError(t, <-closed)
	require.NoError(t, sched.PublishPipelineEvent(ctx, repo, pipeline))
	require.Equal(t, 1, publisher.publishes)

	// Providers without the optional check retain the original behavior.
	legacy := NewScheduler(ctx, nil, nil, publisher)
	require.NoError(t, legacy.PublishPipelineEvent(ctx, repo, pipeline))
	require.Equal(t, 2, publisher.publishes)
}
