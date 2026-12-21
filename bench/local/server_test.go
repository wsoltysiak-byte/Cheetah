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

package local

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// The tests exercise real pipeline commands, not cold-build performance.
// Reuse Go's build cache so each fixture doesn't recompile the standard library.
func fixtureGoBuildCache(t *testing.T) string {
	t.Helper()
	out, err := exec.CommandContext(t.Context(), "go", "env", "GOCACHE").Output()
	require.NoError(t, err)
	return strings.TrimSpace(string(out))
}

func TestLocalServerRunsFixtures(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	srv, err := start(ctx, Options{Dir: t.TempDir(), Concurrency: 2}, false, fixtureGoBuildCache(t))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, srv.Close()) })

	call := func(method, path, body string) (int, []byte) {
		req, err := http.NewRequestWithContext(ctx, method, srv.URL+path, strings.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+srv.Token)
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		var buf bytes.Buffer
		_, err = buf.ReadFrom(resp.Body)
		require.NoError(t, err)
		return resp.StatusCode, buf.Bytes()
	}
	wait := func(repo string, number int64) string {
		for ctx.Err() == nil {
			code, body := call(http.MethodGet, fmt.Sprintf("/api/repos/%d/pipelines/%d", srv.RepoIDs[repo], number), "")
			require.Equal(t, http.StatusOK, code, string(body))
			var p struct{ Status string }
			require.NoError(t, json.Unmarshal(body, &p))
			switch p.Status {
			case "success", "failure", "error", "killed":
				return p.Status
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatal(ctx.Err())
		return ""
	}
	trigger := func(repo, body string) int64 {
		code, resp := call(http.MethodPost, fmt.Sprintf("/api/repos/%d/pipelines", srv.RepoIDs[repo]), body)
		require.Equal(t, http.StatusOK, code, string(resp))
		var p struct{ Number int64 }
		require.NoError(t, json.Unmarshal(resp, &p))
		return p.Number
	}

	require.Equal(t, "success", wait("a", trigger("a", `{"branch":"main"}`)))
	number, err := srv.Webhook(ctx)
	require.NoError(t, err)
	require.Equal(t, "success", wait("a", number))
	require.Equal(t, "success", wait("b", trigger("b", `{"branch":"main"}`)))
	require.Equal(t, "failure", wait("c-fail", trigger("c-fail", `{"branch":"main","variables":{"BENCH_FAIL":"1"}}`)))
}
