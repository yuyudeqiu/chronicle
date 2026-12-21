package model

import "time"

type StatusChange struct {
	ID                  int64      `gorm:"primaryKey;autoIncrement" json:"id"`
	TaskID              string     `gorm:"index;not null" json:"task_id"`
	FromStatus          string     `gorm:"not null" json:"from_status"`
	ToStatus            string     `gorm:"not null" json:"to_status"`
	PreviousCompletedAt *time.Time `json:"previous_completed_at,omitempty"`
	CreatedAt           time.Time  `json:"created_at"`
	UndoneAt            *time.Time `json:"undone_at,omitempty"`
	UndoOf              *int64     `json:"undo_of,omitempty"`
}

func (StatusChange) TableName() string { return "task_status_history" }
