package service

import (
	"errors"
	"slices"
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

type HistoryEntry struct {
	model.StatusChange
	TaskTitle string `json:"task_title,omitempty"`
}

// A task's history stays chronological, even when selecting its last N entries.
// Cross-task results put the newest matching changes first.
func QueryHistory(id string, limit int, to string) ([]HistoryEntry, error) {
	if limit < 0 || (id == "" && limit == 0) {
		return nil, errors.New("recent history requires a positive limit")
	}
	if err := validateTaskStatus(to); err != nil {
		return nil, err
	}
	q := DB.Table("task_status_history AS h").Select("h.*")
	if id != "" {
		if err := DB.Select("id").First(&model.Task{}, "id = ?", id).Error; err != nil {
			return nil, err
		}
		q = q.Where("h.task_id = ?", id)
	} else {
		q = q.Select("h.*, t.title AS task_title").Joins("JOIN tasks AS t ON t.id = h.task_id")
	}
	if to != "" {
		q = q.Where("h.to_status = ?", to)
	}
	if limit > 0 {
		q = q.Order("h.id DESC").Limit(limit)
	} else {
		q = q.Order("h.id ASC")
	}
	var changes []HistoryEntry
	if err := q.Find(&changes).Error; err != nil {
		return nil, err
	}
	if id != "" && limit > 0 {
		slices.Reverse(changes)
	}
	return changes, nil
}

func undoCandidate(tx *gorm.DB, id string, expectedID int64) (*model.Task, *model.StatusChange, error) {
	var task model.Task
	if err := tx.First(&task, "id = ?", id).Error; err != nil {
		return nil, nil, err
	}
	var last model.StatusChange
	// Never skip an undo entry to reach an older change.
	q := tx.Where("task_id = ?", id).Order("id DESC").Limit(1).Find(&last)
	if q.Error != nil {
		return nil, nil, q.Error
	}
	if q.RowsAffected == 0 || last.UndoOf != nil || last.UndoneAt != nil {
		return nil, nil, errors.New("no status change available to undo")
	}
	if last.ToStatus != task.Status || (expectedID != 0 && expectedID != last.ID) {
		return nil, nil, errors.New("status change conflict: check task history")
	}

	return &task, &last, nil
}

type UndoPreview struct {
	TaskID             string     `json:"task_id"`
	Title              string     `json:"title"`
	ChangeID           int64      `json:"change_id"`
	CurrentStatus      string     `json:"current_status"`
	RestoreStatus      string     `json:"restore_status"`
	ChangedAt          time.Time  `json:"changed_at"`
	RestoreCompletedAt *time.Time `json:"restore_completed_at"`
}

func PreviewUndo(id string, expectedID int64) (*UndoPreview, error) {
	task, last, err := undoCandidate(DB, id, expectedID)
	if err != nil {
		return nil, err
	}
	return &UndoPreview{TaskID: id, Title: task.Title, ChangeID: last.ID, CurrentStatus: task.Status, RestoreStatus: last.FromStatus, ChangedAt: last.CreatedAt, RestoreCompletedAt: last.PreviousCompletedAt}, nil
}

func UndoStatus(id string, expectedID int64) (*model.Task, error) {
	var result *model.Task
	err := DB.Transaction(func(tx *gorm.DB) error {
		task, last, err := undoCandidate(tx, id, expectedID)
		if err != nil {
			return err
		}
		change, err := applyStatus(tx, task, last.FromStatus, map[string]interface{}{}, last)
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
