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

package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/urfave/cli/v3"
	"github.com/wsoltysiak-byte/cheetah/v3/cheetah-go/cheetah"
	"github.com/wsoltysiak-byte/cheetah/v3/cli/internal"
)

// Exit codes of "pipeline wait". Zero means the pipeline succeeded.
const (
	exitPipelineUnsuccessful = 1
	exitWaitTimeout          = 124 // same as timeout(1)
)

const (
	defaultWaitTimeout  = 30 * time.Minute
	defaultWaitInterval = 5 * time.Second
	resultColumnPadding = 2
)

func buildPipelineResultCmd() *cli.Command {
	return &cli.Command{
		Name:      "result",
		Usage:     "show the structured result of a pipeline",
		ArgsUsage: "<repo-id|repo-full-name> <pipeline>",
		Action:    pipelineResult,
		Flags: []cli.Flag{
			&cli.StringFlag{
				Name:    "output",
				Aliases: []string{"o"},
				Usage:   "output format: json or table",
				Value:   "table",
			},
			&cli.IntFlag{
				Name:  "wait",
				Usage: "seconds the server may wait for the pipeline to finish or block (the server caps this at 120)",
			},
		},
	}
}

func buildPipelineWaitCmd() *cli.Command {
	return &cli.Command{
		Name:      "wait",
		Usage:     "wait for a pipeline to finish; exits 0 only if it succeeded",
		ArgsUsage: "<repo-id|repo-full-name> <pipeline>",
		Description: "Exits 0 when the pipeline succeeded, 1 when it ended with failure, error, killed, canceled, declined or skipped, " +
			"and 124 when --timeout elapsed first. A pipeline blocked on approval keeps waiting until the timeout.",
		Action: pipelineWait,
		Flags: []cli.Flag{
			&cli.StringFlag{
				Name:    "output",
				Aliases: []string{"o"},
				Usage:   "output format: json (final result) or text",
				Value:   "text",
			},
			&cli.DurationFlag{
				Name:  "timeout",
				Usage: "give up after this long; 0 waits forever",
				Value: defaultWaitTimeout,
			},
			&cli.DurationFlag{
				Name:  "interval",
				Usage: "time between status checks, at least 1s",
				Value: defaultWaitInterval,
			},
		},
	}
}

func parseRepoAndNumber(ctx context.Context, c *cli.Command) (cheetah.PipelineClient, int64, int64, error) {
	client, err := internal.NewClient(ctx, c)
	if err != nil {
		return nil, 0, 0, err
	}
	pipelineClient, err := internal.PipelineClient(client)
	if err != nil {
		return nil, 0, 0, err
	}
	repoID, err := internal.ParseRepo(client, c.Args().First())
	if err != nil {
		return nil, 0, 0, err
	}
	arg := c.Args().Get(1)
	if arg == "" {
		return nil, 0, 0, errors.New("missing required argument pipeline")
	}
	number, err := strconv.ParseInt(arg, 10, 64)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("invalid pipeline '%s': %w", arg, err)
	}
	return pipelineClient, repoID, number, nil
}

func pipelineResult(ctx context.Context, c *cli.Command) error {
	format := c.String("output")
	if format != "json" && format != "table" {
		return fmt.Errorf("--output must be json or table, got %q", format)
	}
	wait := c.Int("wait")
	if wait < 0 {
		return errors.New("--wait must not be negative")
	}
	client, repoID, number, err := parseRepoAndNumber(ctx, c)
	if err != nil {
		return err
	}
	result, err := client.PipelineResultContext(ctx, repoID, number, wait)
	if err != nil {
		return err
	}
	return writePipelineResult(c.Writer, result, format)
}

func pipelineWait(ctx context.Context, c *cli.Command) error {
	format := c.String("output")
	if format != "json" && format != "text" {
		return fmt.Errorf("--output must be json or text, got %q", format)
	}
	timeout, interval := c.Duration("timeout"), c.Duration("interval")
	if timeout < 0 {
		return errors.New("--timeout must not be negative")
	}
	if interval < time.Second {
		return errors.New("--interval must be at least 1s")
	}
	client, repoID, number, err := parseRepoAndNumber(ctx, c)
	if err != nil {
		return err
	}

	result, err := waitForPipeline(ctx, client, repoID, number, timeout, interval)
	var timedOut bool
	switch {
	case errors.Is(err, errWaitTimeout):
		timedOut = true
	case err != nil:
		return err
	}
	if result != nil {
		if werr := writePipelineWait(c.Writer, result, format); werr != nil {
			return werr
		}
	}
	switch {
	case timedOut:
		return cli.Exit(fmt.Sprintf("timed out after %s waiting for pipeline %d", timeout, number), exitWaitTimeout)
	case result.Status != "success":
		return cli.Exit(fmt.Sprintf("pipeline %d finished with status %s", number, result.Status), exitPipelineUnsuccessful)
	}
	return nil
}

