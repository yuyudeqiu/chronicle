package service

import (
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/yuyudeqiu/chronicle/internal/model"
	"gorm.io/gorm"
)

func TestExportProtectsSourceAndIncludesWAL(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "task #1.db")
	db := openTestDB(t, path)
	if err := migrateDB(db); err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("PRAGMA journal_mode = WAL").Error; err != nil {
		t.Fatal(err)
	}
	insertBackupTestTask(t, db, "wal-task")

	alias := filepath.Join(dir, "alias.db")
	if err := os.Link(path, alias); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{path, alias, path + "-wal", path + "-shm", path + "-journal"} {
		if err := ExportDatabase(path, bad); err == nil {
			t.Fatalf("export should refuse %q", bad)
		}
	}
	assertBackupTestTask(t, db, "wal-task")

	output := filepath.Join(dir, "backup.db")
	if err := ExportDatabase(path, output); err != nil {
		t.Fatal(err)
	}
	assertBackupTestTask(t, openTestDB(t, output), "wal-task")
}

func TestImportValidatesBeforeReplacing(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.db")
	current := openTestDB(t, path)
	if err := migrateDB(current); err != nil {
		t.Fatal(err)
	}
	insertBackupTestTask(t, current, "original")

	invalid := filepath.Join(dir, "invalid.db")
	if err := os.WriteFile(invalid, []byte("not a database"), 0600); err != nil {
		t.Fatal(err)
	}
	unrelated := filepath.Join(dir, "unrelated.db")
	if err := openTestDB(t, unrelated).Exec("CREATE TABLE notes (id TEXT)").Error; err != nil {
		t.Fatal(err)
	}
	for _, source := range []string{invalid, unrelated, path} {
		if backup, err := ImportDatabase(source, path); err == nil || backup != "" {
			t.Fatalf("ImportDatabase(%q) returned backup %q and error %v", source, backup, err)
		}
		assertBackupTestTask(t, current, "original")
	}

	// A valid source still must not be applied if the backup step fails.
	source := filepath.Join(dir, "source.db")
	if err := ExportDatabase(path, source); err != nil {
		t.Fatal(err)
	}
	if err := current.Exec("BEGIN EXCLUSIVE").Error; err != nil {
		t.Fatal(err)
	}
	defer func() { _ = current.Exec("ROLLBACK").Error }()
	// Hold the lock on the same connection until ImportDatabase returns.
	if backup, err := ImportDatabase(source, path); err == nil || backup != "" {
		t.Fatalf("locked import returned backup %q and error %v", backup, err)
	}
}

func TestImportKeepsBackupAndLegacyColumns(t *testing.T) {
	dir := t.TempDir()
	legacyPath := filepath.Join(dir, "legacy.db")
	legacy := openTestDB(t, legacyPath)
	if err := legacy.AutoMigrate(&model.Task{}, &model.TaskLog{}); err != nil {
		t.Fatal(err)
	}
	insertBackupTestTask(t, legacy, "legacy-task")
	for _, query := range []string{
		"ALTER TABLE task_logs ADD COLUMN progress_note TEXT",
		"INSERT INTO task_logs (id, task_id, log_text, progress_note) VALUES ('log', 'legacy-task', 'worked', 'keep this')",
	} {
		if err := legacy.Exec(query).Error; err != nil {
			t.Fatal(err)
		}
	}

	destination := filepath.Join(dir, "current.db")
	current := openTestDB(t, destination)
	if err := migrateDB(current); err != nil {
		t.Fatal(err)
	}
	insertBackupTestTask(t, current, "original")
	backup, err := ImportDatabase(legacyPath, destination)
	if err != nil {
		t.Fatal(err)
	}
	assertBackupTestTask(t, openTestDB(t, backup), "original")
	assertBackupTestTask(t, current, "legacy-task")

	fresh := filepath.Join(dir, "new", "app.db")
	if backup, err := ImportDatabase(legacyPath, fresh); err != nil || backup != "" {
		t.Fatalf("fresh import returned backup %q and error %v", backup, err)
	}
	for _, db := range []*gorm.DB{current, openTestDB(t, fresh), legacy} {
		var progress string
		if err := db.Raw("SELECT progress_note FROM task_logs WHERE id = 'log'").Row().Scan(&progress); err != nil || progress != "keep this" {
			t.Fatalf("legacy progress = %q, error = %v", progress, err)
		}
	}

	var version int
	if err := legacy.Raw("PRAGMA user_version").Row().Scan(&version); err != nil || version != 0 {
		t.Fatalf("source version = %d, error = %v", version, err)
	}
	if err := current.Raw("PRAGMA user_version").Row().Scan(&version); err != nil || version != schemaVersion {
		t.Fatalf("restored version = %d, error = %v", version, err)
	}
}

func TestConcurrentProgressWrites(t *testing.T) {
	if err := InitDB(filepath.Join(t.TempDir(), "chronicle.db")); err != nil {
		t.Fatal(err)
	}
	registerDBCleanup(t, DB)
	insertBackupTestTask(t, DB, "parallel")

	const writers = 64
	start := make(chan struct{})
	results := make(chan error, writers)
	var ready sync.WaitGroup
	ready.Add(writers)
	for range writers {
		go func() {
			ready.Done()
			<-start
			results <- UpdateProgress("parallel", model.UpdateProgressReq{LogText: "parallel worklog"})
		}()
	}
	ready.Wait()
	close(start)
	for range writers {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
	task, err := GetTask("parallel")
	if err != nil {
		t.Fatal(err)
	}
	if len(task.Logs) != writers {
		t.Fatalf("got %d worklogs, want %d", len(task.Logs), writers)
	}
}

func insertBackupTestTask(t *testing.T, db *gorm.DB, id string) {
	t.Helper()
	task := model.Task{ID: id, Title: id, Category: "test", Status: model.TaskStatusTodo}
	if err := db.Create(&task).Error; err != nil {
		t.Fatal(err)
	}
}

func assertBackupTestTask(t *testing.T, db *gorm.DB, id string) {
	t.Helper()
	var tasks []model.Task
	if err := db.Find(&tasks).Error; err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 1 || tasks[0].ID != id {
		t.Fatalf("got tasks %+v, want only %q", tasks, id)
	}
}

func TestImportValidatesStatusHistory(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.db")
	current := openTestDB(t, path)
	if err := migrateDB(current); err != nil {
		t.Fatal(err)
	}
	insertBackupTestTask(t, current, "original")
	source := filepath.Join(dir, "source.db")
	db := openTestDB(t, source)
	if err := migrateDB(db); err != nil {
		t.Fatal(err)
	}
	insertBackupTestTask(t, db, "replacement")
	for _, sql := range []string{"DROP TABLE task_status_history", "CREATE TABLE task_status_history (id INTEGER PRIMARY KEY)"} {
		if err := db.Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
		if backup, err := ImportDatabase(source, path); err == nil || backup != "" {
			t.Fatalf("invalid schema accepted after %s: %q %v", sql, backup, err)
		}
		assertBackupTestTask(t, current, "original")
	}
	if err := db.Exec("DROP TABLE task_status_history").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("PRAGMA user_version = 1").Error; err != nil {
		t.Fatal(err)
	}
	if _, err := ImportDatabase(source, path); err != nil {
		t.Fatal(err)
	}
	assertBackupTestTask(t, current, "replacement")
	if !current.Migrator().HasTable(&model.StatusChange{}) || db.Migrator().HasTable(&model.StatusChange{}) {
		t.Fatal("only the imported copy should be migrated")
	}
}
