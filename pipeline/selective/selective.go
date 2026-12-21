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

// Package selective plans package-level Go test runs for a single module.
package selective

import (
	"context"
	"fmt"
	"io/fs"
	"math"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

const DefaultMaxRatio = 0.5

// Options controls selection. A non-nil ChangedFiles list replaces Git entirely;
// its paths must be relative to the module root.
type Options struct {
	RepoRoot          string // Go module root; defaults to the current directory
	Enabled           bool
	Full              bool
	BaseRef           string
	HeadRef           string // defaults to HEAD; WORKTREE includes local changes
	ChangedFiles      []string
	MaxRatio          *float64 // nil uses DefaultMaxRatio
	PathRules         []PathRule
	FullSuitePatterns []string // additional patterns; built-in patterns always apply
}

// PathRule maps a non-Go file to exact module-relative package directories,
// or to a full run. Patterns are slash-separated prefixes or path.Match globs.
type PathRule struct {
	Pattern   string
	Packages  []string
	FullSuite bool
}

// Result describes the calculation and supplies go test arguments in Packages.
// Package lists use module-relative go test paths; Ratio is affected / total.
type Result struct {
	Mode             string   `json:"mode"`
	FullSuite        bool     `json:"full_suite"`
	FallbackReason   string   `json:"fallback_reason"`
	BaseRef          string   `json:"base_ref"`
	ChangedFiles     []string `json:"changed_files"`
	DirectPackages   []string `json:"direct_packages"`
	AffectedPackages []string `json:"affected_packages"`
	Packages         []string `json:"packages"`
	TotalPackages    int      `json:"total_packages"`
	Ratio            float64  `json:"ratio"`
}

var fullSuitePatterns = []string{
	"go.mod", "go.sum", "go.work", "go.work.sum",
	".cheetah*", ".woodpecker*", ".github/workflows", ".gitlab-ci.yml", ".circleci", ".buildkite", ".gitmodules",
	"Makefile", "makefile", "GNUmakefile", "Jenkinsfile",
}

// Select returns a deterministic plan. It selects all packages when selection is
// disabled or the input cannot be safely narrowed.
func Select(ctx context.Context, opts Options) Result {
	result := Result{
		BaseRef: strings.TrimSpace(opts.BaseRef), ChangedFiles: []string{},
		DirectPackages: []string{}, AffectedPackages: []string{},
	}
	if opts.Full {
		return result.full("full suite explicitly requested")
	}
	if !opts.Enabled {
		return result.full("selective testing is disabled")
	}
	maxRatio := DefaultMaxRatio
	if opts.MaxRatio != nil {
		maxRatio = *opts.MaxRatio
	}
	if math.IsNaN(maxRatio) || maxRatio < 0 || maxRatio > 1 {
		return result.full("maximum affected-package ratio must be between 0 and 1")
	}

	root := filepath.Clean(opts.RepoRoot)
	files := opts.ChangedFiles
	if files == nil {
		if result.BaseRef == "" {
			return result.full("no base ref supplied")
		}
		var err error
		files, err = gitChangedFiles(ctx, root, result.BaseRef, opts.HeadRef)
		if err != nil {
			return result.full(err.Error())
		}
	}
	for _, file := range files {
		clean := path.Clean(filepath.ToSlash(file))
		if filepath.IsAbs(file) || !fs.ValidPath(clean) || clean == "." || strings.ContainsRune(clean, 0) {
			return result.full(fmt.Sprintf("invalid changed path %q: expected a module-relative file", file))
		}
		result.ChangedFiles = append(result.ChangedFiles, clean)
	}
	slices.Sort(result.ChangedFiles)
	result.ChangedFiles = slices.Compact(result.ChangedFiles)

	if reason := checkFullSuitePatterns(result.ChangedFiles, opts.FullSuitePatterns); reason != "" {
		return result.full(reason)
	}
	for _, rule := range opts.PathRules {
		if !validPattern(rule.Pattern) || (!rule.FullSuite && len(rule.Packages) == 0) {
			return result.full(fmt.Sprintf("invalid path rule for %q", rule.Pattern))
		}
	}

	graph, err := discover(ctx, root)
	if err != nil {
		return result.full(fmt.Sprintf("cannot discover Go packages: %v", err))
	}
	result.TotalPackages = len(graph.forward)
	direct := make(map[string]struct{})
	for _, file := range result.ChangedFiles {
		if strings.HasSuffix(file, ".go") {
			dir := path.Dir(file)
			if _, ok := graph.forward[dir]; !ok {
				return result.full(fmt.Sprintf("changed Go file %q has no discovered package", file))
			}
			direct[dir] = struct{}{}
			continue
		}
		matched := false
		for _, rule := range opts.PathRules {
			if !matches(rule.Pattern, file) {
				continue
			}
			if rule.FullSuite {
				return result.full(fmt.Sprintf("changed file %q matched full-suite path rule %q", file, rule.Pattern))
			}
			matched = true
			for _, pkg := range rule.Packages {
				dir := path.Clean(pkg)
				if _, ok := graph.forward[dir]; pkg == "" || !ok {
					return result.full(fmt.Sprintf("path rule %q targets unknown package %q", rule.Pattern, pkg))
				}
				direct[dir] = struct{}{}
			}
		}
		if !matched {
			return result.full(fmt.Sprintf("unrecognized non-Go change %q (no matching path rule)", file))
		}
	}
	if len(direct) == 0 {
		return result.full("no affected Go packages identified")
	}

	result.DirectPackages = testArgs(direct)
	result.AffectedPackages = testArgs(graph.affected(direct))
	result.Ratio = float64(len(result.AffectedPackages)) / float64(result.TotalPackages)
	if result.Ratio > maxRatio {
		return result.full(fmt.Sprintf("affected-package ratio %.3g exceeds maximum %.3g", result.Ratio, maxRatio))
	}
	result.Mode = "selective"
	result.Packages = result.AffectedPackages
	return result
}

func (r Result) full(reason string) Result {
	r.Mode = "full"
	r.FullSuite = true
	r.FallbackReason = reason
	r.Packages = []string{"./..."}
	return r
}

func checkFullSuitePatterns(files, extraPatterns []string) string {
	for _, pattern := range extraPatterns {
		if !validPattern(pattern) {
			return fmt.Sprintf("invalid full-suite pattern %q", pattern)
		}
	}
	for _, file := range files {
		for _, patterns := range [][]string{fullSuitePatterns, extraPatterns} {
			for _, pattern := range patterns {
				if matches(pattern, file) {
					return fmt.Sprintf("changed file %q matched full-suite pattern %q", file, pattern)
				}
			}
		}
	}
	return ""
}

func validPattern(pattern string) bool {
	pattern = normalizePattern(pattern)
	_, err := path.Match(pattern, "")
	return pattern != "." && fs.ValidPath(pattern) && err == nil
}

func normalizePattern(pattern string) string {
	return strings.TrimSuffix(strings.TrimPrefix(pattern, "./"), "/")
}

func matches(pattern, file string) bool {
	pattern = normalizePattern(pattern)
	// A matching directory covers all descendants, without treating "assets"
	// as a prefix of "assets-old" or making * span slashes.
	for file != "." {
		if matched, _ := path.Match(pattern, file); matched {
			return true
		}
		file = path.Dir(file)
	}
	return false
}

func testArgs(dirs map[string]struct{}) []string {
	args := make([]string, 0, len(dirs))
	for dir := range dirs {
		if dir != "." {
			dir = "./" + dir
		}
		args = append(args, dir)
	}
	slices.Sort(args)
	return args
}
