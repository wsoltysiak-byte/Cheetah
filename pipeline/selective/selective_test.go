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
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestSelectGraph(t *testing.T) {
	root := testModule(t)
	for _, tt := range []struct {
		name   string
		files  []string
		direct []string
		want   []string
		max    *float64
	}{
		{
			name: "leaf", files: []string{"./command/main.go", "command/main.go"},
			direct: []string{"./command"}, want: []string{"./command"},
		},
		{
			name: "transitive and external test imports", files: []string{"core/core.go"},
			direct: []string{"./core"}, want: []string{"./command", "./core", "./service", "./testonly"}, max: new(1.0),
		},
		{
			name: "threshold is exclusive", files: []string{"service/service.go"},
			direct: []string{"./service"}, want: []string{"./command", "./service"}, max: new(2.0 / 6),
		},
		{
			name: "module root package", files: []string{"root.go"},
			direct: []string{"."}, want: []string{"."},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := Select(t.Context(), Options{Enabled: true, RepoRoot: root, ChangedFiles: tt.files, MaxRatio: tt.max})
			if got.Mode != "selective" || got.FullSuite || got.FallbackReason != "" ||
				!slices.Equal(got.DirectPackages, tt.direct) || !slices.Equal(got.AffectedPackages, tt.want) ||
				!slices.Equal(got.Packages, tt.want) || got.TotalPackages != 6 || got.Ratio != float64(len(tt.want))/6 {
				t.Fatalf("unexpected plan: %+v; want direct %v, affected %v, of 6 packages", got, tt.direct, tt.want)
			}
			if len(got.ChangedFiles) != 1 {
				t.Fatalf("expected one normalized changed file, got %v", got.ChangedFiles)
			}
		})
	}
}

func TestSelectFallsBack(t *testing.T) {
	root := testModule(t)
	for _, tt := range []struct {
		name   string
		mutate func(*Options)
		reason string
	}{
		{"disabled", func(o *Options) { o.Enabled = false }, "disabled"},
		{"forced", func(o *Options) { o.Full = true }, "explicitly requested"},
		{"missing base", func(o *Options) { o.ChangedFiles = nil }, "no base ref"},
		{"blank base", func(o *Options) { o.ChangedFiles = nil; o.BaseRef = "  " }, "no base ref"},
		{"go.mod", changed("go.mod"), `"go.mod"`},
		{"go.sum", changed("go.sum"), `"go.sum"`},
		{"Cheetah config", changed(".cheetah/checks.yml"), `".cheetah*"`},
		{"Woodpecker config", changed(".woodpecker.yaml"), `".woodpecker*"`},
		{"workflow", changed(".github/workflows/check.yml"), `".github/workflows"`},
		{"Makefile", changed("Makefile"), `"Makefile"`},
		{"unknown root file", changed("README.md"), "unrecognized non-Go change"},
		{"unmapped resource", changed("command/assets/schema.json"), "unrecognized non-Go change"},
		{"removed package", changed("gone/gone.go"), "no discovered package"},
		{"nested module", changed("nested/nested.go"), "no discovered package"},
		{"ratio", changed("core/core.go"), "ratio"},
		{"zero threshold", func(o *Options) { o.MaxRatio = new(0.0) }, "ratio"},
		{"invalid ratio", func(o *Options) { o.MaxRatio = new(2.0) }, "between 0 and 1"},
		{"empty list", func(o *Options) { o.ChangedFiles = []string{} }, "no affected"},
		{"outside root", changed("../other.go"), "invalid changed path"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			opts := Options{Enabled: true, RepoRoot: root, ChangedFiles: []string{"command/main.go"}}
			tt.mutate(&opts)
			got := Select(t.Context(), opts)
			requireFull(t, got, tt.reason)
			if tt.name == "ratio" && (got.Ratio != 4.0/6 || !slices.Equal(got.AffectedPackages, []string{"./command", "./core", "./service", "./testonly"})) {
				t.Fatalf("ratio fallback did not retain the calculated impact: %+v", got)
			}
		})
	}
}

