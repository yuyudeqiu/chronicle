package service

import (
	"path/filepath"
	"testing"

	"github.com/yuyudeqiu/chronicle/internal/model"
)

func TestStatusUndo(t *testing.T) {
	if err := InitDB(filepath.Join(t.TempDir(), "test.db")); err != nil {
		t.Fatal(err)
	}
	id := createTestTask(t).ID
	if _, err := UndoStatus(id, 0); err == nil {
		t.Fatal("unexpected undo on new task")
	}
	blocked, err := UpdateTask(id, model.UpdateTaskReq{Status: "blocked"})
	if err != nil {
		t.Fatal(err)
	}
	if err := UpdateProgress(id, model.UpdateProgressReq{NewStatus: "done", LogText: "keep"}); err != nil {
		t.Fatal(err)
	}
	same, err := UpdateTask(id, model.UpdateTaskReq{Status: "done", Title: "keep"})
	if err != nil || same.StatusChange != nil {
		t.Fatalf("duplicate change: %+v %v", same, err)
	}
	if _, err := UndoStatus(id, blocked.StatusChange.ID); err == nil {
		t.Fatal("stale undo accepted")
	}
	h, err := StatusHistory(id)
	if err != nil || len(h) != 2 {
		t.Fatalf("history: %+v %v", h, err)
	}
	task, err := UndoStatus(id, h[1].ID)
	if err != nil {
		t.Fatal(err)
	}
	if task.Status != "blocked" || task.ActualCompletedAt != nil || task.Title != "keep" || len(task.Logs) != 1 || task.Logs[0].LogText != "keep" {
		t.Fatalf("restored: %+v", task)
	}
	if _, err := UndoStatus(id, 0); err == nil {
		t.Fatal("second undo accepted")
	}
	h, err = StatusHistory(id)
	if err != nil || len(h) != 3 || h[1].UndoneAt == nil || h[2].UndoOf == nil || *h[2].UndoOf != h[1].ID {
		t.Fatalf("audit: %+v %v", h, err)
	}
	done, err := UpdateTask(id, model.UpdateTaskReq{Status: "done"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := UpdateTask(id, model.UpdateTaskReq{Status: "todo"}); err != nil {
		t.Fatal(err)
	}
	if _, err := UndoStatus(id, blocked.StatusChange.ID); err == nil {
		t.Fatal("old change accepted")
	}
	restored, err := UndoStatus(id, 0)
	if err != nil || restored.Status != "done" || restored.ActualCompletedAt == nil || !restored.ActualCompletedAt.Equal(*done.ActualCompletedAt) {
		t.Fatalf("completion: %+v %v", restored, err)
	}
	if err := DeleteTask(id); err != nil {
		t.Fatal(err)
	}
	var count int64
	if err := DB.Model(&model.StatusChange{}).Where("task_id = ?", id).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("history after delete: %d %v", count, err)
	}
}

func TestStatusMigrationAndRollback(t *testing.T) {
	if err := InitDB(filepath.Join(t.TempDir(), "test.db")); err != nil {
		t.Fatal(err)
	}
	id := createTestTask(t).ID
	if err := DB.Migrator().DropTable(&model.StatusChange{}); err != nil {
		t.Fatal(err)
	}
	if err := DB.Exec("PRAGMA user_version = 1").Error; err != nil {
		t.Fatal(err)
	}
	if err := migrateDB(DB); err != nil {
		t.Fatal(err)
	}
	if h, err := StatusHistory(id); err != nil || len(h) != 0 {
		t.Fatalf("legacy history: %+v %v", h, err)
	}
	if err := DB.Exec("CREATE TRIGGER reject_update BEFORE UPDATE ON tasks BEGIN SELECT RAISE(ABORT, 'test'); END").Error; err != nil {
		t.Fatal(err)
	}
	if err := UpdateProgress(id, model.UpdateProgressReq{NewStatus: "done", LogText: "rollback"}); err == nil {
		t.Fatal("expected failure")
	}
	if h, err := StatusHistory(id); err != nil || len(h) != 0 {
		t.Fatalf("history after rollback: %+v %v", h, err)
	}
	if task, err := GetTask(id); err != nil || task.Status != "todo" || len(task.Logs) != 0 {
		t.Fatalf("task after rollback: %+v %v", task, err)
	}
}
