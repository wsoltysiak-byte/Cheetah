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

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wsoltysiak-byte/cheetah/v3/bench/ab"
	"github.com/wsoltysiak-byte/cheetah/v3/server/model"
)

const (
	testCommit = "0123456789abcdef0123456789abcdef01234567"
	helperEnv  = "CHEETAH_BENCH_AB_TEST_RESET_LOG"
	testSecret = "s3cret-token"
)

// TestMain turns the test binary into the no-op reset executable.
func TestMain(m *testing.M) {
	if log := os.Getenv(helperEnv); log != "" {
		f, err := os.OpenFile(log, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			os.Exit(2)
		}
		_, _ = f.WriteString(strings.Join(os.Args[1:], " ") + "\n")
		_ = f.Close()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func baseArgs(extra ...string) []string {
	return append([]string{"-track", "linux-epyc", "-commit", testCommit, "-cpu", "8", "-memory-gb", "16"}, extra...)
}

func clearEnv(t *testing.T) {
	for _, key := range []string{"CHEETAH_BENCH_SERVER", "CHEETAH_BENCH_TOKEN", "WOODPECKER_BENCH_SERVER", "WOODPECKER_BENCH_TOKEN"} {
		t.Setenv(key, "")
	}
}

func TestDryRunPrintsPlanWithoutWriting(t *testing.T) {
	clearEnv(t)
	dir := t.TempDir()
	var out bytes.Buffer
	err := run(context.Background(), baseArgs("-dry-run", "-out", dir, "-cold-runs", "2", "-warm-runs", "5", "-concurrency", "2", "-arms", "cheetah-dagger,cheetah-alone", "-repo-alone", "7"), &out)
	require.NoError(t, err)

	var plan ab.Plan
	require.NoError(t, json.Unmarshal(out.Bytes(), &plan))
	assert.Equal(t, ab.TrackLinuxEPYC, plan.Track)
	assert.Equal(t, testCommit, plan.Commit)
	assert.Equal(t, "main", plan.Branch)
	assert.Equal(t, "none", plan.RegistryMirror)
	require.Len(t, plan.Arms, 2)
	assert.Equal(t, ab.ArmAlone, plan.Arms[0].Arm)
	assert.EqualValues(t, 7, plan.Arms[0].RepoID)
	assert.Zero(t, plan.Arms[1].RepoID)
	// per arm: 2 cold runs, warm batches 2+2+1.
	assert.Len(t, plan.Steps, 2*(2+3))
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Empty(t, entries)
}

func TestDryRunMarkdownAndJSON(t *testing.T) {
	clearEnv(t)
	jsonPath := filepath.Join(t.TempDir(), "nested", "plan.json")
	var out bytes.Buffer
	require.NoError(t, run(t.Context(), baseArgs(
		"--dry-run", "--track", "mac-native", "--repo-buildkit", "8",
		"--out-json", jsonPath, "--out-md", "-",
	), &out))
	assert.Contains(t, out.String(), "# Phase 4 A/B: Pipeline D on mac-native")
	assert.Contains(t, out.String(), "| cheetah-buildkit | 8 |")
	assert.Contains(t, out.String(), "PENDING (not yet run)")
	data, err := os.ReadFile(jsonPath)
	require.NoError(t, err)
	var plan ab.Plan
	require.NoError(t, json.Unmarshal(data, &plan))
	assert.Equal(t, ab.TrackMacNative, plan.Track)
	assert.Equal(t, ab.Budget{CPUCores: 8, MemoryGB: 16, Concurrency: 1}, plan.Budget)
	require.Len(t, plan.Arms, 3)
	assert.EqualValues(t, 8, plan.Arms[1].RepoID)
}

func TestParseErrors(t *testing.T) {
	clearEnv(t)
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"no track", []string{"-commit", testCommit}, "-track"},
		{"bad track", []string{"-track", "mainframe"}, "unknown hardware track"},
		{"no commit", []string{"-track", "linux-epyc"}, "-commit"},
		{"short commit", baseArgs("-commit", "abc123"), "full 40- or 64-character"},
		{"no budget", []string{"-track", "linux-epyc", "-commit", testCommit}, "-cpu"},
		{"bad arm", baseArgs("-arms", "cheetah-nope"), "unknown arm"},
		{"bad repo", baseArgs("-repo-alone", "0"), "-repo-alone"},
		{"invalid concurrency", baseArgs("--concurrency", "-1", "--dry-run"), "budget must be positive"},
		{"invalid memory", baseArgs("--memory-gb", "-1", "--dry-run"), "-memory-gb"},
		{"duplicate output", baseArgs("--out-json", "-", "--out-md", "-", "--dry-run"), "different destinations"},
		{"zero warm runs", baseArgs("-warm-runs", "0"), "at least 1"},
		{"empty mirror", baseArgs("-registry-mirror", ""), "registry mirror"},
		{"extra args", baseArgs("extra"), "unexpected arguments"},
		{"merge with dry-run", []string{"-merge", "a.json", "-dry-run"}, "mutually exclusive"},
		{"merge with run flag", []string{"-merge", "a.json", "-track", "linux-epyc"}, "-track"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := run(context.Background(), tt.args, &bytes.Buffer{})
			assert.ErrorContains(t, err, tt.want)
		})
	}
}

