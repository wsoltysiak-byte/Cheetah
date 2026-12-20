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

package datastore

import (
	"context"
	"errors"
	"slices"

	"github.com/rs/zerolog/log"
	"xorm.io/xorm"

	"github.com/wsoltysiak-byte/cheetah/v3/server/model"
	service_log "github.com/wsoltysiak-byte/cheetah/v3/server/services/log"
)

// Maximum number of records to store in one PostgreSQL statement.
// Too large a value results in `pq: got XX parameters but PostgreSQL only supports 65535 parameters`.
const pgBatchSize = 1000

// LogFind returns the log entries of a step in the order the agent produced
// them, which is the order their line numbers carry.
func (s storage) LogFind(ctx context.Context, step *model.Step) ([]*model.LogEntry, error) {
	var logEntries []*model.LogEntry
	return logEntries, s.readEngine.Context(ctx).Asc("line").Where("step_id = ?", step.ID).Find(&logEntries)
}

func (s storage) LogFindPage(ctx context.Context, step *model.Step, page service_log.Page) ([]*model.LogEntry, int64, error) {
	query := s.readEngine.Context(ctx).Where("step_id = ?", step.ID)
	if page.Tail {
		query.Desc("line").Limit(page.Limit)
	} else {
		query.Asc("line").Limit(page.Limit, page.Offset)
	}

	var entries []*model.LogEntry
	total, err := query.FindAndCount(&entries)
	if err != nil {
		return nil, 0, err
	}
	if page.Tail {
		slices.Reverse(entries)
	}
	return entries, total, nil
}

func (s storage) LogAppend(ctx context.Context, _ *model.Step, logEntries []*model.LogEntry) error {
	var errs error

	// TODO: adapted from slices.Chunk(); switch to it in Go 1.23+
	for i := 0; i < len(logEntries); i += pgBatchSize {
		end := min(pgBatchSize, len(logEntries[i:]))
		chunk := logEntries[i : i+end]

		if err := wrapInsert(s.engine.Context(ctx).Insert(chunk)); err != nil {
			log.Error().Err(err).Msg("could not store log entries to db")
			errs = errors.Join(errs, err)
		}
	}

	return errs
}

func (s storage) LogDelete(ctx context.Context, step *model.Step) error {
	return retryWriteCtx(ctx, func() error {
		sess := s.engine.NewSession().Context(ctx)
		defer sess.Close()
		return logDelete(sess, step.ID)
	})
}

func logDelete(sess *xorm.Session, stepID int64) error {
	return wrapUpdate(sess.Where("step_id = ?", stepID).Delete(new(model.LogEntry)))
}

func (s storage) StepFinished(_ context.Context, _ *model.Step) error { return nil }
