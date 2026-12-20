// Copyright 2023 Woodpecker Authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package datastore

import (
	"xorm.io/xorm"

	"github.com/wsoltysiak-byte/cheetah/v3/server/model"
)

func (s storage) WorkflowGetTree(pipeline *model.Pipeline) ([]*model.Workflow, error) {
	wfList, err := s.WorkflowList(pipeline)
	if err != nil || len(wfList) == 0 {
		return wfList, err
	}

	steps, err := s.StepList(pipeline.ID)
	if err != nil {
		return nil, err
	}

	byPID := make(map[int]*model.Workflow, len(wfList))
	for _, wf := range wfList {
		wf.Children = []*model.Step{} // preserve an empty list for workflows without steps
		byPID[wf.PID] = wf
	}
	for _, step := range steps {
		if wf := byPID[step.PPID]; wf != nil {
			wf.Children = append(wf.Children, step)
		}
	}
	return wfList, nil
}

func (s storage) WorkflowsCreate(workflows []*model.Workflow) error {
	sess := s.engine.NewSession()
	defer sess.Close()
	if err := sess.Begin(); err != nil {
		return err
	}

	if err := s.workflowsCreate(sess, workflows); err != nil {
		return err
	}

	return sess.Commit()
}

func (s storage) workflowsCreate(sess *xorm.Session, workflows []*model.Workflow) error {
	for i := range workflows {
		// only Insert on single object ref set auto created ID back to object
		if err := s.stepCreate(sess, workflows[i].Children); err != nil {
			return err
		}
		if err := wrapInsert(sess.Insert(workflows[i])); err != nil {
			return err
		}
	}
	return nil
}

// WorkflowsReplace performs an atomic replacement of workflows and associated steps by deleting all existing workflows and steps and inserting the new ones.
func (s storage) WorkflowsReplace(pipeline *model.Pipeline, workflows []*model.Workflow) error {
	sess := s.engine.NewSession()
	defer sess.Close()
	if err := sess.Begin(); err != nil {
		return err
	}

	if err := s.workflowsDelete(sess, pipeline.ID); err != nil {
		return err
	}

	if err := s.workflowsCreate(sess, workflows); err != nil {
		return err
	}

	return sess.Commit()
}

func (s storage) workflowsDelete(sess *xorm.Session, pipelineID int64) error {
	// The snapshot locks taken below must be held until the workflows are gone.
	// WorkflowsReplace already runs in a transaction, pipeline deletion does not.
	if !sess.IsInTx() {
		if err := sess.Begin(); err != nil {
			return wrapUpdate(0, err)
		}
		defer sess.Rollback() //nolint:errcheck
		if err := s.workflowsDelete(sess, pipelineID); err != nil {
			return err
		}
		return wrapUpdate(0, sess.Commit())
	}

	// delete related steps
	for {
		stepIDs := make([]int64, 0, perPage)
		if err := sess.Limit(perPage).Table("steps").Cols("id").Where("pipeline_id = ?", pipelineID).Find(&stepIDs); err != nil {
			return err
		}
		if len(stepIDs) == 0 {
			break
		}

		for i := range stepIDs {
			if err := deleteStep(sess, stepIDs[i]); err != nil {
				return err
			}
		}
	}

	if err := s.agentSnapshotsDeleteUnused(sess, pipelineID); err != nil {
		return err
	}

	return wrapUpdate(sess.Where("pipeline_id = ?", pipelineID).Delete(new(model.Workflow)))
}

// WorkflowList lists workflows without child steps.
func (s storage) WorkflowList(pipeline *model.Pipeline) ([]*model.Workflow, error) {
	var wfList []*model.Workflow
	err := s.readEngine.Where("pipeline_id = ?", pipeline.ID).
		OrderBy("pid").
		Find(&wfList)
	if err != nil {
		return nil, err
	}

	return wfList, nil
}

func (s storage) WorkflowLoad(id int64) (*model.Workflow, error) {
	workflow := new(model.Workflow)
	return workflow, wrapGet(s.readEngine.ID(id).Get(workflow))
}

// WorkflowByStep returns the workflow a step belongs to. A step's parent
// positional id (PPID) equals the workflow's PID within the same pipeline.
func (s storage) WorkflowByStep(step *model.Step) (*model.Workflow, error) {
	workflow := new(model.Workflow)
	return workflow, wrapGet(s.readEngine.
		Where("pipeline_id = ?", step.PipelineID).
		Where("pid = ?", step.PPID).
		Get(workflow))
}

func (s storage) WorkflowUpdate(workflow *model.Workflow) error {
	return retryWrite(func() error {
		return updateWorkflow(s.engine.ID(workflow.ID), workflow)
	})
}

func updateWorkflow(byID *xorm.Session, workflow *model.Workflow) error {
	return wrapUpdate(byID.AllCols().Update(workflow))
}
