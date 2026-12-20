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

// Package fixtures creates the benchmark's fixed, dependency-free Go repository.
package fixtures

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const source = `package fixture

func Sum(values []int) int {
	var sum int
	for _, value := range values {
		sum += value
	}
	return sum
}
`

const test = `package fixture

import "testing"

func TestSum(t *testing.T) {
	if got := Sum([]int{1, -3, 5}); got != 3 {
		t.Fatalf("Sum = %d, want 3", got)
	}
}
`

// Create initializes an empty directory with a reproducible main-branch commit.
func Create(ctx context.Context, dir string) (path, commit string, err error) {
	path, err = filepath.Abs(dir)
	if err != nil {
		return "", "", err
	}
	if err := os.MkdirAll(path, 0o755); err != nil {
		return "", "", err
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return "", "", err
	}
	if len(entries) != 0 {
		return "", "", fmt.Errorf("fixture directory is not empty: %s", path)
	}
	for name, contents := range map[string]string{
		"go.mod": "module example.org/cheetah-benchmark\n\ngo 1.25.0\n",
		"sum.go": source, "sum_test.go": test,
	} {
		if err := os.WriteFile(filepath.Join(path, name), []byte(contents), 0o644); err != nil {
			return "", "", err
		}
	}
	git := func(args ...string) (string, error) {
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = path
		cmd.Env = append(cmd.Environ(),
			"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull,
			"GIT_AUTHOR_NAME=Cheetah Benchmark", "GIT_AUTHOR_EMAIL=bench@example.org", "GIT_AUTHOR_DATE=2026-01-01T00:00:00Z",
			"GIT_COMMITTER_NAME=Cheetah Benchmark", "GIT_COMMITTER_EMAIL=bench@example.org", "GIT_COMMITTER_DATE=2026-01-01T00:00:00Z",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			return "", fmt.Errorf("git %s: %w: %s", args[0], err, out)
		}
		return strings.TrimSpace(string(out)), nil
	}
	for _, args := range [][]string{
		{"init", "--initial-branch=main", "--object-format=sha1", "--template="},
		{"add", "--", "go.mod", "sum.go", "sum_test.go"},
		{"commit", "-m", "Benchmark fixture"},
	} {
		if _, err := git(args...); err != nil {
			return "", "", err
		}
	}
	commit, err = git("rev-parse", "HEAD")
	return path, commit, err
}
