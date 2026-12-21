package service

import (
	"errors"
	"time"

	"github.com/yuyudeqiu/chronicle/internal/model"
	"gorm.io/gorm"
)

// The caller holds the SQLite write transaction from the initial task read.
func applyStatus(tx *gorm.DB, task *model.Task, status string, updates map[string]interface{}, undo *model.StatusChange) (*model.StatusChange, error) {
	var change *model.StatusChange
	if status != "" && status != task.Status {
		now := time.Now()
		change = &model.StatusChange{TaskID: task.ID, FromStatus: task.Status, ToStatus: status, PreviousCompletedAt: task.ActualCompletedAt, CreatedAt: now}
		updates["status"] = status
		updates["actual_completed_at"] = nil
		if undo != nil {
			change.UndoOf = &undo.ID
			updates["actual_completed_at"] = undo.PreviousCompletedAt
			if err := tx.Model(undo).Update("undone_at", now).Error; err != nil {
				return nil, err
			}
		} else if status == model.TaskStatusDone {
			updates["actual_completed_at"] = now
		}
		if err := tx.Create(change).Error; err != nil {
			return nil, err
		}
	}
	return change, tx.Model(task).Updates(updates).Error
}

func StatusHistory(id string) ([]model.StatusChange, error) {
	if err := DB.Select("id").First(&model.Task{}, "id = ?", id).Error; err != nil {
		return nil, err
	}
	var changes []model.StatusChange
	err := DB.Where("task_id = ?", id).Order("id ASC").Find(&changes).Error
	return changes, err
}

func UndoStatus(id string, expectedID int64) (*model.Task, error) {
	var result *model.Task
	err := DB.Transaction(func(tx *gorm.DB) error {
		var task model.Task
		if err := tx.First(&task, "id = ?", id).Error; err != nil {
			return err
		}
		var last model.StatusChange
		// Never skip an undo entry to reach an older change.
		q := tx.Where("task_id = ?", id).Order("id DESC").Limit(1).Find(&last)
		if q.Error != nil {
			return q.Error
		}
		if q.RowsAffected == 0 || last.UndoOf != nil || last.UndoneAt != nil {
			return errors.New("no status change available to undo")
		}
		if last.ToStatus != task.Status || (expectedID != 0 && expectedID != last.ID) {
			return errors.New("status change conflict: check task history")
		}
		change, err := applyStatus(tx, &task, last.FromStatus, map[string]interface{}{}, &last)
		if err != nil {
			return err
		}
		result, err = getTask(tx, id)
		if err == nil {
			result.StatusChange = change
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}
