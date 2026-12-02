package service

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/yuyudeqiu/chronicle/internal/model"
	"gorm.io/gorm"
)

func TestInitDBReturnsErrors(t *testing.T) {
	t.Run("connection", func(t *testing.T) {
		if err := InitDB(filepath.Join(t.TempDir(), "missing", "test.db")); err == nil {
			t.Fatal("expected database connection error")
		}
	})
	t.Run("migration", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "invalid.db")
		if err := os.WriteFile(path, []byte("not a SQLite database"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := InitDB(path); err == nil {
			t.Fatal("expected invalid database error")
		}
	})
}

func TestInitDBPreservesLegacyLogColumn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
	legacy := openTestDB(t, path)
	if err := legacy.AutoMigrate(&model.Task{}, &model.TaskLog{}); err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		"ALTER TABLE task_logs ADD COLUMN progress_note varchar(100)",
		"INSERT INTO tasks (id, title, category) VALUES ('task-1', 'Work', 'test')",
		"INSERT INTO task_logs (id, task_id, log_text, progress_note) VALUES ('log-1', 'task-1', 'Worked', 'Legacy progress')",
	} {
		if err := legacy.Exec(statement).Error; err != nil {
			t.Fatal(err)
		}
	}

	// Reopen twice to exercise both the migration and the fast path.
	for i := 0; i < 2; i++ {
		if err := InitDB(path); err != nil {
			t.Fatal(err)
		}
		registerDBCleanup(t, DB)
		var version int
		if err := DB.Raw("PRAGMA user_version").Row().Scan(&version); err != nil {
			t.Fatal(err)
		}
		if version != schemaVersion {
			t.Fatalf("schema version = %d, want %d", version, schemaVersion)
		}
		if !DB.Migrator().HasIndex(&model.TaskLog{}, "idx_task_logs_created_at") {
			t.Fatal("missing worklog date index")
		}
		var title, log, progress string
		if err := DB.Raw(`SELECT title, log_text, progress_note
			FROM task_logs JOIN tasks ON tasks.id = task_logs.task_id WHERE task_logs.id = 'log-1'`).
			Row().Scan(&title, &log, &progress); err != nil {
			t.Fatal(err)
		}
		if title != "Work" || log != "Worked" || progress != "Legacy progress" {
			t.Fatalf("changed legacy data: %q, %q, %q", title, log, progress)
		}
	}
}

func TestInitDBRollsBackFailedUpgrade(t *testing.T) {
	path := filepath.Join(t.TempDir(), "partial.db")
	legacy := openTestDB(t, path)
	if err := legacy.Exec("CREATE TABLE task_logs (id TEXT)").Error; err != nil {
		t.Fatal(err)
	}
	if err := InitDB(path); err == nil {
		t.Fatal("expected migration error for unsupported worklog schema")
	}
	if legacy.Migrator().HasTable(&model.Task{}) {
		t.Fatal("partially created task table survived failed migration")
	}
	var version int
	if err := legacy.Raw("PRAGMA user_version").Row().Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != 0 {
		t.Fatalf("schema version after failed migration = %d, want 0", version)
	}
}

func openTestDB(t *testing.T, path string) *gorm.DB {
	t.Helper()
	db, err := openDB(path, "rwc")
	if err != nil {
		t.Fatal(err)
	}
	registerDBCleanup(t, db)
	return db
}

func registerDBCleanup(t *testing.T, db *gorm.DB) {
	t.Helper()
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := pool.Close(); err != nil {
			t.Error(err)
		}
	})
}
