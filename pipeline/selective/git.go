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
	"fmt"
	"os/exec"
	"strings"
)

func gitChangedFiles(ctx context.Context, root, base, head string) ([]string, error) {
	git := func(args ...string) (string, error) {
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = root
		out, err := cmd.Output()
		return string(out), err
	}
	resolve := func(ref string) (string, error) {
		obj, err := git("rev-parse", "--verify", "--end-of-options", ref+"^{commit}")
		return strings.TrimSpace(obj), err
	}
	baseCommit, err := resolve(base)
	if err != nil {
		return nil, fmt.Errorf("cannot read Git base ref %q: %w", base, err)
	}
	if head == "" {
		head = "HEAD"
	}
	// No rename detection: both the old and new paths are relevant.
	args := []string{"diff", "--name-only", "-z", "--no-renames", "--relative", baseCommit}
	if head != "WORKTREE" {
		headCommit, err := resolve(head)
		if err != nil {
			return nil, fmt.Errorf("cannot read Git head ref %q: %w", head, err)
		}
		args = append(args, headCommit)
	}
	out, err := git(append(args, "--", ".")...)
	if err != nil {
		return nil, fmt.Errorf("failed to run Git diff against %q: %w", base, err)
	}
	if head == "WORKTREE" {
		untracked, err := git("ls-files", "-z", "--others", "--exclude-standard", "--", ".")
		if err != nil {
			return nil, fmt.Errorf("cannot list untracked Git files: %w", err)
		}
		out += untracked
	}
	if out == "" {
		return nil, nil
	}
	return strings.Split(strings.TrimSuffix(out, "\x00"), "\x00"), nil
}
