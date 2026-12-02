package service

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/yuyudeqiu/chronicle/internal/model"
	"gorm.io/gorm"
)

var ErrInvalidTaskStatus = errors.New("invalid task status")

// Queue progress writes in this process so they don't all compete for SQLite's
// single writer lock. The SQLite timeout still applies to other processes.
var progressWriteMu sync.Mutex

func CreateTask(req model.CreateTaskReq) (*model.Task, error) {
	var localDeadline *time.Time
	if req.Deadline != nil {
		ld := req.Deadline.Local()
		localDeadline = &ld
	}

	task := &model.Task{
		ID:          uuid.New().String(),
		Title:       req.Title,
		Category:    req.Category,
		Description: req.Description,
		Targets:     req.Targets,
		Deadline:    localDeadline,
		Status:      model.TaskStatusTodo,
		CreatedAt:   time.Now(),
		UpdatedAt:   time.Now(),
	}

	if err := DB.Create(task).Error; err != nil {
		return nil, err
	}

	return task, nil
}

func GetActiveTasks() ([]model.ActiveTaskResp, error) {
	var tasks []model.ActiveTaskResp
	err := DB.Model(&model.Task{}).Select("id", "title", "category", "status", "deadline").
		Where("status <> ? AND archived_at IS NULL", model.TaskStatusDone).
		Order("CASE WHEN deadline IS NULL THEN 1 ELSE 0 END, deadline ASC, created_at desc").
		Find(&tasks).Error
	if err != nil {
		return nil, err
	}
	return tasks, nil
}

// GetTasksByStatus lists unarchived tasks matching a comma-separated status filter.
// An empty filter keeps the default active list; done alone keeps the history limit.
func GetTasksByStatus(filter string) ([]model.ActiveTaskResp, error) {
	if filter == "" {
		return GetActiveTasks()
	}
	statuses := make([]string, 0, 4)
	seen := make(map[string]bool)
	for _, value := range strings.Split(filter, ",") {
		status := strings.TrimSpace(value)
		if !model.IsValidTaskStatus(status) {
			return nil, fmt.Errorf("%w %q: must be one of todo, in-progress, blocked, done", ErrInvalidTaskStatus, status)
		}
		if !seen[status] {
			statuses = append(statuses, status)
			seen[status] = true
		}
	}
	if len(statuses) == 1 && statuses[0] == model.TaskStatusDone {
		return GetHistoryTasks()
	}
	tasks := make([]model.ActiveTaskResp, 0)
	err := DB.Model(&model.Task{}).Select("id", "title", "category", "status", "deadline").
		Where("status IN ? AND archived_at IS NULL", statuses).
		Order("CASE WHEN deadline IS NULL THEN 1 ELSE 0 END, deadline ASC, created_at desc").
		Find(&tasks).Error
	return tasks, err
}

func GetHistoryTasks() ([]model.ActiveTaskResp, error) {
	var tasks []model.ActiveTaskResp
	err := DB.Model(&model.Task{}).Select("id", "title", "category", "status").
		Where("status = ? AND archived_at IS NULL", model.TaskStatusDone).
		Order("actual_completed_at desc").
		Limit(50).
		Find(&tasks).Error
	if err != nil {
		return nil, err
	}
	return tasks, nil
}

func GetArchivedTasks() ([]model.ActiveTaskResp, error) {
	var tasks []model.ActiveTaskResp
	err := DB.Model(&model.Task{}).Select("id", "title", "category", "status").
		Where("archived_at IS NOT NULL").
		Order("archived_at desc").
		Find(&tasks).Error
	if err != nil {
		return nil, err
	}
	return tasks, nil
}