var errWaitTimeout = errors.New("wait timeout")

// pipelineFinished reports whether the status can no longer change without a
// new run. Blocked pipelines are not finished: they continue once approved.
func pipelineFinished(status string) bool {
	switch status {
	case "success", "failure", "error", "killed", "canceled", "declined", "skipped":
		return true
	default:
		return false
	}
}

// waitForPipeline polls until the pipeline finishes. It returns the last result
// seen with errWaitTimeout when the timeout elapses first (timeout 0 never
// elapses). Each poll lets the server long-poll up to the interval, and sleeps
// out the rest of the interval when the server answers early, as it does at
// once for a blocked pipeline.
func waitForPipeline(ctx context.Context, client cheetah.PipelineClient, repoID, number int64, timeout, interval time.Duration) (*cheetah.PipelineResult, error) {
	var deadline time.Time
	if timeout > 0 {
		deadline = time.Now().Add(timeout)
	}
	var last *cheetah.PipelineResult
	for {
		step := interval
		if !deadline.IsZero() {
			remaining := time.Until(deadline)
			if remaining <= 0 {
				return last, errWaitTimeout
			}
			step = min(step, remaining)
		}

		started := time.Now()
		result, err := client.PipelineResultContext(ctx, repoID, number, int(math.Ceil(step.Seconds())))
		if err != nil {
			return last, err
		}
		last = result
		if pipelineFinished(result.Status) {
			return result, nil
		}

		if pause := step - time.Since(started); pause > 0 {
			timer := time.NewTimer(pause)
			select {
			case <-ctx.Done():
				timer.Stop()
				return last, ctx.Err()
			case <-timer.C:
			}
		}
	}
}

func writePipelineResult(w io.Writer, result *cheetah.PipelineResult, format string) error {
	if format == "json" {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(result)
	}

	summary := tabwriter.NewWriter(w, 0, 0, resultColumnPadding, ' ', 0)
	fmt.Fprintf(summary, "Pipeline:\t%s#%d\n", result.RepoFullName, result.PipelineNumber)
	fmt.Fprintf(summary, "Status:\t%s\n", result.Status)
	if result.FailureClassification != "" {
		fmt.Fprintf(summary, "Failure:\t%s\n", result.FailureClassification)
	}
	fmt.Fprintf(summary, "Event:\t%s\n", result.Event)
	fmt.Fprintf(summary, "Branch:\t%s\n", result.Branch)
	fmt.Fprintf(summary, "Commit:\t%s\n", result.Commit)
	fmt.Fprintf(summary, "Duration:\t%s\n", time.Duration(result.DurationMS)*time.Millisecond)
	if len(result.FailingSteps) > 0 {
		fmt.Fprintf(summary, "Failing steps:\t%s\n", strings.Join(result.FailingSteps, ", "))
	}
	for _, pe := range result.Errors {
		if pe != nil {
			fmt.Fprintf(summary, "Error:\t[%s] %s\n", pe.Type, strings.ReplaceAll(pe.Message, "\n", " "))
		}
	}
	if err := summary.Flush(); err != nil {
		return err
	}
	if len(result.Steps) == 0 {
		return nil
	}

	fmt.Fprintln(w)
	steps := tabwriter.NewWriter(w, 0, 0, resultColumnPadding, ' ', 0)
	fmt.Fprintln(steps, "WORKFLOW\tPID\tNAME\tSTATE\tEXIT CODE\tDURATION MS")
	names := make(map[int64]string, len(result.Workflows))
	for _, wf := range result.Workflows {
		names[wf.ID] = wf.Name
	}
	for _, step := range result.Steps {
		fmt.Fprintf(steps, "%s\t%d\t%s\t%s\t%d\t%d\n", names[step.WorkflowID], step.PID, step.Name, step.State, step.ExitCode, step.DurationMS)
	}
	return steps.Flush()
}

func writePipelineWait(w io.Writer, result *cheetah.PipelineResult, format string) error {
	if format == "json" {
		return json.NewEncoder(w).Encode(result)
	}
	_, err := fmt.Fprintf(w, "%s#%d %s\n", result.RepoFullName, result.PipelineNumber, result.Status)
	return err
}
