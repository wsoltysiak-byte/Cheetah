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

package selective

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/urfave/cli/v3"

	"github.com/wsoltysiak-byte/cheetah/v3/pipeline/selective"
)

// Command plans a Go test run without contacting a Cheetah server.
var Command = newCommand()

func newCommand() *cli.Command {
	return &cli.Command{
		Name:                      "selective",
		Usage:                     "print affected Go test packages or fall back to ./...",
		DisableSliceFlagSeparator: true, // keep each pattern=package,package rule together
		Action:                    run,
		Flags: []cli.Flag{
			&cli.StringFlag{Name: "repo-root", Value: ".", Usage: "Go module root"},
			&cli.StringFlag{Name: "base", Usage: "base Git ref to compare against"},
			&cli.StringFlag{Name: "head", Value: "HEAD", Usage: "head Git ref, or WORKTREE to include local changes"},
			&cli.StringSliceFlag{Name: "changed-files", Usage: "module-relative changed files instead of Git (comma-separated or repeatable)"},
			&cli.StringSliceFlag{Name: "path-rules", Usage: "non-Go rule: pattern=pkg1,pkg2 or pattern=FULL (repeatable)"},
			&cli.StringSliceFlag{Name: "full-suite-pattern", Usage: "additional full-suite path glob or directory prefix (repeatable)"},
			&cli.Float64Flag{Name: "max-ratio", Value: selective.DefaultMaxRatio, Usage: "maximum affected-package ratio (0 to 1)"},
			&cli.BoolFlag{Name: "full", Usage: "force the full suite"},
			&cli.BoolFlag{
				Name:    "enable",
				Aliases: []string{"selective"},
				Usage:   "enable selective testing",
				Sources: cli.EnvVars("CHEETAH_SELECTIVE_TESTS", "WOODPECKER_SELECTIVE_TESTS"),
			},
			&cli.BoolFlag{Name: "json", Usage: "print the structured plan as JSON"},
		},
	}
}

func run(ctx context.Context, c *cli.Command) error {
	maxRatio := c.Float64("max-ratio")
	opts := selective.Options{
		RepoRoot: c.String("repo-root"), Enabled: c.Bool("enable"), Full: c.Bool("full"),
		BaseRef: c.String("base"), HeadRef: c.String("head"), MaxRatio: &maxRatio,
		FullSuitePatterns: c.StringSlice("full-suite-pattern"),
	}
	if c.IsSet("changed-files") {
		opts.ChangedFiles = []string{}
		for _, files := range c.StringSlice("changed-files") {
			if files != "" {
				opts.ChangedFiles = append(opts.ChangedFiles, strings.Split(files, ",")...)
			}
		}
	}
	if opts.Enabled && !opts.Full {
		for _, value := range c.StringSlice("path-rules") {
			pattern, targets, ok := strings.Cut(value, "=")
			if !ok || pattern == "" || targets == "" {
				return fmt.Errorf("invalid --path-rules value %q: expected pattern=pkg1,pkg2 or pattern=FULL", value)
			}
			rule := selective.PathRule{Pattern: pattern, FullSuite: targets == "FULL"}
			if !rule.FullSuite {
				rule.Packages = strings.Split(targets, ",")
			}
			opts.PathRules = append(opts.PathRules, rule)
		}
	}

	result := selective.Select(ctx, opts)
	if c.Bool("json") {
		return json.NewEncoder(c.Writer).Encode(result)
	}
	_, err := fmt.Fprintln(c.Writer, strings.Join(result.Packages, " "))
	return err
}
