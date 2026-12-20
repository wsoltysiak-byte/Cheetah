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
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestSelectiveArgs(t *testing.T) {
	root := testModule(t)
	t.Setenv("CHEETAH_SELECTIVE_TESTS", "false")
	t.Setenv("WOODPECKER_SELECTIVE_TESTS", "false")
	for _, tt := range []struct {
		name string
		args []string
		want string
	}{
		{"disabled by default", nil, "./...\n"},
		{"enable alias", []string{"--selective"}, "./leaf\n"},
		{"forced", []string{"--enable", "--full"}, "./...\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := runCommand(t, root, append([]string{"--changed-files", "leaf/leaf.go"}, tt.args...)...)
			if got != tt.want {
				t.Fatalf("stdout = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestSelectiveJSON(t *testing.T) {
	root := testModule(t)
	got := runCommand(t, root,
		"--json", "--enable", "--base", "unused-ref", "--max-ratio", "0.75",
		"--changed-files", "assets/input.json,leaf/leaf.go", "--changed-files", "other/input.txt",
		"--path-rules", "assets=leaf,third", "--path-rules", "other=second",
	)
	var plan struct {
		Mode          string   `json:"mode"`
		FullSuite     bool     `json:"full_suite"`
		BaseRef       string   `json:"base_ref"`
		ChangedFiles  []string `json:"changed_files"`
		Packages      []string `json:"packages"`
		TotalPackages int      `json:"total_packages"`
		Ratio         float64  `json:"ratio"`
	}
	if err := json.Unmarshal([]byte(got), &plan); err != nil {
		t.Fatalf("invalid JSON: %v; stdout = %q", err, got)
	}
	if plan.Mode != "selective" || plan.FullSuite || plan.BaseRef != "unused-ref" || plan.TotalPackages != 4 || plan.Ratio != 0.75 ||
		!slices.Equal(plan.ChangedFiles, []string{"assets/input.json", "leaf/leaf.go", "other/input.txt"}) ||
		!slices.Equal(plan.Packages, []string{"./leaf", "./second", "./third"}) {
		t.Fatalf("unexpected JSON test plan: %s", got)
	}
}

func TestSelectiveFallbackJSON(t *testing.T) {
	root := testModule(t)
	for _, tt := range []struct {
		name   string
		args   []string
		reason string
	}{
		{"missing base", nil, "no base ref"},
		{"FULL rule", []string{"--changed-files", "assets/input.json", "--path-rules", "assets/*.json=FULL"}, "full-suite path rule"},
		{"extra CI pattern", []string{"--changed-files", "ci/config.yml", "--full-suite-pattern", "ci"}, "full-suite pattern"},
		{"explicit empty list", []string{"--changed-files="}, "no affected"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := runCommand(t, root, append([]string{"--json", "--enable"}, tt.args...)...)
			var plan struct {
				Mode           string   `json:"mode"`
				FullSuite      bool     `json:"full_suite"`
				FallbackReason string   `json:"fallback_reason"`
				Packages       []string `json:"packages"`
			}
			if err := json.Unmarshal([]byte(got), &plan); err != nil {
				t.Fatalf("invalid JSON: %v; stdout = %q", err, got)
			}
			if plan.Mode != "full" || !plan.FullSuite || !strings.Contains(plan.FallbackReason, tt.reason) || !slices.Equal(plan.Packages, []string{"./..."}) {
				t.Fatalf("unexpected fallback: %s", got)
			}
		})
	}
}

func TestSelectiveEnvironment(t *testing.T) {
	root := testModule(t)
	t.Setenv("CHEETAH_SELECTIVE_TESTS", "true")
	t.Setenv("WOODPECKER_SELECTIVE_TESTS", "false")
	if got := runCommand(t, root, "--changed-files", "leaf/leaf.go"); got != "./leaf\n" {
		t.Fatalf("CHEETAH_SELECTIVE_TESTS did not enable selection: %q", got)
	}
	if err := os.Unsetenv("CHEETAH_SELECTIVE_TESTS"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("WOODPECKER_SELECTIVE_TESTS", "true")
	if got := runCommand(t, root, "--changed-files", "leaf/leaf.go"); got != "./leaf\n" {
		t.Fatalf("WOODPECKER_SELECTIVE_TESTS did not enable selection: %q", got)
	}
}

func runCommand(t *testing.T, root string, args ...string) string {
	t.Helper()
	var stdout bytes.Buffer
	cmd := newCommand()
	cmd.Writer = &stdout
	if err := cmd.Run(t.Context(), append([]string{"selective", "--repo-root", root}, args...)); err != nil {
		t.Fatal(err)
	}
	return stdout.String()
}

func testModule(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.test/project\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, pkg := range []string{"leaf", "unrelated", "second", "third"} {
		dir := filepath.Join(root, pkg)
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, pkg+".go"), []byte("package "+pkg+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}
