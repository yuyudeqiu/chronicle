package service

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/yuyudeqiu/chronicle/internal/model"
	"gorm.io/gorm"
	"zombiezen.com/go/sqlite"
)

// ExportDatabase publishes a complete SQLite snapshot to outputPath.
func ExportDatabase(dbPath, outputPath string) error {
	source, err := databaseFile(dbPath)
	if err != nil {
		return fmt.Errorf("stat database: %w", err)
	}
	outputDir := filepath.Dir(outputPath)
	if err := os.MkdirAll(outputDir, 0755); err != nil {
		return err
	}
	if err := checkExportPath(dbPath, source, outputPath); err != nil {
		return err
	}

	tempPath, err := temporaryDatabase(outputDir, ".chronicle-export-")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tempPath) }()
	if err := copyDatabase(dbPath, tempPath); err != nil {
		return fmt.Errorf("create export snapshot: %w", err)
	}
	return os.Rename(tempPath, outputPath)
}

// ImportDatabase validates a private snapshot before backing up and replacing
// the current database through SQLite. It returns the backup path if created.
func ImportDatabase(sourcePath, dbPath string) (backupPath string, err error) {
	source, err := databaseFile(sourcePath)
	if err != nil {
		return "", fmt.Errorf("stat import source: %w", err)
	}
	current, err := databaseFile(dbPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("stat current database: %w", err)
	}
	if current != nil && os.SameFile(source, current) {
		return "", errors.New("import source is the current database")
	}

	if err := os.MkdirAll(filepath.Dir(dbPath), 0755); err != nil {
		return "", err
	}
	stageDir, err := os.MkdirTemp(filepath.Dir(dbPath), ".chronicle-import-")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(stageDir) }()
	staged := filepath.Join(stageDir, "app.db")
	if err := copyDatabase(sourcePath, staged, sqlite.OpenCreate); err != nil {
		return "", fmt.Errorf("read import snapshot: %w", err)
	}
	if err := validateImport(staged); err != nil {
		return "", fmt.Errorf("validate import database: %w", err)
	}

	if current == nil {
		// Publish only a complete snapshot. Do not replace a concurrently created database.
		return "", os.Link(staged, dbPath)
	}

	backupPath, err = temporaryDatabase(filepath.Dir(dbPath), filepath.Base(dbPath)+".pre-import-backup-")
	if err != nil {
		return "", err
	}
	if err := copyDatabase(dbPath, backupPath); err != nil {
		_ = os.Remove(backupPath)
		return "", fmt.Errorf("back up current database: %w", err)
	}
	if err := copyDatabase(staged, dbPath); err != nil {
		return backupPath, fmt.Errorf("replace current database: %w", err)
	}
	return backupPath, nil
}

func databaseFile(path string) (os.FileInfo, error) {
	file, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !file.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular database file", path)
	}
	return file, nil
}

func checkExportPath(dbPath string, source os.FileInfo, outputPath string) error {
	output, err := databaseFile(outputPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if output != nil && os.SameFile(source, output) {
		return errors.New("export destination is the current database")
	}

	// Compare both the path used to open the database and its resolved path.
	// Protect SQLite sidecars even when they have not been created yet.
	resolvedOutputDir, err := filepath.EvalSymlinks(filepath.Dir(outputPath))
	if err != nil {
		return err
	}
	resolvedOutput := filepath.Join(resolvedOutputDir, filepath.Base(outputPath))
	resolvedDB, err := filepath.EvalSymlinks(dbPath)
	if err != nil {
		return err
	}
	resolvedDBDir, err := filepath.EvalSymlinks(filepath.Dir(dbPath))
	if err != nil {
		return err
	}
	for _, path := range []string{resolvedDB, filepath.Join(resolvedDBDir, filepath.Base(dbPath))} {
		if err := checkSidecars(path, resolvedOutput, output); err != nil {
			return err
		}
	}
	// A previously exported file can be overwritten when SQLite is not using sidecars for it.
	for _, suffix := range sqliteSidecarSuffixes {
		if _, err := os.Lstat(outputPath + suffix); !errors.Is(err, os.ErrNotExist) {
			if err != nil {
				return err
			}
			return errors.New("export destination has SQLite sidecar files")
		}
	}
	return nil
}

var sqliteSidecarSuffixes = []string{"-journal", "-wal", "-shm"}

func checkSidecars(dbPath, outputPath string, output os.FileInfo) error {
	for _, suffix := range sqliteSidecarSuffixes {
		sidecar := dbPath + suffix
		if strings.EqualFold(outputPath, sidecar) {
			return errors.New("export destination is a SQLite sidecar of the current database")
		}
		if output != nil {
			if info, err := os.Stat(sidecar); err == nil && os.SameFile(output, info) {
				return errors.New("export destination is a SQLite sidecar of the current database")
			} else if err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
	}
	return nil
}

func temporaryDatabase(dir, pattern string) (string, error) {
	file, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return "", err
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(file.Name())
		return "", err
	}
	return file.Name(), nil
}

func validateImport(path string) error {
	db, err := openDB(path, "rw")
	if err != nil {
		return err
	}
	pool, err := db.DB()
	if err != nil {
		return err
	}
	defer func() { _ = pool.Close() }()

	var result string
	if err := db.Raw("PRAGMA integrity_check(1)").Row().Scan(&result); err != nil {
		return err
	}
	if result != "ok" {
		return fmt.Errorf("SQLite integrity check: %s", result)
	}
	for _, rows := range []any{&[]model.Task{}, &[]model.TaskLog{}} {
		if !db.Migrator().HasTable(rows) {
			return errors.New("import is missing a Chronicle table")
		}
		if err := db.Session(&gorm.Session{QueryFields: true}).Limit(0).Find(rows).Error; err != nil {
			return err
		}
	}
	// Legacy snapshots acquire the history table during migration. A current
	// snapshot must already contain every column used by status writes.
	if err := migrateDB(db); err != nil {
		return err
	}
	if err := db.Session(&gorm.Session{QueryFields: true}).Limit(0).Find(&[]model.StatusChange{}).Error; err != nil {
		return fmt.Errorf("invalid status history schema: %w", err)
	}
	return nil
}

func copyDatabase(source, destination string, options ...sqlite.OpenFlags) (err error) {
	source, err = filepath.Abs(source)
	if err != nil {
		return err
	}
	destination, err = filepath.Abs(destination)
	if err != nil {
		return err
	}
	src, err := sqlite.OpenConn(source, sqlite.OpenReadOnly)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, src.Close()) }()
	src.SetBusyTimeout(sqliteBusyTimeout)

	dst, err := sqlite.OpenConn(destination, append(options, sqlite.OpenReadWrite)...)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, dst.Close()) }()
	dst.SetBusyTimeout(sqliteBusyTimeout)

	backup, err := sqlite.NewBackup(dst, "main", src, "main")
	if err != nil {
		return err
	}
	_, err = backup.Step(-1)
	return errors.Join(err, backup.Close())
}
