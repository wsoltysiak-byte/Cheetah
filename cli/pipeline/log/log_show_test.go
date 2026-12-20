// Copyright 2026 Cheetah Authors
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

package log

import (
	"bytes"
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v3"

	"github.com/wsoltysiak-byte/cheetah/v3/cheetah-go/cheetah"
)

type fakeLogClient struct {
	cheetah.PipelineClient
	pipeline *cheetah.Pipeline
	opts     []cheetah.StepLogOptions
}

func (f *fakeLogClient) Pipeline(_, _ int64) (*cheetah.Pipeline, error) { return f.pipeline, nil }

func (f *fakeLogClient) StepLogsQuery(_, _, step int64, opt cheetah.StepLogOptions) (*cheetah.StepLogResponse, error) {
	f.opts = append(f.opts, opt)
	if opt.Format == "text" {
		return &cheetah.StepLogResponse{Text: []byte("t" + string(rune('0'+step)))}, nil
	}
	return &cheetah.StepLogResponse{Entries: []*cheetah.LogEntry{{StepID: step, Data: []byte("l" + string(rune('0'+step)))}}}, nil
}

func parseOptions(t *testing.T, args ...string) (cheetah.StepLogOptions, error) {
	t.Helper()
	var opt cheetah.StepLogOptions
	var err error
	cmd := buildLogShowCmd()
	cmd.Action = func(_ context.Context, c *cli.Command) error {
		opt, err = stepLogOptions(c)
		return nil
	}
	require.NoError(t, cmd.Run(t.Context(), append([]string{"show"}, args...)))
	return opt, err
}

func TestStepLogOptionsFlags(t *testing.T) {
	opt, err := parseOptions(t)
	require.NoError(t, err)
	assert.Equal(t, cheetah.StepLogOptions{}, opt, "no flags keeps the legacy request")

	opt, err = parseOptions(t, "--offset", "0", "--limit", "3", "--output", "text")
	require.NoError(t, err)
	require.NotNil(t, opt.Offset)
	assert.Equal(t, 0, *opt.Offset)
	assert.Equal(t, 3, opt.Limit)
	assert.Equal(t, "text", opt.Format)

	opt, err = parseOptions(t, "--tail", "5")
	require.NoError(t, err)
	assert.Equal(t, cheetah.StepLogOptions{Tail: 5}, opt)

	for name, args := range map[string][]string{
		"tail zero":       {"--tail", "0"},
		"tail negative":   {"--tail", "-2"},
		"limit zero":      {"--limit", "0"},
		"offset negative": {"--offset", "-1"},
		"tail and offset": {"--tail", "2", "--offset", "0"},
		"tail and limit":  {"--tail", "2", "--limit", "1"},
		"unknown output":  {"--output", "yaml"},
		"empty output":    {"--output", ""},
	} {
		_, err := parseOptions(t, args...)
		assert.Error(t, err, name)
	}
}

func TestPipelineLogLegacyAndFormats(t *testing.T) {
	client := &fakeLogClient{pipeline: &cheetah.Pipeline{Workflows: []*cheetah.Workflow{{
		Name: "ci", Children: []*cheetah.Step{{ID: 1, PID: 2, Name: "a"}, {ID: 2, PID: 3, Name: "b"}},
	}}}}

	var out bytes.Buffer
	require.NoError(t, pipelineLog(&out, client, 1, 1, cheetah.StepLogOptions{}))
	assert.Equal(t, "\x1b[33mci > a (#2):\x1b[0m\nl1\n\x1b[33mci > b (#3):\x1b[0m\nl2\n", out.String())
	assert.Equal(t, []cheetah.StepLogOptions{{}, {}}, client.opts)

	out.Reset()
	require.NoError(t, pipelineLog(&out, client, 1, 1, cheetah.StepLogOptions{Tail: 1, Format: "text"}))
	assert.Equal(t, "\x1b[33mci > a (#2):\x1b[0m\nt1\n\x1b[33mci > b (#3):\x1b[0m\nt2\n", out.String(), "headers stay on their own lines")

	out.Reset()
	require.NoError(t, pipelineLog(&out, client, 1, 1, cheetah.StepLogOptions{Format: "json"}))
	assert.JSONEq(t, `[{"id":0,"step_id":1,"time":0,"line":0,"data":"bDE=","type":0},{"id":0,"step_id":2,"time":0,"line":0,"data":"bDI=","type":0}]`, out.String())
}
