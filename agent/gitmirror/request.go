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

package gitmirror

import (
	"errors"
	"fmt"
	"path"
	"strconv"
	"strings"
)

// ErrUnsupported reports a clone the mirror does not handle, e.g. an SSH
// remote, sparse checkout or a repository with submodules. Callers run the
// normal clone instead.
var ErrUnsupported = errors.New("not supported by the git mirror")

func unsupported(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrUnsupported, fmt.Sprintf(format, args...))
}

// Request describes one checkout into a workspace.
type Request struct {
	// Forge and RepoID identify the repository on the server; together with
	// the credential-free remote URL they key the mirror directory.
	Forge  string
	RepoID string
	// Remote is the upstream clone URL. Embedded credentials are used for
	// the fetch only and never stored.
	Remote string
	// Commit is the full commit SHA to check out, unless Ref is set.
	Commit string
	// Ref is a fully qualified ref to fetch and check out instead of Commit.
	Ref string
	// CommitRef is an optional ref that contains Commit, e.g. refs/pull/1/head,
	// fetched when Commit is not reachable from the branches and tags.
	CommitRef string
	// Branch names the workspace branch HEAD points to.
	Branch string
	// Tags fetches all tags into the workspace.
	Tags bool
	// Depth limits the workspace history; 0 fetches the full history.
	Depth int
	// Submodules and LFS request those features; the mirror does not serve
	// them, so a repository using them is reported as ErrUnsupported.
	Submodules bool
	LFS        bool
	// ObjectFormat is "sha1" or "sha256".
	ObjectFormat string
	// Machine, Username and Password are netrc credentials, used only when
	// Machine matches the remote host.
	Machine  string
	Username string
	Password string
	// Env holds extra environment for the upstream fetch, e.g. proxies.
	Env []string
	// Workspace is the empty directory to populate.
	Workspace string
}

// supportedSettings lists the plugin-git settings whose behavior the mirror
// reproduces or which have no effect on it. Any other setting falls back to
// the clone plugin.
var supportedSettings = map[string]bool{
	"PLUGIN_DEPTH":                    true,
	"PLUGIN_TAGS":                     true,
	"PLUGIN_PARTIAL":                  true,
	"PLUGIN_RECURSIVE":                true,
	"PLUGIN_LFS":                      true,
	"PLUGIN_BRANCH":                   true,
	"PLUGIN_REF":                      true,
	"PLUGIN_SHA":                      true,
	"PLUGIN_REMOTE":                   true,
	"PLUGIN_OBJECT_FORMAT":            true,
	"PLUGIN_ATTEMPTS":                 true,
	"PLUGIN_BACKOFF":                  true,
	"PLUGIN_SUBMODULE_OVERRIDE":       true, // only used with submodules, which fall back
	"PLUGIN_SUBMODULE_UPDATE_REMOTE":  true,
	"PLUGIN_SUBMODULES_UPDATE_REMOTE": true,
	"PLUGIN_SUBMODULE_PARTIAL":        true,
	"PLUGIN_SUBMODULES_PARTIAL":       true,
}

var proxyVars = []string{"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "ALL_PROXY", "http_proxy", "https_proxy", "no_proxy", "all_proxy"}

// IsGitPluginImage reports whether image is a plugin-git image, the clone
// plugin whose settings RequestFromEnvironment understands.
func IsGitPluginImage(image string) bool {
	name, _, _ := strings.Cut(image, "@")
	name = path.Base(name)
	name, _, _ = strings.Cut(name, ":")
	return name == "plugin-git"
}

// RequestFromEnvironment builds a request from the environment of a
// plugin-git clone step, applying the plugin's defaults. Settings the mirror
// cannot reproduce return ErrUnsupported. Workspace is left for the caller.
func RequestFromEnvironment(env map[string]string) (Request, error) {
	for key := range env {
		if strings.HasPrefix(key, "PLUGIN_") && !supportedSettings[key] {
			return Request{}, unsupported("clone setting %s", key)
		}
	}

	req := Request{
		Forge:     env["CI_FORGE_URL"],
		RepoID:    env["CI_REPO_ID"],
		Remote:    firstNonEmpty(env["PLUGIN_REMOTE"], env["CI_REPO_CLONE_URL"]),
		Commit:    firstNonEmpty(env["PLUGIN_SHA"], env["CI_COMMIT_SHA"]),
		Ref:       env["PLUGIN_REF"],
		CommitRef: env["CI_COMMIT_REF"],
		Branch:    firstNonEmpty(env["PLUGIN_BRANCH"], env["CI_COMMIT_BRANCH"], env["CI_REPO_DEFAULT_BRANCH"]),
		Machine:   env["CI_NETRC_MACHINE"],
		Username:  env["CI_NETRC_USERNAME"],
		Password:  env["CI_NETRC_PASSWORD"],
	}

	var err error
	var tagsSet bool
	if req.Tags, tagsSet, err = boolSetting(env, "PLUGIN_TAGS", false); err != nil {
		return Request{}, err
	}
	if !tagsSet && env["CI_PIPELINE_EVENT"] == "tag" {
		req.Tags = true
	}
	partial, _, err := boolSetting(env, "PLUGIN_PARTIAL", true)
	if err != nil {
		return Request{}, err
	}
	if req.Submodules, _, err = boolSetting(env, "PLUGIN_RECURSIVE", true); err != nil {
		return Request{}, err
	}
	if req.LFS, _, err = boolSetting(env, "PLUGIN_LFS", true); err != nil {
		return Request{}, err
	}

	if depth := strings.TrimSpace(env["PLUGIN_DEPTH"]); depth != "" {
		if req.Depth, err = strconv.Atoi(depth); err != nil || req.Depth < 0 {
			return Request{}, unsupported("clone depth %q", depth)
		}
	}
	// plugin-git: fetching tags disables the partial clone, a partial clone
	// fetches only the latest commit.
	if partial && !req.Tags {
		req.Depth = 1
	}

	switch req.ObjectFormat = env["PLUGIN_OBJECT_FORMAT"]; req.ObjectFormat {
	case "":
		req.ObjectFormat = "sha1"
		if len(req.Commit) == sha256HexLen {
			req.ObjectFormat = "sha256"
		}
	case "sha1", "sha256":
	default:
		return Request{}, unsupported("object format %q", req.ObjectFormat)
	}

	for _, name := range proxyVars {
		if value, ok := env[name]; ok {
			req.Env = append(req.Env, name+"="+value)
		}
	}

	return req, nil
}

func boolSetting(env map[string]string, key string, def bool) (value, set bool, err error) {
	raw, ok := env[key]
	if !ok || strings.TrimSpace(raw) == "" {
		return def, false, nil
	}
	value, err = strconv.ParseBool(strings.TrimSpace(raw))
	if err != nil {
		return false, true, unsupported("clone setting %s=%q", key, raw)
	}
	return value, true, nil
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
