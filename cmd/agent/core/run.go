// Copyright 2024 Woodpecker Authors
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

package core

import (
	"context"
	"os"
	"slices"

	"github.com/rs/zerolog/log"
	"github.com/urfave/cli/v3"

	"github.com/wsoltysiak-byte/cheetah/v3/cmd/shared"
	"github.com/wsoltysiak-byte/cheetah/v3/pipeline/backend/common/cache"
	backend_types "github.com/wsoltysiak-byte/cheetah/v3/pipeline/backend/types"
	"github.com/wsoltysiak-byte/cheetah/v3/shared/logger"
	"github.com/wsoltysiak-byte/cheetah/v3/shared/profile"
	"github.com/wsoltysiak-byte/cheetah/v3/version"
)

func GenApp(backends []backend_types.Backend) *cli.Command {
	app := &cli.Command{}
	app.Name = "cheetah-agent"
	app.Version = version.String()
	app.Usage = "cheetah agent"
	app.Before = func(ctx context.Context, c *cli.Command) (context.Context, error) {
		return ctx, profile.ApplyAgent(c)
	}
	app.Action = runWithRetry(backends)
	app.Commands = []*cli.Command{
		{
			Name:   "ping",
			Usage:  "ping the agent",
			Action: pinger,
		},
		{
			Name:   "decode-base64",
			Usage:  "decodes a base64 string",
			Hidden: true, // internal helper for local backend and cmd
			Action: shared.Base64Decoder,
		},
	}
	agentFlags := slices.Concat([]cli.Flag{profile.Flag()}, flags, logger.GlobalLoggerFlags, cache.PolicyFlags())
	for _, b := range backends {
		agentFlags = slices.Concat(agentFlags, b.Flags())
	}
	app.Flags = agentFlags
	return app
}

func RunAgent(ctx context.Context, backends []backend_types.Backend) {
	app := GenApp(backends)

	if err := app.Run(ctx, os.Args); err != nil {
		log.Fatal().Err(err).Msg("error running agent") //nolint:forbidigo
	}
}
