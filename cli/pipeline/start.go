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

package pipeline

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/urfave/cli/v3"

	"github.com/wsoltysiak-byte/cheetah/v3/cheetah-go/cheetah"
	"github.com/wsoltysiak-byte/cheetah/v3/cli/internal"
)

var pipelineStartCmd = &cli.Command{
	Name:      "start",
	Usage:     "start a pipeline",
	ArgsUsage: "<repo-id|repo-full-name> [pipeline]",
	Action:    pipelineStart,
	Flags: []cli.Flag{
		triggerIdempotencyKeyFlag(),
		&cli.StringSliceFlag{
			Name:    "param",
			Aliases: []string{"p"},
			Usage:   "custom parameters to inject into the step environment. Format: KEY=value",
			Config: cli.StringConfig{
				TrimSpace: true,
			},
		},
	},
}

func pipelineStart(ctx context.Context, c *cli.Command) (err error) {
	repoIDOrFullName := c.Args().First()
	client, err := internal.NewClient(ctx, c)
	if err != nil {
		return err
	}
	repoID, err := internal.ParseRepo(client, repoIDOrFullName)
	if err != nil {
		return err
	}

	pipelineArg := c.Args().Get(1)
	var number int64
	if pipelineArg == "last" {
		// Fetch the pipeline number from the last pipeline
		pipeline, err := client.PipelineLast(repoID, cheetah.PipelineLastOptions{})
		if err != nil {
			return err
		}
		number = pipeline.Number
	} else {
		if len(pipelineArg) == 0 {
			return errors.New("missing step number")
		}
		number, err = strconv.ParseInt(pipelineArg, 10, 64)
		if err != nil {
			return err
		}
	}

	opt := cheetah.PipelineStartOptions{
		Params: internal.ParseKeyPair(c.StringSlice("param")),
	}

	pipelineClient, err := internal.PipelineClient(client)
	if err != nil {
		return err
	}
	pipeline, err := pipelineClient.PipelineStartWith(repoID, number, opt, c.String("idempotency-key"))
	if err != nil {
		return err
	}

	fmt.Printf("Starting pipeline %s#%d\n", repoIDOrFullName, pipeline.Number)
	return nil
}
