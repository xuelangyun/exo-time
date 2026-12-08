package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"video-stats/internal/model"
)

// Store 封装 SQLite 数据库连接与数据访问操作
type Store struct {
	db *sql.DB // 数据库连接池（单写连接避免锁冲突）
}

// Open 初始化并打开 SQLite 数据库，自动建表和创建索引
func Open(dbPath string) (*Store, error) {
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("打开数据库失败: %w", err)
	}

	// 单本地 SQLite 文件限制为单连接并发，彻底规避 SQLITE_BUSY
	db.SetMaxOpenConns(1)

	pragmas := []string{
		"PRAGMA journal_mode=WAL;",
		"PRAGMA busy_timeout=5000;",
		"PRAGMA synchronous=NORMAL;",
		"PRAGMA foreign_keys=ON;",
	}
	for _, p := range pragmas {
		if _, err := db.Exec(p); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("执行 PRAGMA(%s) 失败: %w", p, err)
		}
	}

	s := &Store{db: db}
	if err := s.initSchema(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

// Close 关闭数据库连接
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

// initSchema 创建业务表和查询索引
func (s *Store) initSchema() error {
	const ddl = `
CREATE TABLE IF NOT EXISTS work_sessions (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	work_date TEXT NOT NULL,
	raw_task_name TEXT NOT NULL,
	scene_name TEXT NOT NULL,
	category TEXT NOT NULL DEFAULT '',
	session_name TEXT NOT NULL,
	person_name TEXT NOT NULL DEFAULT '',
	height_cm INTEGER NOT NULL DEFAULT 0,
	seq_no INTEGER NOT NULL DEFAULT 0,
	has_orbbec INTEGER NOT NULL,
	duration_sec REAL NOT NULL,
	total_size_bytes INTEGER NOT NULL,
	video_size_bytes INTEGER NOT NULL,
	base_video_size_bytes INTEGER NOT NULL,
	file_count INTEGER NOT NULL,
	video_count INTEGER NOT NULL,
	base_video_path TEXT NOT NULL,
	dir_path TEXT NOT NULL,
	scanned_at TEXT NOT NULL,
	updated_at TEXT NOT NULL,
	UNIQUE(work_date, raw_task_name, session_name)
);

CREATE INDEX IF NOT EXISTS idx_sessions_date ON work_sessions(work_date);
CREATE INDEX IF NOT EXISTS idx_sessions_scene ON work_sessions(scene_name);
CREATE INDEX IF NOT EXISTS idx_sessions_category ON work_sessions(category);
CREATE INDEX IF NOT EXISTS idx_sessions_orbbec ON work_sessions(has_orbbec);
CREATE INDEX IF NOT EXISTS idx_sessions_person ON work_sessions(person_name);

CREATE TABLE IF NOT EXISTS scan_logs (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	scan_path TEXT NOT NULL,
	category TEXT NOT NULL DEFAULT '',
	force_update INTEGER NOT NULL DEFAULT 0,
	status TEXT NOT NULL,
	total_found INTEGER NOT NULL DEFAULT 0,
	added_count INTEGER NOT NULL DEFAULT 0,
	skipped_count INTEGER NOT NULL DEFAULT 0,
	updated_count INTEGER NOT NULL DEFAULT 0,
	failed_count INTEGER NOT NULL DEFAULT 0,
	error_details TEXT NOT NULL DEFAULT '[]',
	started_at TEXT NOT NULL,
	finished_at TEXT NOT NULL DEFAULT ''
);
`
	if _, err := s.db.Exec(ddl); err != nil {
		return fmt.Errorf("初始化数据库表结构失败: %w", err)
	}
	return nil
}

// SessionExists 根据业务唯一键（日期 + 原始任务名 + 工作目录名）判断记录是否已存在
func (s *Store) SessionExists(workDate, rawTaskName, sessionName string) (bool, error) {
	var exists int
	err := s.db.QueryRow(
		`SELECT 1 FROM work_sessions WHERE work_date = ? AND raw_task_name = ? AND session_name = ? LIMIT 1`,
		workDate, rawTaskName, sessionName,
	).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// UpsertSession 按业务唯一键插入或更新工作记录，返回动作类型（added/skipped/updated）
func (s *Store) UpsertSession(rec model.SessionRecord, forceUpdate bool) (string, error) {
	now := time.Now().Format(time.RFC3339)
	if rec.ScannedAt == "" {
		rec.ScannedAt = now
	}
	rec.UpdatedAt = now

	tx, err := s.db.Begin()
	if err != nil {
		return "", err
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()

	var existingID int64
	var existingCategory string
	err = tx.QueryRow(
		`SELECT id, category FROM work_sessions WHERE work_date = ? AND raw_task_name = ? AND session_name = ?`,
		rec.WorkDate, rec.RawTaskName, rec.SessionName,
	).Scan(&existingID, &existingCategory)

	if errors.Is(err, sql.ErrNoRows) {
		hasOrbbecInt := 0
		if rec.HasOrbbec {
			hasOrbbecInt = 1
		}
		_, err = tx.Exec(`
			INSERT INTO work_sessions (
				work_date, raw_task_name, scene_name, category, session_name,
				person_name, height_cm, seq_no, has_orbbec, duration_sec,
				total_size_bytes, video_size_bytes, base_video_size_bytes,
				file_count, video_count, base_video_path, dir_path, scanned_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			rec.WorkDate, rec.RawTaskName, rec.SceneName, rec.Category, rec.SessionName,
			rec.PersonName, rec.HeightCm, rec.SeqNo, hasOrbbecInt, rec.DurationSec,
			rec.TotalSizeBytes, rec.VideoSizeBytes, rec.BaseVideoSizeBytes,
			rec.FileCount, rec.VideoCount, rec.BaseVideoPath, rec.DirPath, rec.ScannedAt, rec.UpdatedAt,
		)
		if err != nil {
			return "", fmt.Errorf("插入工作记录失败: %w", err)
		}
		if err = tx.Commit(); err != nil {
			return "", err
		}
		return "added", nil
	}
	if err != nil {
		return "", err
	}

	if !forceUpdate {
		_ = tx.Rollback()
		return "skipped", nil
	}

	// 强制更新时若未显式传入新分类，保留人工已维护的分类
	finalCategory := strings.TrimSpace(rec.Category)
	if finalCategory == "" {
		finalCategory = existingCategory
	}

	hasOrbbecInt := 0
	if rec.HasOrbbec {
		hasOrbbecInt = 1
	}
	_, err = tx.Exec(`
		UPDATE work_sessions SET
			scene_name = ?, category = ?, person_name = ?, height_cm = ?, seq_no = ?,
			has_orbbec = ?, duration_sec = ?, total_size_bytes = ?, video_size_bytes = ?,
			base_video_size_bytes = ?, file_count = ?, video_count = ?,
			base_video_path = ?, dir_path = ?, updated_at = ?
		WHERE id = ?`,
		rec.SceneName, finalCategory, rec.PersonName, rec.HeightCm, rec.SeqNo,
		hasOrbbecInt, rec.DurationSec, rec.TotalSizeBytes, rec.VideoSizeBytes,
		rec.BaseVideoSizeBytes, rec.FileCount, rec.VideoCount,
		rec.BaseVideoPath, rec.DirPath, rec.UpdatedAt, existingID,
	)
	if err != nil {
		return "", fmt.Errorf("更新工作记录失败: %w", err)
	}
	if err = tx.Commit(); err != nil {
		return "", err
	}
	return "updated", nil
}

// LoadExistingKeys 一次性加载数据库中已存在的业务唯一键，用于扫描前高速内存去重
func (s *Store) LoadExistingKeys() ([]model.SessionKey, error) {
	rows, err := s.db.Query(`SELECT work_date, raw_task_name, session_name FROM work_sessions`)
	if err != nil {
		return nil, fmt.Errorf("加载已存在业务唯一键失败: %w", err)
	}
	defer rows.Close()

	keys := make([]model.SessionKey, 0, 512)
	for rows.Next() {
		var k model.SessionKey
		if err := rows.Scan(&k.WorkDate, &k.RawTaskName, &k.SessionName); err != nil {
			return nil, err
		}
		keys = append(keys, k)
	}
	return keys, rows.Err()
}

// BatchUpsertSessions 在单事务内使用预处理语句批量插入或更新工作记录
func (s *Store) BatchUpsertSessions(records []model.SessionRecord, forceUpdate bool) (model.BatchUpsertResult, error) {
	var res model.BatchUpsertResult
	if len(records) == 0 {
		return res, nil
	}

	tx, err := s.db.Begin()
	if err != nil {
		return res, err
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()

	stmtSelect, err := tx.Prepare(`SELECT id, category FROM work_sessions WHERE work_date = ? AND raw_task_name = ? AND session_name = ?`)
	if err != nil {
		return res, err
	}
	defer stmtSelect.Close()

	stmtInsert, err := tx.Prepare(`
		INSERT INTO work_sessions (
			work_date, raw_task_name, scene_name, category, session_name,
			person_name, height_cm, seq_no, has_orbbec, duration_sec,
			total_size_bytes, video_size_bytes, base_video_size_bytes,
			file_count, video_count, base_video_path, dir_path, scanned_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return res, err
	}
	defer stmtInsert.Close()

	stmtUpdate, err := tx.Prepare(`
		UPDATE work_sessions SET
			scene_name = ?, category = ?, person_name = ?, height_cm = ?, seq_no = ?,
			has_orbbec = ?, duration_sec = ?, total_size_bytes = ?, video_size_bytes = ?,
			base_video_size_bytes = ?, file_count = ?, video_count = ?,
			base_video_path = ?, dir_path = ?, updated_at = ?
		WHERE id = ?`)
	if err != nil {
		return res, err
	}
	defer stmtUpdate.Close()

	now := time.Now().Format(time.RFC3339)
	for _, rec := range records {
		if rec.ScannedAt == "" {
			rec.ScannedAt = now
		}
		rec.UpdatedAt = now

		hasOrbbecInt := 0
		if rec.HasOrbbec {
			hasOrbbecInt = 1
		}

		var existingID int64
		var existingCategory string
		scanErr := stmtSelect.QueryRow(rec.WorkDate, rec.RawTaskName, rec.SessionName).Scan(&existingID, &existingCategory)
		if errors.Is(scanErr, sql.ErrNoRows) {
			if _, err = stmtInsert.Exec(
				rec.WorkDate, rec.RawTaskName, rec.SceneName, rec.Category, rec.SessionName,
				rec.PersonName, rec.HeightCm, rec.SeqNo, hasOrbbecInt, rec.DurationSec,
				rec.TotalSizeBytes, rec.VideoSizeBytes, rec.BaseVideoSizeBytes,
				rec.FileCount, rec.VideoCount, rec.BaseVideoPath, rec.DirPath, rec.ScannedAt, rec.UpdatedAt,
			); err != nil {
				return res, fmt.Errorf("批量插入工作记录失败: %w", err)
			}
			res.Added++
			continue
		}
		if scanErr != nil {
			err = scanErr
			return res, scanErr
		}

		if !forceUpdate {
			res.Skipped++
			continue
		}

		finalCategory := strings.TrimSpace(rec.Category)
		if finalCategory == "" {
			finalCategory = existingCategory
		}
		if _, err = stmtUpdate.Exec(
			rec.SceneName, finalCategory, rec.PersonName, rec.HeightCm, rec.SeqNo,
			hasOrbbecInt, rec.DurationSec, rec.TotalSizeBytes, rec.VideoSizeBytes,
			rec.BaseVideoSizeBytes, rec.FileCount, rec.VideoCount,
			rec.BaseVideoPath, rec.DirPath, rec.UpdatedAt, existingID,
		); err != nil {
			return res, fmt.Errorf("批量更新工作记录失败: %w", err)
		}
		res.Updated++
	}

	if err = tx.Commit(); err != nil {
		return res, err
	}
	return res, nil
}

// buildSessionWhereClause 构造工作记录查询的 WHERE 子句与绑定参数
func buildSessionWhereClause(deviceType, sceneName, category, dateFrom, dateTo, keyword string) (string, []any) {
	clauses := make([]string, 0, 6)
	args := make([]any, 0, 8)

	switch deviceType {
	case "orbbec":
		clauses = append(clauses, "has_orbbec = 1")
	case "non_orbbec":
		clauses = append(clauses, "has_orbbec = 0")
	}

	if sceneName != "" {
		clauses = append(clauses, "scene_name = ?")
		args = append(args, sceneName)
	}
	if category != "" {
		if category == "__EMPTY__" {
			clauses = append(clauses, "category = ''")
		} else {
			clauses = append(clauses, "category = ?")
			args = append(args, category)
		}
	}
	if df := normalizeDateInput(dateFrom); df != "" {
		clauses = append(clauses, "work_date >= ?")
		args = append(args, df)
	}
	if dt := normalizeDateInput(dateTo); dt != "" {
		clauses = append(clauses, "work_date <= ?")
		args = append(args, dt)
	}
	if kw := strings.TrimSpace(keyword); kw != "" {
		like := "%" + kw + "%"
		clauses = append(clauses, "(person_name LIKE ? OR raw_task_name LIKE ? OR scene_name LIKE ? OR session_name LIKE ?)")
		args = append(args, like, like, like, like)
	}

	if len(clauses) == 0 {
		return "", args
	}
	return "WHERE " + strings.Join(clauses, " AND "), args
}

// normalizeDateInput 将 YYYY-MM-DD 格式日期转换为数据库一致的 YYYYMMDD 格式
func normalizeDateInput(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.ReplaceAll(s, "-", "")
	return s
}

// resolveSortOrder 白名单校验排序字段与方向，防止 SQL 注入
func resolveSortOrder(sortBy, sortOrder string) string {
	col := "work_date"
	switch sortBy {
	case "work_date":
		col = "work_date"
	case "scene_name":
		col = "scene_name"
	case "category":
		col = "category"
	case "person_name":
		col = "person_name"
	case "has_orbbec":
		col = "has_orbbec"
	case "duration_sec":
		col = "duration_sec"
	case "total_size_bytes":
		col = "total_size_bytes"
	case "video_size_bytes":
		col = "video_size_bytes"
	case "updated_at":
		col = "updated_at"
	}

	dir := "DESC"
	if strings.EqualFold(sortOrder, "asc") {
		dir = "ASC"
	}
	return fmt.Sprintf("%s %s, id DESC", col, dir)
}

// QuerySessions 分页、排序、多维筛选查询有效工作明细
func (s *Store) QuerySessions(filter model.SessionFilter) (model.SessionListResponse, error) {
	page := filter.Page
	if page < 1 {
		page = 1
	}
	pageSize := filter.PageSize
	if pageSize <= 0 {
		pageSize = 20
	}
	if pageSize > 5000 {
		pageSize = 5000
	}

	whereSQL, args := buildSessionWhereClause(
		filter.DeviceType,
		filter.SceneName,
		filter.Category,
		filter.DateFrom,
		filter.DateTo,
		filter.Keyword,
	)

	var resp model.SessionListResponse
	resp.Page = page
	resp.PageSize = pageSize
	resp.Items = make([]model.SessionRecord, 0)

	sumSQL := fmt.Sprintf(`
		SELECT COUNT(*), COALESCE(SUM(duration_sec), 0), COALESCE(SUM(total_size_bytes), 0), COALESCE(SUM(video_size_bytes), 0)
		FROM work_sessions %s`, whereSQL)
	if err := s.db.QueryRow(sumSQL, args...).Scan(
		&resp.Total,
		&resp.TotalDurationSec,
		&resp.TotalSizeBytes,
		&resp.TotalVideoSizeBytes,
	); err != nil {
		return resp, fmt.Errorf("汇总明细计数失败: %w", err)
	}

	orderSQL := resolveSortOrder(filter.SortBy, filter.SortOrder)
	offset := (page - 1) * pageSize
	queryArgs := append(append([]any{}, args...), pageSize, offset)

	listSQL := fmt.Sprintf(`
		SELECT id, work_date, raw_task_name, scene_name, category, session_name,
		       person_name, height_cm, seq_no, has_orbbec, duration_sec,
		       total_size_bytes, video_size_bytes, base_video_size_bytes,
		       file_count, video_count, base_video_path, dir_path, scanned_at, updated_at
		FROM work_sessions %s
		ORDER BY %s
		LIMIT ? OFFSET ?`, whereSQL, orderSQL)

	rows, err := s.db.Query(listSQL, queryArgs...)
	if err != nil {
		return resp, fmt.Errorf("查询工作明细失败: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var item model.SessionRecord
		var hasOrbbecInt int
		if err := rows.Scan(
			&item.ID, &item.WorkDate, &item.RawTaskName, &item.SceneName, &item.Category, &item.SessionName,
			&item.PersonName, &item.HeightCm, &item.SeqNo, &hasOrbbecInt, &item.DurationSec,
			&item.TotalSizeBytes, &item.VideoSizeBytes, &item.BaseVideoSizeBytes,
			&item.FileCount, &item.VideoCount, &item.BaseVideoPath, &item.DirPath, &item.ScannedAt, &item.UpdatedAt,
		); err != nil {
			return resp, err
		}
		item.HasOrbbec = hasOrbbecInt == 1
		resp.Items = append(resp.Items, item)
	}
	return resp, rows.Err()
}

// BatchUpdateCategory 批量修改指定工作记录的场景分类
func (s *Store) BatchUpdateCategory(req model.BatchCategoryRequest) (int64, error) {
	if len(req.IDs) == 0 {
		return 0, nil
	}
	placeholders := make([]string, len(req.IDs))
	args := make([]any, 0, len(req.IDs)+2)
	args = append(args, strings.TrimSpace(req.Category), time.Now().Format(time.RFC3339))
	for i, id := range req.IDs {
		placeholders[i] = "?"
		args = append(args, id)
	}

	query := fmt.Sprintf(
		`UPDATE work_sessions SET category = ?, updated_at = ? WHERE id IN (%s)`,
		strings.Join(placeholders, ","),
	)
	res, err := s.db.Exec(query, args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// BatchDeleteSessions 批量删除指定工作记录
func (s *Store) BatchDeleteSessions(req model.BatchDeleteRequest) (int64, error) {
	if len(req.IDs) == 0 {
		return 0, nil
	}
	placeholders := make([]string, len(req.IDs))
	args := make([]any, 0, len(req.IDs))
	for i, id := range req.IDs {
		placeholders[i] = "?"
		args = append(args, id)
	}

	query := fmt.Sprintf(`DELETE FROM work_sessions WHERE id IN (%s)`, strings.Join(placeholders, ","))
	res, err := s.db.Exec(query, args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// CreateScanLog 创建一条新的扫描日志记录并返回自增 ID
func (s *Store) CreateScanLog(scanPath, category string, forceUpdate bool, startedAt string) (int64, error) {
	forceInt := 0
	if forceUpdate {
		forceInt = 1
	}
	res, err := s.db.Exec(`
		INSERT INTO scan_logs (scan_path, category, force_update, status, started_at)
		VALUES (?, ?, ?, 'running', ?)`,
		scanPath, category, forceInt, startedAt,
	)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// FinishScanLog 在扫描结束或取消时回写扫描结果统计与异常详情
func (s *Store) FinishScanLog(logItem model.ScanLog) error {
	_, err := s.db.Exec(`
		UPDATE scan_logs SET
			status = ?, total_found = ?, added_count = ?, skipped_count = ?,
			updated_count = ?, failed_count = ?, error_details = ?, finished_at = ?
		WHERE id = ?`,
		logItem.Status, logItem.TotalFound, logItem.AddedCount, logItem.SkippedCount,
		logItem.UpdatedCount, logItem.FailedCount, logItem.ErrorDetails, logItem.FinishedAt, logItem.ID,
	)
	return err
}

// ListScanLogs 查询最近的扫描历史记录
func (s *Store) ListScanLogs(limit int) ([]model.ScanLog, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.db.Query(`
		SELECT id, scan_path, category, force_update, status,
		       total_found, added_count, skipped_count, updated_count, failed_count,
		       error_details, started_at, finished_at
		FROM scan_logs
		ORDER BY id DESC
		LIMIT ?`, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	logs := make([]model.ScanLog, 0)
	for rows.Next() {
		var item model.ScanLog
		var forceInt int
		if err := rows.Scan(
			&item.ID, &item.ScanPath, &item.Category, &forceInt, &item.Status,
			&item.TotalFound, &item.AddedCount, &item.SkippedCount, &item.UpdatedCount, &item.FailedCount,
			&item.ErrorDetails, &item.StartedAt, &item.FinishedAt,
		); err != nil {
			return nil, err
		}
		item.ForceUpdate = forceInt == 1
		logs = append(logs, item)
	}
	return logs, rows.Err()
}
