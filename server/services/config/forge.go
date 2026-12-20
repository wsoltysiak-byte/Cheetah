// Copyright 2024 Woodpecker Authors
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

package config

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"github.com/wsoltysiak-byte/cheetah/v3/server/forge"
	"github.com/wsoltysiak-byte/cheetah/v3/server/forge/types"
	"github.com/wsoltysiak-byte/cheetah/v3/server/model"
	"github.com/wsoltysiak-byte/cheetah/v3/server/store"
	"github.com/wsoltysiak-byte/cheetah/v3/shared/envx"
	"github.com/wsoltysiak-byte/cheetah/v3/shared/timing"
)

type forgeFetcher struct {
	store            store.Store
	cacheConfigPath  bool
	timeout          time.Duration
	retryCount       uint
	configPaths      []string
	configExtensions []string
}

func NewForge(store store.Store, timeout time.Duration, retries uint, configPaths, configExtensions []string) Service {
	cache, err := strconv.ParseBool(envx.Get("CHEETAH_CONFIG_PATH_CACHE"))
	return &forgeFetcher{
		store:            store,
		cacheConfigPath:  err != nil || cache,
		timeout:          timeout,
		retryCount:       retries,
		configPaths:      configPaths,
		configExtensions: configExtensions,
	}
}

func (f *forgeFetcher) Fetch(ctx context.Context, forge forge.Forge, user *model.User, repo *model.Repo, pipeline *model.Pipeline, oldConfigData []*types.FileMeta, restart bool) (files []*types.FileMeta, err error) {
	// On restart the new pipeline has no ID yet. The caller records the fetch
	// return against the new ID once it has been assigned.
	if timing.Enabled() && !restart && pipeline != nil && pipeline.ID > 0 {
		defer func() {
			timing.Record(pipeline.ID, "forge_config_fetch_return", "outcome", timing.Outcome(err))
		}()
	}

	// skip fetching if we are restarting and have the old config
	if restart && len(oldConfigData) > 0 {
		return oldConfigData, nil
	}

	ffc := &forgeFetcherContext{
		forgeFetcher: f,
		forge:        forge,
		user:         user,
		repo:         repo,
		pipeline:     pipeline,
	}

	config := strings.TrimSpace(repo.Config)
	// try to fetch multiple times
	for i := 0; i < int(f.retryCount); i++ {
		files, err = ffc.fetch(ctx, config)
		if err != nil {
			log.Trace().Err(err).Msgf("Fetching config files: Attempt #%d failed", i+1)
		} else {
			break
		}
	}

	if timeoutErr, ok := errors.AsType[*types.ErrConfigFetchTimeout](err); ok {
		timeoutErr.Attempts = f.retryCount
	}

	return files, err
}

type forgeFetcherContext struct {
	*forgeFetcher
	forge    forge.Forge
	user     *model.User
	repo     *model.Repo
	pipeline *model.Pipeline
}

// fetch attempts to fetch the configuration file(s) for the given config string.
func (f *forgeFetcherContext) fetch(c context.Context, config string) ([]*types.FileMeta, error) {
	ctx, cancel := context.WithTimeout(c, f.timeout)
	defer cancel()

	if len(config) > 0 {
		log.Trace().Msgf("configFetcher[%s]: use user config '%s'", f.repo.FullName, config)

		// could be adapted to allow the user to supply a list like we do in the defaults
		configs := []string{config}

		fileMetas, _, err := f.getFirstAvailableConfig(ctx, configs, "")
		if err == nil {
			return fileMetas, nil
		}
		if f.timedOut(c, ctx) {
			return nil, &types.ErrConfigFetchTimeout{Timeout: f.timeout, Configs: configs}
		}

		return nil, fmt.Errorf("user defined config '%s' not found: %w", config, err)
	}

	log.Trace().Msgf("configFetcher[%s]: user did not define own config, following default procedure", f.repo.FullName)
	var cachedPath string
	// Only use hints from the current default search list.
	if f.cacheConfigPath && slices.Contains(f.configPaths, f.repo.LastConfigPath) {
		cachedPath = f.repo.LastConfigPath
	}
	fileMetas, path, err := f.getFirstAvailableConfig(ctx, f.configPaths, cachedPath)
	if err == nil {
		// Workflow previews do not have a persisted pipeline and must stay read-only.
		if f.cacheConfigPath && path != f.repo.LastConfigPath && f.pipeline != nil && f.pipeline.ID > 0 {
			if err := f.store.UpdateRepoLastConfigPath(c, f.repo.ID, path); err != nil {
				log.Warn().Err(err).Str("repo", f.repo.FullName).Msg("could not cache default config path")
			}
		}
		return fileMetas, nil
	}
	if f.timedOut(c, ctx) {
		return nil, &types.ErrConfigFetchTimeout{Timeout: f.timeout, Configs: f.configPaths}
	}

	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	default:
		return nil, fmt.Errorf("configFetcher: fallback did not find config: %w", err)
	}
}