func TestSelectInvalidModule(t *testing.T) {
	for _, mod := range []string{"go 1.23\n", `module "unterminated`, "module first\nmodule second\n", "module example.test/my project\n"} {
		t.Run(mod, func(t *testing.T) {
			root := testModule(t)
			writeFile(t, root, "go.mod", mod)
			requireFull(t, Select(t.Context(), Options{Enabled: true, RepoRoot: root, ChangedFiles: []string{"core/core.go"}}), "go.mod")
		})
	}
}

func TestSelectParseError(t *testing.T) {
	root := testModule(t)
	writeFile(t, root, "core/core.go", "package core\nimport (\n")
	requireFull(t, Select(t.Context(), Options{Enabled: true, RepoRoot: root, ChangedFiles: []string{"command/main.go"}}), "cannot discover Go packages")
}

func TestSelectPathRules(t *testing.T) {
	root := testModule(t)
	opts := Options{
		Enabled: true, RepoRoot: root, ChangedFiles: []string{"assets/templates/main.tmpl", "schema.json"},
		PathRules: []PathRule{
			{Pattern: "assets/templates/", Packages: []string{"./service"}},
			{Pattern: "*.json", Packages: []string{"isolated"}},
			{Pattern: "assets/secrets/*", FullSuite: true},
			{Pattern: "ci", Packages: []string{"command"}},
		},
		FullSuitePatterns: []string{"ci/*.yml"},
	}
	got := Select(t.Context(), opts)
	if got.FullSuite || !slices.Equal(got.DirectPackages, []string{"./isolated", "./service"}) ||
		!slices.Equal(got.Packages, []string{"./command", "./isolated", "./service"}) {
		t.Fatalf("unexpected path rule plan: %+v", got)
	}
	for file, reason := range map[string]string{
		"assets/secrets/internal/file.txt": "full-suite path rule",
		"assets/templates-old/main.tmpl":   "unrecognized non-Go change",
		"ci/build.yml":                     "full-suite pattern",
	} {
		opts.ChangedFiles = []string{file}
		requireFull(t, Select(t.Context(), opts), reason)
	}
	opts.ChangedFiles = []string{"schema.json"}
	opts.PathRules[1].Packages = []string{"missing"}
	requireFull(t, Select(t.Context(), opts), "unknown package")
	opts.PathRules[1].Pattern = "["
	requireFull(t, Select(t.Context(), opts), "invalid path rule")
}

func TestSelectGitRefsAndWorktree(t *testing.T) {
	root := testGitRepo(t)
	opts := Options{Enabled: true, RepoRoot: root, BaseRef: "HEAD~1"}
	writeFile(t, root, "command/local.go", "package main\n")
	writeFile(t, root, "command/staged.go", "package main\n")
	git(t, root, "add", "command/staged.go")
	writeFile(t, root, "command/main.go", "package main\n// unstaged\n")
	writeFile(t, root, "command/ignored.go", "package main\n")
	got := Select(t.Context(), opts)
	if got.FullSuite || got.BaseRef != "HEAD~1" || !slices.Equal(got.ChangedFiles, []string{"command/main.go"}) ||
		!slices.Equal(got.Packages, []string{"./command"}) {
		t.Fatalf("unexpected committed diff plan: %+v", got)
	}
	opts.BaseRef, opts.HeadRef = "HEAD", "WORKTREE"
	got = Select(t.Context(), opts)
	if got.FullSuite || !slices.Equal(got.ChangedFiles, []string{"command/local.go", "command/main.go", "command/staged.go"}) ||
		!slices.Equal(got.Packages, []string{"./command"}) {
		t.Fatalf("unexpected worktree plan: %+v", got)
	}
	opts.BaseRef = "missing-ref"
	requireFull(t, Select(t.Context(), opts), "cannot read Git base ref")
	opts.BaseRef, opts.HeadRef = "HEAD~1", "--not-a-ref"
	requireFull(t, Select(t.Context(), opts), "cannot read Git head ref")
	opts.ChangedFiles = []string{"isolated/isolated.go"}
	got = Select(t.Context(), opts)
	if got.FullSuite || !slices.Equal(got.Packages, []string{"./isolated"}) {
		t.Fatalf("explicit list did not override invalid Git input: %+v", got)
	}
}

