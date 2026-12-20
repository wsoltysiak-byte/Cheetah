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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseSelectsMode(t *testing.T) {
	for _, key := range []string{"CHEETAH_BENCH_SERVER", "CHEETAH_BENCH_TOKEN", "CHEETAH_BENCH_REPO_A", "CHEETAH_BENCH_REPO_B"} {
		t.Setenv(key, "")
	}
	t.Setenv("WOODPECKER_BENCH_SERVER", "")

	cfg, err := parse([]string{"-pipelines", "a", "-concurrency", ""})
	require.NoError(t, err)
	assert.True(t, cfg.local, "an empty CHEETAH_BENCH_SERVER selects local mode")
	assert.Empty(t, cfg.levels)

	t.Setenv("CHEETAH_BENCH_SERVER", "https://ci.example.test")
	_, err = parse([]string{"-pipelines", "a"})
	assert.ErrorContains(t, err, "CHEETAH_BENCH_TOKEN")

	t.Setenv("CHEETAH_BENCH_TOKEN", "secret")
	_, err = parse([]string{"-pipelines", "a,b"})
	assert.ErrorContains(t, err, "-repo-")

	t.Setenv("CHEETAH_BENCH_REPO_A", "4")
	cfg, err = parse([]string{"-pipelines", "a,b", "-repo-b", "5", "-concurrency", "1,8"})
	require.NoError(t, err)
	assert.False(t, cfg.local)
	assert.Equal(t, map[string]int64{"a": 4, "b": 5}, cfg.repos)
	assert.Equal(t, []int{1, 8}, cfg.levels)

	_, err = parse([]string{"-local", "-pipelines", "a"})
	assert.ErrorContains(t, err, "mutually exclusive")
}