// timedOut reports whether the attempt context hit the forge timeout while the parent context is still alive.
func (f *forgeFetcherContext) timedOut(parent, attempt context.Context) bool {
	return parent.Err() == nil && errors.Is(attempt.Err(), context.DeadlineExceeded)
}

func (f *forgeFetcherContext) filterPipelineFiles(files []*types.FileMeta) []*types.FileMeta {
	var res []*types.FileMeta

	for _, file := range files {
		if slices.Contains(f.configExtensions, filepath.Ext(file.Name)) {
			res = append(res, file)
		}
	}

	slices.SortFunc(res, func(a, b *types.FileMeta) int {
		return strings.Compare(a.Name, b.Name)
	})

	return res
}

func (f *forgeFetcherContext) fetchConfigPath(c context.Context, path string) ([]*types.FileMeta, error) {
	log.Trace().Msgf("fetching %s from forge", path)
	if dir, ok := strings.CutSuffix(path, "/"); ok {
		files, err := f.forge.Dir(c, f.user, f.repo, f.pipeline, dir)
		if errors.Is(err, types.ErrNotImplemented) {
			log.Debug().Msg("Could not fetch config folder as forge adapter did not implement it")
			return nil, nil
		}
		if err != nil {
			if !errors.Is(err, &types.ErrConfigNotFound{}) {
				log.Error().Err(err).Str("repo", f.repo.FullName).Str("user", f.user.Login).Msg("could not get folder from forge")
			}
			return nil, err
		}
		if files := f.filterPipelineFiles(files); len(files) != 0 {
			log.Trace().Msgf("configFetcher[%s]: found %d files in '%s'", f.repo.FullName, len(files), path)
			return files, nil
		}
	}

	file, err := f.forge.File(c, f.user, f.repo, f.pipeline, path)
	if err != nil || len(file) == 0 {
		return nil, err
	}
	log.Trace().Msgf("configFetcher[%s]: found file '%s'", f.repo.FullName, path)
	return []*types.FileMeta{{Name: path, Data: file}}, nil
}

func (f *forgeFetcherContext) getFirstAvailableConfig(c context.Context, configs []string, cachedPath string) ([]*types.FileMeta, string, error) {
	var forgeErr []error
	probe := func(path string) []*types.FileMeta {
		files, err := f.fetchConfigPath(c, path)
		if err != nil && !errors.Is(err, &types.ErrConfigNotFound{}) {
			forgeErr = append(forgeErr, err)
		}
		return files
	}

	if cachedPath != "" {
		if files := probe(cachedPath); len(files) != 0 {
			return files, cachedPath, nil
		}
	}
	for _, path := range configs {
		if cachedPath != "" && path == cachedPath {
			continue
		}
		if files := probe(path); len(files) != 0 {
			return files, path, nil
		}
	}

	if len(forgeErr) != 0 {
		return nil, "", errors.Join(forgeErr...)
	}
	return nil, "", &types.ErrConfigNotFound{Configs: configs}
}