func TestSelectGitDiffFailure(t *testing.T) {
	root := testGitRepo(t)
	tree := git(t, root, "rev-parse", "HEAD~1^{tree}")
	if err := os.Remove(filepath.Join(root, ".git", "objects", tree[:2], tree[2:])); err != nil {
		t.Fatal(err)
	}
	requireFull(t, Select(t.Context(), Options{Enabled: true, RepoRoot: root, BaseRef: "HEAD~1"}), "Git diff")
}

func TestSelectGitRenameKeepsOldPath(t *testing.T) {
	root := testGitRepo(t)
	git(t, root, "mv", "command/main.go", "isolated/moved.go")
	got := Select(t.Context(), Options{Enabled: true, RepoRoot: root, BaseRef: "HEAD", HeadRef: "WORKTREE"})
	requireFull(t, got, "no discovered package")
	if !slices.Equal(got.ChangedFiles, []string{"command/main.go", "isolated/moved.go"}) {
		t.Fatalf("rename lost a changed path: %+v", got)
	}
}

func TestSelectGitFromModuleSubdirectory(t *testing.T) {
	root := testGitRepo(t)
	writeFile(t, root, "nested/nested.go", "package nested\n// changed\n")
	writeFile(t, root, "Makefile", "all:\n")
	got := Select(t.Context(), Options{
		Enabled: true, RepoRoot: filepath.Join(root, "nested"), BaseRef: "HEAD", HeadRef: "WORKTREE", MaxRatio: new(1.0),
	})
	if got.FullSuite || !slices.Equal(got.ChangedFiles, []string{"nested.go"}) || !slices.Equal(got.Packages, []string{"."}) {
		t.Fatalf("expected changes relative to the nested module only, got %+v", got)
	}
}

func changed(file string) func(*Options) {
	return func(o *Options) { o.ChangedFiles = []string{file} }
}

func requireFull(t *testing.T, got Result, reason string) {
	t.Helper()
	if got.Mode != "full" || !got.FullSuite || !slices.Equal(got.Packages, []string{"./..."}) || !strings.Contains(got.FallbackReason, reason) {
		t.Fatalf("got %+v; want a full suite with reason containing %q", got, reason)
	}
}

func testModule(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for name, contents := range map[string]string{
		"go.mod":                  "// module example.test/wrong\nmodule \"example.test/project\" // quoted\ngo 1.23\n",
		"root.go":                 "package project\n",
		"core/core.go":            "package core\n",
		"service/service.go":      "package service\nimport _ \"example.test/project/core\"\n",
		"command/main.go":         "package main\nimport _ \"example.test/project/service\"\nfunc main() {}\n",
		"testonly/testonly.go":    "package testonly\n",
		"testonly/tagged_test.go": "//go:build custom\n\npackage testonly_test\nimport _ \"example.test/project/core\"\n",
		"isolated/isolated.go":    "package isolated\nimport _ \"elsewhere.test/project/core\"\n",
		".gitignore":              "command/ignored.go\n",
		"nested/go.mod":           "module example.test/nested\n",
		"nested/nested.go":        "package nested\n",
		"testdata/invalid.go":     "ignored testdata",
		"vendor/invalid.go":       "ignored vendored code",
		".hidden/invalid.go":      "ignored hidden directory",
		"_hidden/invalid.go":      "ignored underscore directory",
		"core/_ignored.go":        "ignored Go file",
	} {
		writeFile(t, root, name, contents)
	}
	return root
}

func testGitRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("Git is required for this test")
	}
	root := testModule(t)
	git(t, root, "init", "--quiet")
	git(t, root, "config", "user.email", "test@example.test")
	git(t, root, "config", "user.name", "Selective Test")
	git(t, root, "config", "commit.gpgsign", "false")
	git(t, root, "config", "gc.auto", "0")
	git(t, root, "config", "core.hooksPath", filepath.Join(root, ".git", "disabled-hooks"))
	git(t, root, "add", "--all")
	git(t, root, "commit", "--quiet", "-m", "base")
	writeFile(t, root, "command/main.go", "package main\nimport _ \"example.test/project/service\"\nfunc main() {} // changed\n")
	git(t, root, "commit", "--quiet", "-am", "change")
	return root
}

func git(t *testing.T, root string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = root
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func writeFile(t *testing.T, root, name, contents string) {
	t.Helper()
	name = filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
}
