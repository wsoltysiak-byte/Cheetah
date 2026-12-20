// Copyright 2022 Woodpecker Authors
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

package pipeline

import (
	"context"
	"errors"
	"fmt"

	"github.com/rs/zerolog/log"

	"github.com/wsoltysiak-byte/cheetah/v3/pipeline/frontend/metadata"
	"github.com/wsoltysiak-byte/cheetah/v3/pipeline/frontend/yaml/constraint"
	"github.com/wsoltysiak-byte/cheetah/v3/server"
	"github.com/wsoltysiak-byte/cheetah/v3/server/forge"
	forge_types "github.com/wsoltysiak-byte/cheetah/v3/server/forge/types"
	"github.com/wsoltysiak-byte/cheetah/v3/server/model"
	"github.com/wsoltysiak-byte/cheetah/v3/server/store"
	"github.com/wsoltysiak-byte/cheetah/v3/server/store/types"
	"github.com/wsoltysiak-byte/cheetah/v3/shared/timing"
	"github.com/wsoltysiak-byte/cheetah/v3/version"
)

// Create a new pipeline and start it.
func Create(ctx context.Context, _store store.Store, repo *model.Repo, pipeline *model.Pipeline) (*model.Pipeline, error) {
	repoUser, err := _store.GetUser(repo.UserID)
	if err != nil {
		msg := fmt.Sprintf("failure to find repo owner via id '%d'", repo.UserID)
		log.Error().Err(err).Str("repo", repo.FullName).Msg(msg)
		return nil, errors.New(msg)
	}

	if constraint.IsSkipCommitMessage(metadata.Event(pipeline.Event), pipeline.Message) {
		ref := pipeline.Commit
		if len(ref) == 0 {
			ref = pipeline.Ref
		}
		log.Debug().Str("repo", repo.FullName).Msgf("ignoring pipeline as skip-ci was found in the commit (%s) message '%s'", ref, pipeline.Message)
		return nil, ErrFiltered
	}

	_forge, err := server.Config.Services.Manager.ForgeFromRepo(repo)
	if err != nil {
		msg := fmt.Sprintf("failure to load forge for repo '%s'", repo.FullName)
		log.Error().Err(err).Str("repo", repo.FullName).Msg(msg)
		return nil, errors.New(msg)
	}

	// If the repoUser has a refresh token, the current access token
	// may be stale. Therefore, we should refresh prior to dispatching
	// the pipeline.
	forge.Refresh(ctx, _forge, _store, repoUser)

	// update some pipeline fields
	pipeline.RepoID = repo.ID
	pipeline.Status = model.StatusCreated
	pipeline.Version = version.String()
	setApprovalState(repo, pipeline)
	err = _store.CreatePipeline(pipeline)
	if err != nil {
		var replay *types.PipelineReplay
		if errors.As(err, &replay) {
			return nil, err
		}
		msg := fmt.Errorf("failed to save pipeline for %s", repo.FullName)
		log.Error().Str("repo", repo.FullName).Err(err).Msg(msg.Error())
		return nil, msg
	}

	insertedAt := timing.Mark()
	timing.WebhookReceived(ctx, pipeline.ID)
	timing.RecordAt(insertedAt, pipeline.ID, "pipeline_inserted")

	// fetch the pipeline file from the forge
	configService := server.Config.Services.Manager.ConfigServiceFromRepo(repo)
	forgeYamlConfigs, configFetchErr := configService.Fetch(ctx, _forge, repoUser, repo, pipeline, nil, false)
	timing.Record(pipeline.ID, "config_fetch_return", "outcome", timing.Outcome(configFetchErr))
	switch {
	case errors.Is(configFetchErr, &forge_types.ErrConfigNotFound{}):
		log.Debug().Str("repo", repo.FullName).Err(configFetchErr).Msgf("cannot find config '%s' in '%s' with user: '%s'", repo.Config, pipeline.Ref, repoUser.Login)
		if err := _store.DeletePipeline(pipeline); err != nil {
			log.Error().Str("repo", repo.FullName).Err(err).Msg("failed to delete pipeline without config")
		}

		return nil, ErrFiltered
	case configFetchErr != nil && forgeYamlConfigs != nil:
		// unexpected status code from config endpoint - using previous config as fallback
		log.Warn().Str("repo", repo.FullName).Err(configFetchErr).Msgf("error while fetching config '%s' in '%s' with user: '%s', will fallback to old config", repo.Config, pipeline.Ref, repoUser.Login)
	case configFetchErr != nil:
		// error while fetching config - not using the old config
		log.Error().Str("repo", repo.FullName).Err(configFetchErr).Msgf("error while fetching config '%s' in '%s' with user: '%s', and did not get any config", repo.Config, pipeline.Ref, repoUser.Login)
		return nil, updatePipelineWithErr(ctx, _forge, _store, pipeline, repo, repoUser, fmt.Errorf("could not load config from forge: %w", configFetchErr))
	}

	// persist the pipeline config for historical correctness, restarts, etc
	var configs []*model.Config
	for _, forgeYamlConfig := range forgeYamlConfigs {
		config, err := findOrPersistPipelineConfig(_store, pipeline, forgeYamlConfig)
		if err != nil {
			msg := fmt.Sprintf("failed to find or persist pipeline config for %s", repo.FullName)
			log.Error().Err(err).Msg(msg)
			return nil, errors.New(msg)
		}
		configs = append(configs, config)
	}
	batch, canBatch := _store.(store.PipelineCreationStore)
	// Keep the existing save error for pipelines that already have workflows.
	canBatch = canBatch && pipeline.Workflows == nil
	if !canBatch {
		if err := linkCreatedPipelineConfigs(_store, pipeline, repo, configs); err != nil {
			return nil, err
		}
	}

	pipelineItems, workflows, parseErr := buildPipelineItems(ctx, _forge, _store, pipeline, repoUser, repo, forgeYamlConfigs)
	if len(pipelineItems) == 0 && canBatch {
		// Failed pipelines retain their configs for restart. Filtered pipelines
		// need the links too, so DeletePipeline can remove unreferenced configs.
		if err := linkCreatedPipelineConfigs(_store, pipeline, repo, configs); err != nil {
			return nil, err
		}
	}
	if len(pipelineItems) != 0 && !canBatch {
		err = saveWorkflows(_store, pipeline, workflows, false)
	}
	if handleParseErrors(pipeline, parseErr) {
		log.Debug().Str("repo", repo.FullName).Err(parseErr).Msg("failed to parse yaml")
		return pipeline, updatePipelineWithErr(ctx, _forge, _store, pipeline, repo, repoUser, parseErr)
	}
	if err != nil {
		return nil, fmt.Errorf("createPipelineItems failed: %w", err)
	}

	if len(pipelineItems) == 0 {
		log.Debug().Str("repo", repo.FullName).Msg(ErrFiltered.Error())
		if err := _store.DeletePipeline(pipeline); err != nil {
			log.Error().Str("repo", repo.FullName).Err(err).Msg("failed to delete empty pipeline")
		}

		return nil, ErrFiltered
	}

	var pending model.Pipeline
	if canBatch {
		pending = *pipeline
		if pending.Status != model.StatusBlocked {
			pending.Status = model.StatusPending
		}
		if err := batch.SavePipelineCreation(&pending, configs, workflows); err != nil {
			return nil, fmt.Errorf("save pipeline creation: %w", err)
		}
		pipeline.Workflows = workflows
		pending.Workflows = workflows
	}
	setPipelineItemWorkflowIDs(pipelineItems, workflows)

	if pipeline.Status == model.StatusBlocked {
		// a blocked pipeline is never queued, so this is its only status
		reportStatus := preparePipelineStatus(ctx, _forge, pipeline, repo, repoUser)
		publishPipelineEvent(ctx, pipeline, repo)
		reportStatus(true)
		return pipeline, nil
	}

	// Keep the created event followed by the pending event before enqueueing,
	// even when pending was already committed with the workflows.
	publishPipelineEvent(ctx, pipeline, repo)
	if !canBatch {
		next, err := UpdateToStatusPending(_store, *pipeline, "")
		if err != nil {
			return nil, err
		}
		pending = *next
	}
	*pipeline = pending
	publishPipelineEvent(ctx, pipeline, repo)

	pipeline, err = start(ctx, _forge, _store, pipeline, repoUser, repo, pipelineItems)
	if err != nil {
		msg := fmt.Sprintf("failed to start pipeline for %s", repo.FullName)
		log.Error().Err(err).Msg(msg)
		return nil, errors.New(msg)
	}

	return pipeline, nil
}

func updatePipelineWithErr(ctx context.Context, _forge forge.Forge, _store store.Store, pipeline *model.Pipeline, repo *model.Repo, repoUser *model.User, err error) error {
	_pipeline, err := UpdateToStatusError(_store, *pipeline, err)
	if err != nil {
		return err
	}
	// update value in ref
	*pipeline = *_pipeline

	publishPipeline(ctx, _forge, pipeline, repo, repoUser)

	return nil
}

func linkCreatedPipelineConfigs(_store store.Store, pipeline *model.Pipeline, repo *model.Repo, configs []*model.Config) error {
	if err := linkPipelineConfigs(_store, configs, pipeline.ID); err != nil {
		msg := fmt.Sprintf("failed to find or persist pipeline config for %s", repo.FullName)
		log.Error().Err(err).Msg(msg)
		return errors.New(msg)
	}
	return nil
}
