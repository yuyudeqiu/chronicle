package service

import (
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/yuyudeqiu/chronicle/internal/model"
	"gorm.io/gorm"
)

var DB *gorm.DB

const (
	schemaVersion     = 2
	sqliteBusyTimeout = time.Second
)

func InitDB(path string) error {
	db, err := openDB(path, "rwc")
	if err != nil {
		return fmt.Errorf("connect database: %w", err)
	}

	if err := migrateDB(db); err != nil {
		if pool, poolErr := db.DB(); poolErr == nil {
			_ = pool.Close()
		}
		return fmt.Errorf("migrate database: %w", err)
	}

	DB = db
	return nil
}

func openDB(path, mode string) (*gorm.DB, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	absolute = filepath.ToSlash(absolute)
	if !strings.HasPrefix(absolute, "/") {
		absolute = "/" + absolute
	}
	uri := url.URL{Scheme: "file", Path: absolute}
	// Application transactions write. Acquire the write lock before any reads.
	query := url.Values{
		"mode":    {mode},
		"_pragma": {fmt.Sprintf("busy_timeout(%d)", sqliteBusyTimeout.Milliseconds())},
		"_txlock": {"immediate"},
	}
	uri.RawQuery = query.Encode()
	return gorm.Open(sqlite.Open(uri.String()), &gorm.Config{})
}

func migrateDB(db *gorm.DB) error {
	var version int
	if err := db.Raw("PRAGMA user_version").Row().Scan(&version); err == nil && version == schemaVersion {
		return nil
	}

	return db.Connection(func(conn *gorm.DB) error {
		conn = conn.Session(&gorm.Session{NewDB: true})
		var busyTimeout int
		if err := conn.Raw("PRAGMA busy_timeout").Row().Scan(&busyTimeout); err != nil {
			return err
		}
		if err := conn.Exec("PRAGMA busy_timeout = 5000").Error; err != nil {
			return err
		}
		defer func() {
			_ = conn.Exec(fmt.Sprintf("PRAGMA busy_timeout = %d", busyTimeout)).Error
		}()

		// The initial read may race with another process committing the upgrade.
		// Recheck the version once this connection holds the write lock.
		if err := conn.Exec("BEGIN IMMEDIATE").Error; err != nil {
			return err
		}
		committed := false
		defer func() {
			if !committed {
				_ = conn.Exec("ROLLBACK").Error
			}
		}()
		if err := conn.Raw("PRAGMA user_version").Row().Scan(&version); err != nil {
			return err
		}
		switch version {
		case 0:
			if err := migrateUnversionedDB(conn); err != nil {
				return err
			}
			fallthrough
		case 1:
			if err := conn.Migrator().CreateTable(&model.StatusChange{}); err != nil {
				return err
			}
			if err := conn.Exec(fmt.Sprintf("PRAGMA user_version = %d", schemaVersion)).Error; err != nil {
				return err
			}
		case schemaVersion:
		default:
			return fmt.Errorf("unsupported database schema version %d", version)
		}

		if err := conn.Exec("COMMIT").Error; err != nil {
			return err
		}
		committed = true
		return nil
	})
}

func migrateUnversionedDB(db *gorm.DB) error {
	// Only create missing tables. Older releases may have columns that the current models omit.
	migrator := db.Migrator()
	for _, table := range []interface{}{&model.Task{}, &model.TaskLog{}} {
		if !migrator.HasTable(table) {
			if err := migrator.CreateTable(table); err != nil {
				return err
			}
		}
	}

	for _, statement := range []string{
		"CREATE INDEX IF NOT EXISTS idx_task_logs_created_at ON task_logs(created_at)",
		"CREATE INDEX IF NOT EXISTS idx_tasks_created_at ON tasks(created_at)",
		"CREATE INDEX IF NOT EXISTS idx_tasks_status_completed_at ON tasks(status, actual_completed_at)",
		"CREATE INDEX IF NOT EXISTS idx_tasks_archived_category_status ON tasks(archived_at, category, status)",
	} {
		if err := db.Exec(statement).Error; err != nil {
			return err
		}
	}
	return nil
}
