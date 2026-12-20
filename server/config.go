// Copyright 2018 Drone.IO Inc.
// Copyright 2021 Informatyka Boguslawski sp. z o.o. sp.k., http://www.ib.pl/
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

package server

import (
	"time"

	"github.com/wsoltysiak-byte/cheetah/v3/server/cache"
	"github.com/wsoltysiak-byte/cheetah/v3/server/logging"
	"github.com/wsoltysiak-byte/cheetah/v3/server/model"
	"github.com/wsoltysiak-byte/cheetah/v3/server/pipeline/split"
	"github.com/wsoltysiak-byte/cheetah/v3/server/scheduler"
	"github.com/wsoltysiak-byte/cheetah/v3/server/services"
	"github.com/wsoltysiak-byte/cheetah/v3/server/services/log"
	"github.com/wsoltysiak-byte/cheetah/v3/server/services/permissions"
)

// TrustRoutingConfig controls server-assigned backend labels on workflow tasks.
type TrustRoutingConfig struct {
	Enabled        bool
	LabelKey       string
	TrustedValue   string
	UntrustedValue string
	SandboxRepos   []string
}

var Config = struct {
	Services struct {
		Scheduler  scheduler.Scheduler
		Logs       logging.Log
		Membership cache.MembershipService
		Manager    services.Manager
		LogStore   log.Service
	}
	Server struct {
		// InstanceID identifies this server process among servers that share one database,
		// for example to know which server holds a lock. It changes with each start.
		InstanceID            string
		JWTSecret             string
		Key                   string
		Cert                  string
		OAuthHost             string
		Host                  string
		WebhookHost           string
		Port                  string
		PortTLS               string
		AgentToken            string
		StatusContext         string
		StatusContextFormat   string
		SessionExpires        time.Duration
		RootPath              string
		CustomCSSFile         string
		CustomJsFile          string
		AsyncRepositoryUpdate bool
		WebhookSyncTimeout    time.Duration
		// ScopedAgentTokens enables repo- and operation-scoped API tokens.
		ScopedAgentTokens bool
		// ScopedAgentTriggerRateLimit is the per-token trigger and restart limit per minute; 0 disables it.
		ScopedAgentTriggerRateLimit uint
	}
	Agent struct {
		DisableUserRegisteredAgentRegistration bool
	}
	WebUI struct {
		EnableSwagger           bool
		SkipVersionCheck        bool
		MaxPipelineLogLineCount uint
	}
	Prometheus struct {
		AuthToken string
	}
	Pipeline struct {
		AuthenticatePublicRepos             bool
		DefaultAllowPullRequests            bool
		DefaultCancelPreviousPipelineEvents []model.WebhookEvent
		DefaultApprovalMode                 model.ApprovalMode
		DefaultWorkflowLabels               map[string]string
		TrustRouting                        TrustRoutingConfig
		SplitWorkflow                       split.Config
		DefaultClonePlugin                  string
		TrustedClonePlugins                 []string
		Volumes                             []string
		Networks                            []string
		PrivilegedPlugins                   []string
		DefaultTimeout                      int64
		MaxTimeout                          int64
		Proxy                               struct {
			No    string
			HTTP  string
			HTTPS string
		}
		ConfigPaths      []string
		ConfigExtensions []string
		// TODO: remove with version 4.x
		ForceIgnoreServiceFailure bool
	}
	Permissions struct {
		Open            bool
		Admins          *permissions.Admins
		Orgs            *permissions.Orgs
		OwnersAllowlist *permissions.OwnersAllowlist
	}
}{}
