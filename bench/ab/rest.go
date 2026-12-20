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

package ab

import (
	"context"
	"errors"
	"time"

	"github.com/wsoltysiak-byte/cheetah/v3/bench/rest"
)

// RESTExecutor triggers manual pipelines on an external Cheetah server. Each
// arm's repo must be activated with the arm's fixture as its config file.
type RESTExecutor struct {
	Client *rest.Client
	Poll   time.Duration
	// Reset empties the arm's builder cache before a cold run. The server
	// cannot do this, so it is supplied by the operator.
	Reset func(context.Context, Request) error
}

func (e RESTExecutor) Prepare(ctx context.Context, req Request) error {
	if e.Reset == nil {
		return errors.New("no cache reset configured for cold runs")
	}
	return e.Reset(ctx, req)
}

// Run measures client latency from the trigger request until polling sees a
// terminal state, as cheetah-bench does.
func (e RESTExecutor) Run(ctx context.Context, req Request) (Sample, error) {
	var stats rest.Stats
	start := time.Now()
	p, err := e.Client.Trigger(ctx, &stats, req.RepoID, req.Branch, map[string]string{
		"CHEETAH_BENCH_AB_ARM":   string(req.Arm),
		"CHEETAH_BENCH_AB_PHASE": string(req.Phase),
	})
	if err != nil {
		return Sample{}, err
	}
	p, err = e.Client.Wait(ctx, &stats, req.RepoID, p.Number, e.Poll)
	if err != nil {
		return Sample{}, err
	}
	return Sample{Duration: time.Since(start), PipelineNumber: p.Number, Commit: p.Commit, Status: string(p.Status)}, nil
}