func ArchiveTask(id string) error {
	result := DB.Model(&model.Task{}).Where("id = ?", id).Updates(map[string]interface{}{
		"archived_at": time.Now(),
		"updated_at":  time.Now(),
	})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

func UnarchiveTask(id string) error {
	result := DB.Model(&model.Task{}).Where("id = ?", id).Updates(map[string]interface{}{
		"archived_at": nil,
		"updated_at":  time.Now(),
	})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

func DeleteTask(id string) error {
	return DB.Transaction(func(tx *gorm.DB) error {
		// Delete logs first
		if err := tx.Where("task_id = ?", id).Delete(&model.TaskLog{}).Error; err != nil {
			return err
		}
		// Delete task
		if err := tx.Where("id = ?", id).Delete(&model.Task{}).Error; err != nil {
			return err
		}
		return nil
	})
}

func DeleteWorklog(id string) error {
	return DB.Where("id = ?", id).Delete(&model.TaskLog{}).Error
}

func GetTask(id string) (*model.Task, error) {
	var task model.Task
	if err := DB.Preload("Logs", func(db *gorm.DB) *gorm.DB {
		return db.Order("created_at asc")
	}).First(&task, "id = ?", id).Error; err != nil {
		return nil, err
	}
	return &task, nil
}

func UpdateTask(id string, req model.UpdateTaskReq) (*model.Task, error) {
	if err := validateTaskStatus(req.Status); err != nil {
		return nil, err
	}

	var task model.Task
	if err := DB.First(&task, "id = ?", id).Error; err != nil {
		return nil, err
	}

	updates := map[string]interface{}{
		"updated_at": time.Now(),
	}

	if req.Title != "" {
		updates["title"] = req.Title
	}
	if req.Category != "" {
		updates["category"] = req.Category
	}
	if req.Description != "" {
		updates["description"] = req.Description
	}
	if req.Targets != "" {
		updates["targets"] = req.Targets
	}
	if req.Links != "" {
		updates["links"] = req.Links
	}
	if req.Deadline != nil {
		updates["deadline"] = req.Deadline.Local()
	}
	if req.Status != "" {
		updates["status"] = req.Status
		if req.Status == model.TaskStatusDone && task.Status != model.TaskStatusDone {
			updates["actual_completed_at"] = time.Now()
		} else if req.Status != model.TaskStatusDone {
			updates["actual_completed_at"] = nil
		}
	}

	if err := DB.Model(&task).Updates(updates).Error; err != nil {
		return nil, err
	}

	return GetTask(id)
}

func UpdateProgress(taskID string, req model.UpdateProgressReq) error {
	if err := validateTaskStatus(req.NewStatus); err != nil {
		return err
	}

	progressWriteMu.Lock()
	defer progressWriteMu.Unlock()

	return DB.Transaction(func(tx *gorm.DB) error {
		var task model.Task
		if err := tx.First(&task, "id = ?", taskID).Error; err != nil {
			return err
		}

		if task.Status == model.TaskStatusDone {
			return errors.New("task is already done")
		}

		// Only create worklog entry when LogText is not empty
		if req.LogText != "" {
			logEntry := model.TaskLog{
				ID:        uuid.New().String(),
				TaskID:    taskID,
				LogText:   req.LogText,
				CreatedAt: time.Now(),
			}

			if err := tx.Create(&logEntry).Error; err != nil {
				return err
			}
		}

		updates := map[string]interface{}{
			"updated_at": time.Now(),
		}

		// Update deadline if provided
		if req.Deadline != nil {
			updates["deadline"] = req.Deadline.Local()
		}

		newStatus := task.Status
		if req.NewStatus == model.TaskStatusDone {
			newStatus = model.TaskStatusDone
			now := time.Now()
			updates["actual_completed_at"] = now
		} else if req.NewStatus != "" && req.NewStatus != task.Status {
			// e.g. move to in-progress
			newStatus = req.NewStatus
		}

		if newStatus != task.Status {
			updates["status"] = newStatus
		}

		if err := tx.Model(&task).Updates(updates).Error; err != nil {
			return err
		}

		return nil
	})
}

func validateTaskStatus(status string) error {
	if status == "" || model.IsValidTaskStatus(status) {
		return nil
	}
	return fmt.Errorf("%w %q: must be one of todo, in-progress, blocked, done", ErrInvalidTaskStatus, status)
}

// GetDailySummary returns the daily summary view for a given date string (YYYY-MM-DD).
// Active tasks and tasks done on this day. Wait, design spec says daily summary
// returns what the agent did today.
// In the design for GetDailySummary:
// { "task_id": "xxx", "task_title": "...", "status": "done", "today_logs": ["10:12 - ...", ...] }
func GetDailySummary(dateStr string) (*model.DailySummaryResp, error) {
	// Parse date
	var targetDate time.Time
	var err error
	if dateStr == "" {
		targetDate = time.Now()
	} else {
		targetDate, err = time.Parse("2006-01-02", dateStr)
		if err != nil {
			return nil, err
		}
	}

	startOfDay := time.Date(targetDate.Year(), targetDate.Month(), targetDate.Day(), 0, 0, 0, 0, targetDate.Location())
	endOfDay := startOfDay.Add(24 * time.Hour).Add(-time.Nanosecond)

	var logs []model.TaskLog
	// Find all logs for the target date
	if err := DB.Where("created_at >= ? AND created_at <= ?", startOfDay, endOfDay).
		Order("created_at asc").
		Find(&logs).Error; err != nil {
		return nil, err
	}

	taskLogMap := make(map[string][]string)
	var taskIDs []string
	for _, l := range logs {
		timeStr := l.CreatedAt.Format("15:04")
		logLine := timeStr + " - " + l.LogText
		if len(taskLogMap[l.TaskID]) == 0 {
			taskIDs = append(taskIDs, l.TaskID)
		}
		taskLogMap[l.TaskID] = append(taskLogMap[l.TaskID], logLine)
	}

	var activities []model.DailySummaryActivity
	if len(taskIDs) > 0 {
		var tasks []model.ActiveTaskResp
		if err := DB.Model(&model.Task{}).Select("id", "title", "category", "status").
			Where("id IN ?", taskIDs).Find(&tasks).Error; err != nil {
			return nil, err
		}
		taskMap := make(map[string]model.ActiveTaskResp, len(tasks))
		for _, t := range tasks {
			taskMap[t.ID] = t
		}

		for _, tid := range taskIDs {
			t, exists := taskMap[tid]
			if !exists {
				continue
			}
			activities = append(activities, model.DailySummaryActivity{
				TaskID:    t.ID,
				TaskTitle: t.Title,
				Category:  t.Category,
				Status:    t.Status,
				TodayLogs: taskLogMap[tid],
			})
		}
	}

	if activities == nil {
		activities = []model.DailySummaryActivity{}
	}

	resp := &model.DailySummaryResp{
		Date:       startOfDay.Format("2006-01-02"),
		Activities: activities,
	}

	return resp, nil
}

// GetWeeklySummary returns the weekly summary for a given date string (YYYY-MM-DD).
// If date is empty, uses today. Returns the week (Mon-Sun) containing that date.
func GetWeeklySummary(dateStr string) (*model.WeeklySummaryResp, error) {
	var targetDate time.Time
	var err error
	if dateStr == "" {
		targetDate = time.Now()
	} else {
		targetDate, err = time.Parse("2006-01-02", dateStr)
		if err != nil {
			return nil, err
		}
	}

	// Calculate week start (Monday) and week end (Sunday)
	weekday := targetDate.Weekday()
	if weekday == time.Sunday {
		weekday = 7
	}
	weekStart := targetDate.AddDate(0, 0, -int(weekday-time.Monday))
	weekEnd := weekStart.AddDate(0, 0, 6)

	startOfWeek := time.Date(weekStart.Year(), weekStart.Month(), weekStart.Day(), 0, 0, 0, 0, targetDate.Location())
	endOfWeek := time.Date(weekEnd.Year(), weekEnd.Month(), weekEnd.Day(), 23, 59, 59, 0, targetDate.Location())

	// Find all logs in this week
	var logs []model.TaskLog
	if err := DB.Where("created_at >= ? AND created_at <= ?", startOfWeek, endOfWeek).
		Order("created_at asc").
		Find(&logs).Error; err != nil {
		return nil, err
	}

	taskLogMap := make(map[string][]string)
	var taskIDs []string
	for _, l := range logs {
		timeStr := l.CreatedAt.Format("01-02 15:04")
		logLine := timeStr + " - " + l.LogText
		if len(taskLogMap[l.TaskID]) == 0 {
			taskIDs = append(taskIDs, l.TaskID)
		}
		taskLogMap[l.TaskID] = append(taskLogMap[l.TaskID], logLine)
	}

	var activities []model.WeeklySummaryActivity
	if len(taskIDs) > 0 {
		var tasks []model.ActiveTaskResp
		if err := DB.Model(&model.Task{}).Select("id", "title", "category", "status").
			Where("id IN ?", taskIDs).Find(&tasks).Error; err != nil {
			return nil, err
		}
		taskMap := make(map[string]model.ActiveTaskResp, len(tasks))
		for _, t := range tasks {
			taskMap[t.ID] = t
		}

		for _, tid := range taskIDs {
			t, exists := taskMap[tid]
			if !exists {
				continue
			}
			activities = append(activities, model.WeeklySummaryActivity{
				TaskID:    t.ID,
				TaskTitle: t.Title,
				Category:  t.Category,
				Status:    t.Status,
				WeekLogs:  taskLogMap[tid],
			})
		}
	}

	if activities == nil {
		activities = []model.WeeklySummaryActivity{}
	}

	// Activities already contain one entry per task with worklogs this week.
	var stats model.WeeklyStats
	for _, activity := range activities {
		addTaskStats(&stats, activity.Status, 1)
	}

	resp := &model.WeeklySummaryResp{
		WeekStart:  startOfWeek.Format("2006-01-02"),
		WeekEnd:    endOfWeek.Format("2006-01-02"),
		Activities: activities,
		Stats:      stats,
	}

	return resp, nil
}

func GetStatsSummary() (*model.StatsSummaryResp, error) {
	// One grouped query supplies both status totals and category counts.
	var counts []struct {
		Category string
		Status   string
		Count    int
	}
	if err := DB.Model(&model.Task{}).Where("archived_at IS NULL").
		Select("category, status, COUNT(*) as count").Group("category, status").Scan(&counts).Error; err != nil {
		return nil, err
	}

	var stats model.WeeklyStats
	byCategory := make(map[string]int)
	for _, c := range counts {
		addTaskStats(&stats, c.Status, c.Count)
		byCategory[c.Category] += c.Count
	}

	// Completion rate
	var completionRate float64
	if stats.TotalTasks > 0 {
		completionRate = float64(stats.CompletedTasks) / float64(stats.TotalTasks)
	}

	// Weekly stats (last 7 days)
	weeklyStats := make([]model.DailyStats, 0, 7)
	now := time.Now()
	for i := 6; i >= 0; i-- {
		date := now.AddDate(0, 0, -i)
		dateStr := date.Format("2006-01-02")
		startOfDay := time.Date(date.Year(), date.Month(), date.Day(), 0, 0, 0, 0, date.Location())
		endOfDay := startOfDay.AddDate(0, 0, 1)

		// Historical daily counts include archived tasks, as before.
		created := DB.Model(&model.Task{}).Select("COUNT(*)").
			Where("created_at >= ? AND created_at < ?", startOfDay, endOfDay)
		completed := DB.Model(&model.Task{}).Select("COUNT(*)").
			Where("status = ? AND actual_completed_at >= ? AND actual_completed_at < ?", model.TaskStatusDone, startOfDay, endOfDay)
		var daily model.DailyStats
		if err := DB.Raw("SELECT (?) AS created, (?) AS completed", created, completed).
			Scan(&daily).Error; err != nil {
			return nil, err
		}
		daily.Date = dateStr
		weeklyStats = append(weeklyStats, daily)
	}

	resp := &model.StatsSummaryResp{
		TotalTasks:      stats.TotalTasks,
		CompletedTasks:  stats.CompletedTasks,
		TodoTasks:       stats.TodoTasks,
		InProgressTasks: stats.InProgressTasks,
		BlockedTasks:    stats.BlockedTasks,
		ByCategory:      byCategory,
		CompletionRate:  completionRate,
		WeeklyStats:     weeklyStats,
	}

	return resp, nil
}

func addTaskStats(stats *model.WeeklyStats, status string, count int) {
	// Existing unknown statuses still contribute to the total.
	stats.TotalTasks += count
	switch status {
	case model.TaskStatusTodo:
		stats.TodoTasks += count
	case model.TaskStatusInProgress:
		stats.InProgressTasks += count
	case model.TaskStatusBlocked:
		stats.BlockedTasks += count
	case model.TaskStatusDone:
		stats.CompletedTasks += count
	}
}