func TestExecuteRequiresExternalSetup(t *testing.T) {
	clearEnv(t)
	dir := t.TempDir()
	args := func(extra ...string) []string {
		return baseArgs(append([]string{"-out", dir, "-repo-alone", "1", "-repo-buildkit", "2", "-repo-dagger", "3"}, extra...)...)
	}
	err := run(context.Background(), baseArgs("-out", dir, "-repo-alone", "1"), &bytes.Buffer{})
	assert.ErrorContains(t, err, "needs a repo ID")

	err = run(context.Background(), args(), &bytes.Buffer{})
	assert.ErrorContains(t, err, "-server")

	t.Setenv("CHEETAH_BENCH_SERVER", "http://127.0.0.1:1")
	err = run(context.Background(), args(), &bytes.Buffer{})
	assert.ErrorContains(t, err, "CHEETAH_BENCH_TOKEN")

	t.Setenv("CHEETAH_BENCH_TOKEN", testSecret)
	err = run(context.Background(), args(), &bytes.Buffer{})
	assert.ErrorContains(t, err, "-reset")

	err = run(context.Background(), args("-reset", filepath.Join(dir, "missing")), &bytes.Buffer{})
	assert.Error(t, err)
	assert.NotContains(t, err.Error(), testSecret)

	entries, readErr := os.ReadDir(dir)
	require.NoError(t, readErr)
	assert.Empty(t, entries, "failed runs write nothing")
}

type fakeServer struct {
	mu       sync.Mutex
	auth     map[string]bool
	branches map[string]bool
	repos    map[string]int64
}

func newFakeServer(t *testing.T) (*httptest.Server, *fakeServer) {
	fake := &fakeServer{auth: map[string]bool{}, branches: map[string]bool{}, repos: map[string]int64{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		fake.auth[r.Header.Get("Authorization")] = true
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		if len(parts) < 4 || parts[0] != "api" || parts[1] != "repos" || parts[3] != "pipelines" {
			http.NotFound(w, r)
			return
		}
		repo := parts[2]
		number := fake.repos[repo]
		if r.Method == http.MethodPost {
			var opts model.PipelineOptions
			_ = json.NewDecoder(r.Body).Decode(&opts)
			fake.branches[opts.Branch] = true
			number++
			fake.repos[repo] = number
		} else if len(parts) == 5 {
			number, _ = strconv.ParseInt(parts[4], 10, 64)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(model.Pipeline{
			ID: number + 1000, Number: number, Status: model.StatusSuccess, Commit: testCommit,
			Branch: "release", Created: 99, Started: 100, Finished: 103,
		})
	}))
	t.Cleanup(srv.Close)
	return srv, fake
}

