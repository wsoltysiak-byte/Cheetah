// Copyright 2022 Woodpecker Authors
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

package log

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strconv"

	"github.com/urfave/cli/v3"

	"github.com/wsoltysiak-byte/cheetah/v3/cheetah-go/cheetah"
	"github.com/wsoltysiak-byte/cheetah/v3/cli/internal"
)

func buildLogShowCmd() *cli.Command {
	return &cli.Command{
		Name:      "show",
		Usage:     "show pipeline logs",
		ArgsUsage: "<repo-id|repo-full-name> <pipeline> [step-number|step-name]",
		Action:    logShow,
		Flags: []cli.Flag{
			&cli.IntFlag{
				Name:  "tail",
				Usage: "return the last N entries per step",
			},
			&cli.IntFlag{
				Name:  "offset",
				Usage: "start at this zero-based entry offset per step",
			},
			&cli.IntFlag{
				Name:  "limit",
				Usage: "return up to this many entries per step",
			},
			&cli.StringFlag{
				Name:    "output",
				Aliases: []string{"o"},
				Usage:   "output format (json or text; default: legacy text)",
			},
		},
	}
}

func logShow(ctx context.Context, c *cli.Command) error {
	opt, err := stepLogOptions(c)
	if err != nil {
		return err
	}
	repoIDOrFullName := c.Args().First()
	client, err := internal.NewClient(ctx, c)
	if err != nil {
		return err
	}
	if len(repoIDOrFullName) == 0 {
		return fmt.Errorf("missing required argument repo-id / repo-full-name")
	}
	repoID, err := internal.ParseRepo(client, repoIDOrFullName)
	if err != nil {
		return fmt.Errorf("invalid repo '%s': %w ", repoIDOrFullName, err)
	}

	pipelineArg := c.Args().Get(1)
	if len(pipelineArg) == 0 {
		return fmt.Errorf("missing required argument pipeline")
	}
	number, err := strconv.ParseInt(pipelineArg, 10, 64)
	if err != nil {
		return fmt.Errorf("invalid pipeline '%s': %w", pipelineArg, err)
	}

	pipelineClient, err := internal.PipelineClient(client)
	if err != nil {
		return err
	}
	stepArg := c.Args().Get(2) //nolint:mnd
	if len(stepArg) == 0 {
		return pipelineLog(c.Writer, pipelineClient, repoID, number, opt)
	}

	step, err := internal.ParseStep(client, repoID, number, stepArg)
	if err != nil {
		return fmt.Errorf("invalid step '%s': %w", stepArg, err)
	}
	logs, err := pipelineClient.StepLogsQuery(repoID, number, step, opt)
	if err != nil {
		return err
	}
	if opt.Format == "json" {
		return json.NewEncoder(c.Writer).Encode(logs.Entries)
	}
	return writeStepLog(c.Writer, logs, opt.Format, false)
}

func stepLogOptions(c *cli.Command) (cheetah.StepLogOptions, error) {
	opt := cheetah.StepLogOptions{
		Tail:   c.Int("tail"),
		Limit:  c.Int("limit"),
		Format: c.String("output"),
	}
	if c.IsSet("offset") {
		offset := c.Int("offset")
		opt.Offset = &offset
	}
	switch {
	case c.IsSet("tail") && opt.Tail <= 0:
		return opt, fmt.Errorf("--tail must be positive")
	case c.IsSet("limit") && opt.Limit <= 0:
		return opt, fmt.Errorf("--limit must be positive")
	case c.IsSet("output") && opt.Format != "json" && opt.Format != "text":
		return opt, fmt.Errorf("--output must be json or text")
	default:
		return opt, opt.Validate()
	}
}

func pipelineLog(w io.Writer, client cheetah.PipelineClient, repoID, number int64, opt cheetah.StepLogOptions) error {
	pipeline, err := client.Pipeline(repoID, number)
	if err != nil {
		return err
	}

	var entries []*cheetah.LogEntry
	asJSON := opt.Format == "json"
	if asJSON {
		entries = []*cheetah.LogEntry{}
	}

	for _, workflow := range pipeline.Workflows {
		for _, step := range workflow.Children {
			if !asJSON {
				if _, err := fmt.Fprintf(w, tmplPipelineLogs, workflow.Name, step.Name, step.PID); err != nil {
					return err
				}
			}
			logs, err := client.StepLogsQuery(repoID, number, step.ID, opt)
			if err != nil {
				return err
			}
			if asJSON {
				entries = append(entries, logs.Entries...)
			} else if err := writeStepLog(w, logs, opt.Format, true); err != nil {
				return err
			}
		}
	}

	if asJSON {
		return json.NewEncoder(w).Encode(entries)
	}
	return nil
}

func writeStepLog(w io.Writer, logs *cheetah.StepLogResponse, format string, grouped bool) error {
	if format == "text" {
		if _, err := w.Write(logs.Text); err != nil {
			return err
		}
		// Keep subsequent step headers on a new line.
		if n := len(logs.Text); grouped && n > 0 && logs.Text[n-1] != '\n' {
			_, err := io.WriteString(w, "\n")
			return err
		}
		return nil
	}

	// The default preserves the CLI's newline after each JSON log entry.
	for _, entry := range logs.Entries {
		if _, err := fmt.Fprintf(w, "%s\n", entry.Data); err != nil {
			return err
		}
	}
	return nil
}

const tmplPipelineLogs = "\x1b[33m%s > %s (#%d):\x1b[0m\n"
