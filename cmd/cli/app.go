// Copyright 2021 Woodpecker Authors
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

package main

import (
	"github.com/urfave/cli/v3"

	"github.com/wsoltysiak-byte/cheetah/v3/cli/admin"
	"github.com/wsoltysiak-byte/cheetah/v3/cli/common"
	"github.com/wsoltysiak-byte/cheetah/v3/cli/context"
	"github.com/wsoltysiak-byte/cheetah/v3/cli/exec"
	"github.com/wsoltysiak-byte/cheetah/v3/cli/info"
	"github.com/wsoltysiak-byte/cheetah/v3/cli/lint"
	"github.com/wsoltysiak-byte/cheetah/v3/cli/org"
	"github.com/wsoltysiak-byte/cheetah/v3/cli/pipeline"
	"github.com/wsoltysiak-byte/cheetah/v3/cli/repo"
	"github.com/wsoltysiak-byte/cheetah/v3/cli/selective"
	"github.com/wsoltysiak-byte/cheetah/v3/cli/setup"
	"github.com/wsoltysiak-byte/cheetah/v3/cli/update"
	"github.com/wsoltysiak-byte/cheetah/v3/cmd/shared"
	"github.com/wsoltysiak-byte/cheetah/v3/version"
)

//go:generate go run docs.go app.go
func newApp() *cli.Command {
	app := &cli.Command{}
	app.Name = "cheetah-cli"
	app.Description = "Cheetah command line utility"
	app.Version = version.String()
	app.Usage = "command line utility"
	app.Flags = common.GlobalFlags
	app.Before = common.Before
	app.After = common.After
	app.Suggest = true
	app.EnableShellCompletion = true
	app.ConfigureShellCompletionCommand = func(c *cli.Command) {
		c.Hidden = false
		c.Usage = "generate completion script for the specified shell"
	}
	app.Commands = []*cli.Command{
		admin.Command,
		context.Command,
		{
			Name:   "decode-base64",
			Usage:  "decodes a base64 string",
			Hidden: true, // internal helper for local backend and cmd
			Action: shared.Base64Decoder,
		},
		exec.Command,
		info.Command,
		lint.Command,
		org.Command,
		pipeline.Command,
		repo.Command,
		selective.Command,
		setup.Command,
		update.Command,
	}

	return app
}
