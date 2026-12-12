// Copyright 2021 Woodpecker Authors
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

package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"text/template"

	"github.com/gin-gonic/gin"
	"github.com/rs/zerolog/log"

	"github.com/wsoltysiak-byte/cheetah/v3/server"
	"github.com/wsoltysiak-byte/cheetah/v3/server/router/middleware/session"
	"github.com/wsoltysiak-byte/cheetah/v3/shared/token"
	"github.com/wsoltysiak-byte/cheetah/v3/version"
)

func Config(c *gin.Context) {
	user := session.User(c)

	var csrf string
	if user != nil {
		t := token.New(token.CsrfToken)
		t.Set("user-id", strconv.FormatInt(user.ID, 10))
		csrf, _ = t.Sign(user.Hash)
	}

	var configPaths []string

	extensionsClean := make([]string, len(server.Config.Pipeline.ConfigExtensions))
	for i, e := range server.Config.Pipeline.ConfigExtensions {
		extensionsClean[i] = strings.TrimPrefix(e, ".")
	}

	extensions := strings.Join(extensionsClean, ",")
	for _, p := range server.Config.Pipeline.ConfigPaths {
		if strings.HasSuffix(p, "/") {
			// it's a directory -> add extensions
			configPaths = append(configPaths, fmt.Sprintf("%s*.{%s}", p, extensions))
		} else {
			configPaths = append(configPaths, p)
		}
	}

	configData := map[string]any{
		"user":                        user,
		"csrf":                        csrf,
		"version":                     version.String(),
		"skip_version_check":          server.Config.WebUI.SkipVersionCheck,
		"root_path":                   server.Config.Server.RootPath,
		"enable_swagger":              server.Config.WebUI.EnableSwagger,
		"user_registered_agents":      !server.Config.Agent.DisableUserRegisteredAgentRegistration,
		"max_pipeline_log_line_count": server.Config.WebUI.MaxPipelineLogLineCount,
		"default_config_paths":        configPaths,
		"perm_sync_interval":          int64(session.PermSyncInterval.Seconds()),
	}

	// default func map with json parser.
	funcMap := template.FuncMap{
		"json": func(v any) string {
			a, err := json.Marshal(v)
			if err != nil {
				log.Error().Err(err).Msg("could not marshal JSON")
				return ""
			}
			return string(a)
		},
	}

	c.Header("Content-Type", "text/javascript; charset=utf-8")
	tmpl := template.Must(template.New("").Funcs(funcMap).Parse(configTemplate))

	if err := tmpl.Execute(c.Writer, configData); err != nil {
		log.Error().Err(err).Msg("could not execute template")
		c.AbortWithStatus(http.StatusInternalServerError)
		return
	}

	c.Status(http.StatusOK)
}

const configTemplate = `
window.CHEETAH_USER = {{ json .user }};
window.CHEETAH_CSRF = "{{ .csrf }}";
window.CHEETAH_VERSION = "{{ .version }}";
window.CHEETAH_ROOT_PATH = "{{ .root_path }}";
window.CHEETAH_ENABLE_SWAGGER = {{ .enable_swagger }};
window.CHEETAH_SKIP_VERSION_CHECK = {{ .skip_version_check }}
window.CHEETAH_USER_REGISTERED_AGENTS = {{ .user_registered_agents }}
window.CHEETAH_MAX_PIPELINE_LOG_LINE_COUNT = {{ .max_pipeline_log_line_count }}
window.CHEETAH_DEFAULT_CONFIG_PATHS = {{ json .default_config_paths }}
window.CHEETAH_PERM_SYNC_INTERVAL = {{ .perm_sync_interval }}
`
