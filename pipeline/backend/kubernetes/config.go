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

package kubernetes

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/rs/zerolog/log"
	"github.com/urfave/cli/v3"
	"github.com/wsoltysiak-byte/cheetah/v3/pipeline/backend/common/cache"
	"github.com/wsoltysiak-byte/cheetah/v3/pipeline/backend/types"
	kube_core_v1 "k8s.io/api/core/v1"
	kube_meta_v1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/yaml"
)

type config struct {
	Namespace                       string
	EnableNamespacePerOrg           bool
	ClusterDomain                   string
	StorageClass                    string
	VolumeSize                      string
	StorageRwx                      bool
	WorkspaceEmptyDir               *kube_core_v1.EmptyDirVolumeSource
	Cache                           *cache.Manager
	PodLabels                       map[string]string
	PodLabelsAllowFromStep          bool
	PodAnnotations                  map[string]string
	PodAnnotationsAllowFromStep     bool
	PodNodeSelector                 map[string]string
	PodNodeSelectorAllowFromStep    bool
	PodTolerationsAllowFromStep     bool
	PodTolerations                  []Toleration
	PodAffinity                     *kube_core_v1.Affinity
	PodAffinityAllowFromStep        bool
	RuntimeClassAllowFromStep       bool
	ImagePullSecretNames            []string
	SecurityContext                 SecurityContextConfig
	NativeSecretsAllowFromStep      bool
	ServiceAccountNameAllowFromStep bool
	PriorityClassName               string
	StopTimeout                     int64
	PermissionInitImage             string
	EnableUserNamespaces            bool
}

func (c *config) GetNamespace(orgID int64) string {
	if c.EnableNamespacePerOrg {
		return strings.ToLower(fmt.Sprintf("%s-%s", c.Namespace, strconv.FormatInt(orgID, 10)))
	}
	return c.Namespace
}

type SecurityContextConfig struct {
	RunAsNonRoot                    bool
	FSGroup                         *int64
	OverrideNonRootInUserNamespaces bool
}

func (c *config) newDefaultDeleteOptions() kube_meta_v1.DeleteOptions {
	propagationPolicy := kube_meta_v1.DeletePropagationBackground

	return kube_meta_v1.DeleteOptions{
		GracePeriodSeconds: &c.StopTimeout,
		PropagationPolicy:  &propagationPolicy,
	}
}

func configFromCliContext(ctx context.Context) (*config, error) {
	if ctx != nil {
		if c, ok := ctx.Value(types.CliCommand).(*cli.Command); ok {
			cacheManager, err := cache.FromCLI(c, cacheMountsFlag)
			if err != nil {
				return nil, err
			}
			config := config{
				Cache:                        cacheManager,
				Namespace:                    c.String("backend-k8s-namespace"),
				EnableNamespacePerOrg:        c.Bool("backend-k8s-namespace-per-org"),
				ClusterDomain:                c.String("backend-k8s-cluster-domain"),
				StorageClass:                 c.String("backend-k8s-storage-class"),
				VolumeSize:                   c.String("backend-k8s-volume-size"),
				StorageRwx:                   c.Bool("backend-k8s-storage-rwx"),
				PriorityClassName:            c.String("backend-k8s-priority-class"),
				PodLabels:                    make(map[string]string), // just init empty map to prevent nil panic
				PodLabelsAllowFromStep:       c.Bool("backend-k8s-pod-labels-allow-from-step"),
				PodAnnotations:               make(map[string]string), // just init empty map to prevent nil panic
				PodAnnotationsAllowFromStep:  c.Bool("backend-k8s-pod-annotations-allow-from-step"),
				PodTolerationsAllowFromStep:  c.Bool("backend-k8s-pod-tolerations-allow-from-step"),
				PodNodeSelectorAllowFromStep: c.Bool("backend-k8s-pod-node-selector-allow-from-step"),
				PodNodeSelector:              make(map[string]string), // just init empty map to prevent nil panic
				PodAffinityAllowFromStep:     c.Bool("backend-k8s-pod-affinity-allow-from-step"),
				RuntimeClassAllowFromStep:    c.Bool("backend-k8s-runtime-class-allow-from-step"),
				ImagePullSecretNames:         c.StringSlice("backend-k8s-pod-image-pull-secret-names"),
				SecurityContext: SecurityContextConfig{
					RunAsNonRoot:                    c.Bool("backend-k8s-secctx-nonroot"), // cspell:words secctx nonroot
					FSGroup:                         newInt64(defaultFSGroup),
					OverrideNonRootInUserNamespaces: c.Bool("backend-k8s-user-namespaces-override-secctx-nonroot"), // cspell:words secctx nonroot
				},
				EnableUserNamespaces:            c.Bool("backend-k8s-user-namespaces"),
				NativeSecretsAllowFromStep:      c.Bool("backend-k8s-allow-native-secrets"),
				ServiceAccountNameAllowFromStep: c.Bool("backend-k8s-service-account-name-allow-from-step"),
				StopTimeout:                     c.Int64("backend-k8s-stop-timeout"),
				PermissionInitImage:             c.String("backend-k8s-permission-init-image"),
			}
			if c.Bool("backend-k8s-workspace-emptydir") {
				emptyDir, err := newWorkspaceEmptyDir(c.Bool("backend-k8s-workspace-emptydir-memory"), c.String("backend-k8s-workspace-emptydir-size-limit"))
				if err != nil {
					return nil, err
				}
				config.WorkspaceEmptyDir = emptyDir
			}
			// Unmarshal label and annotation settings here to ensure they're valid on startup
			if labels := c.String("backend-k8s-pod-labels"); labels != "" {
				if err := yaml.Unmarshal([]byte(labels), &config.PodLabels); err != nil {
					log.Error().Err(err).Msgf("could not unmarshal pod labels '%s'", c.String("backend-k8s-pod-labels"))
					return nil, err
				}
			}
			if annotations := c.String("backend-k8s-pod-annotations"); annotations != "" {
				if err := yaml.Unmarshal([]byte(c.String("backend-k8s-pod-annotations")), &config.PodAnnotations); err != nil {
					log.Error().Err(err).Msgf("could not unmarshal pod annotations '%s'", c.String("backend-k8s-pod-annotations"))
					return nil, err
				}
			}
			if nodeSelector := c.String("backend-k8s-pod-node-selector"); nodeSelector != "" {
				if err := yaml.Unmarshal([]byte(nodeSelector), &config.PodNodeSelector); err != nil {
					log.Error().Err(err).Msgf("could not unmarshal pod node selector '%s'", nodeSelector)
					return nil, err
				}
			}
			if podTolerations := c.String("backend-k8s-pod-tolerations"); podTolerations != "" {
				if err := yaml.Unmarshal([]byte(podTolerations), &config.PodTolerations); err != nil {
					log.Error().Err(err).Msgf("could not unmarshal pod tolerations '%s'", podTolerations)
					return nil, err
				}
			}
			if podAffinity := c.String("backend-k8s-pod-affinity"); podAffinity != "" {
				if err := yaml.Unmarshal([]byte(podAffinity), &config.PodAffinity); err != nil {
					log.Error().Err(err).Msgf("could not unmarshal pod affinity '%s'", podAffinity)
					return nil, err
				}
			}

			return &config, nil
		}
	}

	return nil, types.ErrNoCliContextFound
}