func TestExecuteAgainstServerResetsColdRunsAndWritesReport(t *testing.T) {
	clearEnv(t)
	srv, fake := newFakeServer(t)
	t.Setenv("CHEETAH_BENCH_TOKEN", "must-be-overridden")
	resetLog := filepath.Join(t.TempDir(), "reset.log")
	t.Setenv(helperEnv, resetLog)
	exe, err := os.Executable()
	require.NoError(t, err)

	dir := filepath.Join(t.TempDir(), "nested", "results")
	jsonPath := filepath.Join(dir, "measurement.json")
	mdPath := filepath.Join(dir, "comparison.md")
	var out bytes.Buffer
	err = run(context.Background(), baseArgs(
		"--server", srv.URL, "--token", testSecret, "--out-json", jsonPath, "--out-md", mdPath,
		"-reset", exe, "-branch", "release", "-poll", "1ms",
		"-cold-runs", "2", "-warm-runs", "3", "-concurrency", "2",
		"-arms", "cheetah-alone,cheetah-dagger", "-repo-alone", "11", "-repo-dagger", "13",
	), &out)
	require.NoError(t, err)

	assert.Equal(t, "wrote "+jsonPath+" and "+mdPath+"\n", out.String())
	assert.NotContains(t, out.String(), testSecret)

	data, err := os.ReadFile(jsonPath)
	require.NoError(t, err)
	var report ab.Report
	require.NoError(t, json.Unmarshal(data, &report))
	assert.Equal(t, ab.TrackLinuxEPYC, report.Track)
	assert.Equal(t, testCommit, report.Commit)
	require.Len(t, report.Arms, 2)
	assert.Equal(t, ab.ArmDagger, report.Arms[1].Arm)
	assert.Len(t, report.Arms[0].Cold.Samples, 2)
	assert.Len(t, report.Arms[0].Warm.Samples, 3)
	md, err := os.ReadFile(mdPath)
	require.NoError(t, err)
	assert.Contains(t, string(md), "cheetah-dagger")
	assert.NotContains(t, string(md)+string(data), testSecret)

	logged, err := os.ReadFile(resetLog)
	require.NoError(t, err)
	assert.Equal(t, "cheetah-alone\ncheetah-alone\ncheetah-dagger\ncheetah-dagger\n", string(logged), "one reset per cold run, arm as sole argument")
	assert.Equal(t, map[string]bool{"Bearer " + testSecret: true}, fake.auth)
	assert.Equal(t, map[string]bool{"release": true}, fake.branches)
	assert.Equal(t, map[string]int64{"11": 5, "13": 5}, fake.repos)

	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Len(t, entries, 2, "no temporary files remain")

	// A single-report merge is valid and writes under -name.
	mergedDir := t.TempDir()
	out.Reset()
	require.NoError(t, run(context.Background(), []string{"-merge", jsonPath, "-out", mergedDir, "-name", "merged"}, &out))
	assert.Equal(t, "wrote "+filepath.Join(mergedDir, "merged.json")+" and "+filepath.Join(mergedDir, "merged.md")+"\n", out.String())
}

func TestResetFailureAbortsWithoutFiles(t *testing.T) {
	clearEnv(t)
	srv, _ := newFakeServer(t)
	t.Setenv("CHEETAH_BENCH_SERVER", srv.URL)
	t.Setenv("CHEETAH_BENCH_TOKEN", testSecret)
	dir := t.TempDir()
	// A directory is not executable.
	err := run(context.Background(), baseArgs("-out", dir, "-reset", dir, "-arms", "cheetah-alone", "-repo-alone", "1", "-poll", "1ms"), &bytes.Buffer{})
	require.Error(t, err)
	assert.ErrorContains(t, err, "cheetah-alone")
	entries, readErr := os.ReadDir(dir)
	require.NoError(t, readErr)
	assert.Empty(t, entries)
}

func TestMergeRejectsBadInput(t *testing.T) {
	dir := t.TempDir()
	bad := filepath.Join(dir, "bad.json")
	require.NoError(t, os.WriteFile(bad, []byte("{"), 0o644))
	err := run(context.Background(), []string{"-merge", bad, "-out", dir}, &bytes.Buffer{})
	assert.ErrorContains(t, err, "decode")
	err = run(context.Background(), []string{"-merge", filepath.Join(dir, "none.json"), "-out", dir}, &bytes.Buffer{})
	assert.Error(t, err)
}
