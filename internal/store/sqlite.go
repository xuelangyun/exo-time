package store

import (
	"database/sql"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"video-stats/internal/model"
)

var supportedEnvOSOrder = []string{"windows", "linux", "darwin"}

// Store 封装 SQLite 数据库连接与数据访问操作
type Store struct {
	db *sql.DB // 数据库连接池（单写连接避免锁冲突）
}

// Open 初始化并打开 SQLite 数据库，自动建表、同步字段中文注释并创建索引
func Open(dbPath string) (*Store, error) {
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("打开数据库失败: %w", err)
	}

	// 单本地 SQLite 文件限制为单连接并发，彻底规避 SQLITE_BUSY
	db.SetMaxOpenConns(1)

	// 使用 DELETE 日志模式，确保单 .db 文件在 Windows 与 Linux 间拷贝共用时数据完整无残留 WAL 文件
	pragmas := []string{
		"PRAGMA journal_mode=DELETE;",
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

// initSchema 创建带字段中文注释的业务表、索引与元数据注释表
func (s *Store) initSchema() error {
	const ddl = `
CREATE TABLE IF NOT EXISTS work_sessions (
	id INTEGER PRIMARY KEY AUTOINCREMENT, -- 主键自增ID
	rel_dir_path TEXT NOT NULL UNIQUE, -- 跨平台规范化相对工作目录路径（全局唯一键，统一使用 / 分隔）
	rel_base_video_path TEXT NOT NULL DEFAULT '', -- 基准视频相对工作目录路径（统一使用 / 分隔）
	work_date TEXT NOT NULL, -- 采集日期（YYYYMMDD，未知则为 UNKNOWN）
	raw_task_name TEXT NOT NULL, -- 原始任务目录名称
	scene_name TEXT NOT NULL, -- 归一化后的场景名称
	category TEXT NOT NULL DEFAULT '', -- 场景分类（如 家居、工业）
	session_name TEXT NOT NULL, -- 采集工作目录名称（如 fanwenpeng-173-1）
	person_name TEXT NOT NULL DEFAULT '', -- 采集人员姓名
	height_cm INTEGER NOT NULL DEFAULT 0, -- 人员身高（厘米）
	seq_no INTEGER NOT NULL DEFAULT 0, -- 任务序号
	has_orbbec INTEGER NOT NULL, -- 是否包含奥比设备（1有/0无）
	duration_sec REAL NOT NULL, -- 基准视频时长（秒）
	total_size_bytes INTEGER NOT NULL, -- 工作目录全部文件累计大小（字节）
	video_size_bytes INTEGER NOT NULL, -- 纯视频文件累计大小（字节）
	base_video_size_bytes INTEGER NOT NULL, -- 基准视频自身文件大小（字节）
	file_count INTEGER NOT NULL, -- 目录内全部文件数量
	video_count INTEGER NOT NULL, -- 目录内视频文件数量
	source_os TEXT NOT NULL DEFAULT '', -- 数据来源操作系统（windows/linux/both）
	win_dir_path TEXT NOT NULL DEFAULT '', -- Windows 端工作目录完整路径
	win_base_video_path TEXT NOT NULL DEFAULT '', -- Windows 端基准视频完整路径
	linux_dir_path TEXT NOT NULL DEFAULT '', -- Linux 端工作目录完整路径
	linux_base_video_path TEXT NOT NULL DEFAULT '', -- Linux 端基准视频完整路径
	scanned_at TEXT NOT NULL, -- 首次扫描入库时间（RFC3339）
	updated_at TEXT NOT NULL -- 最近更新时间（RFC3339）
);

CREATE INDEX IF NOT EXISTS idx_sessions_date ON work_sessions(work_date);
CREATE INDEX IF NOT EXISTS idx_sessions_scene ON work_sessions(scene_name);
CREATE INDEX IF NOT EXISTS idx_sessions_category ON work_sessions(category);
CREATE INDEX IF NOT EXISTS idx_sessions_orbbec ON work_sessions(has_orbbec);
CREATE INDEX IF NOT EXISTS idx_sessions_person ON work_sessions(person_name);
CREATE INDEX IF NOT EXISTS idx_sessions_source_os ON work_sessions(source_os);
CREATE INDEX IF NOT EXISTS idx_sessions_scanned_at ON work_sessions(scanned_at);

CREATE TABLE IF NOT EXISTS scan_logs (
	id INTEGER PRIMARY KEY AUTOINCREMENT, -- 扫描日志主键ID
	scan_os TEXT NOT NULL DEFAULT '', -- 执行扫描的操作系统环境
	scan_path TEXT NOT NULL, -- 本次扫描的根路径摘要
	category TEXT NOT NULL DEFAULT '', -- 本次扫描指定的默认场景分类
	force_update INTEGER NOT NULL DEFAULT 0, -- 是否开启强制更新（1是/0否）
	status TEXT NOT NULL, -- 扫描状态（running/completed/cancelled/failed）
	total_found INTEGER NOT NULL DEFAULT 0, -- 发现的有效工作目录总数
	added_count INTEGER NOT NULL DEFAULT 0, -- 新增入库数量
	skipped_count INTEGER NOT NULL DEFAULT 0, -- 跳过重复数量
	duplicate_count INTEGER NOT NULL DEFAULT 0, -- 命中相对路径重复数量
	updated_count INTEGER NOT NULL DEFAULT 0, -- 强制更新数量
	failed_count INTEGER NOT NULL DEFAULT 0, -- 处理失败数量
	error_details TEXT NOT NULL DEFAULT '[]', -- 异常目录明细 JSON 数组
	duplicate_details TEXT NOT NULL DEFAULT '[]', -- 重复记录对比与处理状态 JSON 数组
	started_at TEXT NOT NULL, -- 扫描开始时间（RFC3339）
	finished_at TEXT NOT NULL DEFAULT '' -- 扫描结束时间（RFC3339）
);

CREATE TABLE IF NOT EXISTS env_settings (
	os_type TEXT PRIMARY KEY, -- 操作系统标识（windows/linux/darwin）
	ffprobe_path TEXT NOT NULL DEFAULT '', -- 该环境下配置的 ffprobe 可执行文件路径
	updated_at TEXT NOT NULL -- 配置最近更新时间（RFC3339）
);

CREATE TABLE IF NOT EXISTS table_column_comments (
	table_name TEXT NOT NULL, -- 数据表名称
	column_name TEXT NOT NULL, -- 字段名称
	data_type TEXT NOT NULL, -- 字段数据类型
	column_comment TEXT NOT NULL, -- 字段中文注释说明
	updated_at TEXT NOT NULL, -- 注释同步时间（RFC3339）
	PRIMARY KEY (table_name, column_name)
);
`
	if _, err := s.db.Exec(ddl); err != nil {
		return fmt.Errorf("初始化数据库表结构失败: %w", err)
	}
	if err := s.syncColumnComments(); err != nil {
		return fmt.Errorf("同步字段中文注释元数据失败: %w", err)
	}
	return nil
}

// syncColumnComments 将所有业务表与配置表的字段中文注释幂等写入 table_column_comments 表
func (s *Store) syncColumnComments() error {
	comments := []model.TableColumnComment{
		{TableName: "work_sessions", ColumnName: "id", DataType: "INTEGER", ColumnComment: "主键自增ID"},
		{TableName: "work_sessions", ColumnName: "rel_dir_path", DataType: "TEXT", ColumnComment: "跨平台规范化相对工作目录路径（全局唯一键，统一使用 / 分隔）"},
		{TableName: "work_sessions", ColumnName: "rel_base_video_path", DataType: "TEXT", ColumnComment: "基准视频相对工作目录路径（统一使用 / 分隔）"},
		{TableName: "work_sessions", ColumnName: "work_date", DataType: "TEXT", ColumnComment: "采集日期（YYYYMMDD，未知则为 UNKNOWN）"},
		{TableName: "work_sessions", ColumnName: "raw_task_name", DataType: "TEXT", ColumnComment: "原始任务目录名称"},
		{TableName: "work_sessions", ColumnName: "scene_name", DataType: "TEXT", ColumnComment: "归一化后的场景名称"},
		{TableName: "work_sessions", ColumnName: "category", DataType: "TEXT", ColumnComment: "场景分类（如 家居、工业）"},
		{TableName: "work_sessions", ColumnName: "session_name", DataType: "TEXT", ColumnComment: "采集工作目录名称（如 fanwenpeng-173-1）"},
		{TableName: "work_sessions", ColumnName: "person_name", DataType: "TEXT", ColumnComment: "采集人员姓名"},
		{TableName: "work_sessions", ColumnName: "height_cm", DataType: "INTEGER", ColumnComment: "人员身高（厘米）"},
		{TableName: "work_sessions", ColumnName: "seq_no", DataType: "INTEGER", ColumnComment: "任务序号"},
		{TableName: "work_sessions", ColumnName: "has_orbbec", DataType: "INTEGER", ColumnComment: "是否包含奥比设备（1有/0无）"},
		{TableName: "work_sessions", ColumnName: "duration_sec", DataType: "REAL", ColumnComment: "基准视频时长（秒）"},
		{TableName: "work_sessions", ColumnName: "total_size_bytes", DataType: "INTEGER", ColumnComment: "工作目录全部文件累计大小（字节）"},
		{TableName: "work_sessions", ColumnName: "video_size_bytes", DataType: "INTEGER", ColumnComment: "纯视频文件累计大小（字节）"},
		{TableName: "work_sessions", ColumnName: "base_video_size_bytes", DataType: "INTEGER", ColumnComment: "基准视频自身文件大小（字节）"},
		{TableName: "work_sessions", ColumnName: "file_count", DataType: "INTEGER", ColumnComment: "目录内全部文件数量"},
		{TableName: "work_sessions", ColumnName: "video_count", DataType: "INTEGER", ColumnComment: "目录内视频文件数量"},
		{TableName: "work_sessions", ColumnName: "source_os", DataType: "TEXT", ColumnComment: "数据来源操作系统（windows/linux/both）"},
		{TableName: "work_sessions", ColumnName: "win_dir_path", DataType: "TEXT", ColumnComment: "Windows 端工作目录完整路径"},
		{TableName: "work_sessions", ColumnName: "win_base_video_path", DataType: "TEXT", ColumnComment: "Windows 端基准视频完整路径"},
		{TableName: "work_sessions", ColumnName: "linux_dir_path", DataType: "TEXT", ColumnComment: "Linux 端工作目录完整路径"},
		{TableName: "work_sessions", ColumnName: "linux_base_video_path", DataType: "TEXT", ColumnComment: "Linux 端基准视频完整路径"},
		{TableName: "work_sessions", ColumnName: "scanned_at", DataType: "TEXT", ColumnComment: "首次扫描入库时间（RFC3339）"},
		{TableName: "work_sessions", ColumnName: "updated_at", DataType: "TEXT", ColumnComment: "最近更新时间（RFC3339）"},

		{TableName: "scan_logs", ColumnName: "id", DataType: "INTEGER", ColumnComment: "扫描日志主键ID"},
		{TableName: "scan_logs", ColumnName: "scan_os", DataType: "TEXT", ColumnComment: "执行扫描的操作系统环境"},
		{TableName: "scan_logs", ColumnName: "scan_path", DataType: "TEXT", ColumnComment: "本次扫描的根路径摘要"},
		{TableName: "scan_logs", ColumnName: "category", DataType: "TEXT", ColumnComment: "本次扫描指定的默认场景分类"},
		{TableName: "scan_logs", ColumnName: "force_update", DataType: "INTEGER", ColumnComment: "是否开启强制更新（1是/0否）"},
		{TableName: "scan_logs", ColumnName: "status", DataType: "TEXT", ColumnComment: "扫描状态（running/completed/cancelled/failed）"},
		{TableName: "scan_logs", ColumnName: "total_found", DataType: "INTEGER", ColumnComment: "发现的有效工作目录总数"},
		{TableName: "scan_logs", ColumnName: "added_count", DataType: "INTEGER", ColumnComment: "新增入库数量"},
		{TableName: "scan_logs", ColumnName: "skipped_count", DataType: "INTEGER", ColumnComment: "跳过重复数量"},
		{TableName: "scan_logs", ColumnName: "duplicate_count", DataType: "INTEGER", ColumnComment: "命中相对路径重复数量"},
		{TableName: "scan_logs", ColumnName: "updated_count", DataType: "INTEGER", ColumnComment: "强制更新数量"},
		{TableName: "scan_logs", ColumnName: "failed_count", DataType: "INTEGER", ColumnComment: "处理失败数量"},
		{TableName: "scan_logs", ColumnName: "error_details", DataType: "TEXT", ColumnComment: "异常目录明细 JSON 数组"},
		{TableName: "scan_logs", ColumnName: "duplicate_details", DataType: "TEXT", ColumnComment: "重复记录对比与处理状态 JSON 数组"},
		{TableName: "scan_logs", ColumnName: "started_at", DataType: "TEXT", ColumnComment: "扫描开始时间（RFC3339）"},
		{TableName: "scan_logs", ColumnName: "finished_at", DataType: "TEXT", ColumnComment: "扫描结束时间（RFC3339）"},

		{TableName: "env_settings", ColumnName: "os_type", DataType: "TEXT", ColumnComment: "操作系统标识（windows/linux/darwin）"},
		{TableName: "env_settings", ColumnName: "ffprobe_path", DataType: "TEXT", ColumnComment: "该环境下配置的 ffprobe 可执行文件路径"},
		{TableName: "env_settings", ColumnName: "updated_at", DataType: "TEXT", ColumnComment: "配置最近更新时间（RFC3339）"},

		{TableName: "table_column_comments", ColumnName: "table_name", DataType: "TEXT", ColumnComment: "数据表名称"},
		{TableName: "table_column_comments", ColumnName: "column_name", DataType: "TEXT", ColumnComment: "字段名称"},
		{TableName: "table_column_comments", ColumnName: "data_type", DataType: "TEXT", ColumnComment: "字段数据类型"},
		{TableName: "table_column_comments", ColumnName: "column_comment", DataType: "TEXT", ColumnComment: "字段中文注释说明"},
		{TableName: "table_column_comments", ColumnName: "updated_at", DataType: "TEXT", ColumnComment: "注释同步时间（RFC3339）"},
	}

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()

	stmt, err := tx.Prepare(`
		INSERT INTO table_column_comments (table_name, column_name, data_type, column_comment, updated_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(table_name, column_name) DO UPDATE SET
			data_type = excluded.data_type,
			column_comment = excluded.column_comment,
			updated_at = excluded.updated_at`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	now := time.Now().Format(time.RFC3339)
	for _, item := range comments {
		if _, err = stmt.Exec(item.TableName, item.ColumnName, item.DataType, item.ColumnComment, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// NormalizeOS 归一化操作系统标识，将非 Windows 平台归为 linux 或保留 darwin 用于环境配置
func NormalizeOS(osName string) string {
	lower := strings.ToLower(strings.TrimSpace(osName))
	switch lower {
	case "windows", "win":
		return "windows"
	case "darwin", "macos":
		return "darwin"
	case "both":
		return "both"
	case "":
		if runtime.GOOS == "windows" {
			return "windows"
		}
		return "linux"
	default:
		return "linux"
	}
}

// normalizeSessionSourceOS 将记录的来源环境归一化为 windows / linux / both
func normalizeSessionSourceOS(osName string) string {
	norm := NormalizeOS(osName)
	if norm == "darwin" {
		return "linux"
	}
	return norm
}

// mergeSourceOS 合并已有与新扫入的来源环境标识（双端均有数据时返回 both）
func mergeSourceOS(existing, incoming string) string {
	e := normalizeSessionSourceOS(existing)
	i := normalizeSessionSourceOS(incoming)
	if e == "" {
		return i
	}
	if i == "" || e == i || e == "both" {
		return e
	}
	if i == "both" {
		return "both"
	}
	return "both"
}

// firstNonEmpty 返回首个非空字符串
func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// buildFallbackRelDirPath 在未传入 rel_dir_path 时根据业务字段生成规范化相对路径兜底值
func buildFallbackRelDirPath(rec model.SessionRecord) string {
	parts := make([]string, 0, 3)
	if strings.TrimSpace(rec.WorkDate) != "" {
		parts = append(parts, strings.TrimSpace(rec.WorkDate))
	}
	if strings.TrimSpace(rec.RawTaskName) != "" {
		parts = append(parts, strings.TrimSpace(rec.RawTaskName))
	}
	if strings.TrimSpace(rec.SessionName) != "" {
		parts = append(parts, strings.TrimSpace(rec.SessionName))
	}
	return strings.Join(parts, "/")
}

// fillRecordPlatformPaths 根据 SourceOS 与兼容路径字段补全对应平台路径列
func fillRecordPlatformPaths(rec *model.SessionRecord) {
	if strings.TrimSpace(rec.RelDirPath) == "" {
		rec.RelDirPath = buildFallbackRelDirPath(*rec)
	}
	rec.RelDirPath = strings.ReplaceAll(strings.TrimSpace(rec.RelDirPath), `\`, `/`)
	rec.RelBaseVideoPath = strings.ReplaceAll(strings.TrimSpace(rec.RelBaseVideoPath), `\`, `/`)

	srcOS := normalizeSessionSourceOS(rec.SourceOS)
	if srcOS == "" {
		srcOS = normalizeSessionSourceOS(runtime.GOOS)
	}
	rec.SourceOS = srcOS

	if srcOS == "windows" {
		rec.WinDirPath = firstNonEmpty(rec.WinDirPath, rec.DirPath)
		rec.WinBaseVideoPath = firstNonEmpty(rec.WinBaseVideoPath, rec.BaseVideoPath)
	} else if srcOS == "linux" {
		rec.LinuxDirPath = firstNonEmpty(rec.LinuxDirPath, rec.DirPath)
		rec.LinuxBaseVideoPath = firstNonEmpty(rec.LinuxBaseVideoPath, rec.BaseVideoPath)
	}
}

// resolveDisplayPaths 根据当前运行环境为兼容展示字段 DirPath 与 BaseVideoPath 填充最合适路径
func resolveDisplayPaths(rec *model.SessionRecord) {
	if runtime.GOOS == "windows" {
		rec.DirPath = firstNonEmpty(rec.WinDirPath, rec.LinuxDirPath, rec.RelDirPath)
		rec.BaseVideoPath = firstNonEmpty(rec.WinBaseVideoPath, rec.LinuxBaseVideoPath, rec.RelBaseVideoPath)
		return
	}
	rec.DirPath = firstNonEmpty(rec.LinuxDirPath, rec.WinDirPath, rec.RelDirPath)
	rec.BaseVideoPath = firstNonEmpty(rec.LinuxBaseVideoPath, rec.WinBaseVideoPath, rec.RelBaseVideoPath)
}

// SessionExistsByRelPath 根据规范化相对路径判断工作记录是否已存在
func (s *Store) SessionExistsByRelPath(relDirPath string) (bool, error) {
	var exists int
	err := s.db.QueryRow(
		`SELECT 1 FROM work_sessions WHERE rel_dir_path = ? LIMIT 1`,
		strings.ReplaceAll(strings.TrimSpace(relDirPath), `\`, `/`),
	).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// LoadExistingSessions 一次性加载数据库中已存在的相对路径摘要，用于扫描前高速去重与重复对比
func (s *Store) LoadExistingSessions() ([]model.ExistingSessionBrief, error) {
	rows, err := s.db.Query(`
		SELECT id, rel_dir_path, source_os, win_dir_path, win_base_video_path,
		       linux_dir_path, linux_base_video_path, duration_sec, total_size_bytes,
		       category, has_orbbec
		FROM work_sessions`)
	if err != nil {
		return nil, fmt.Errorf("加载已存在记录摘要失败: %w", err)
	}
	defer rows.Close()

	items := make([]model.ExistingSessionBrief, 0, 512)
	for rows.Next() {
		var b model.ExistingSessionBrief
		var hasOrbbecInt int
		if err := rows.Scan(
			&b.ID, &b.RelDirPath, &b.SourceOS, &b.WinDirPath, &b.WinBaseVideoPath,
			&b.LinuxDirPath, &b.LinuxBaseVideoPath, &b.DurationSec, &b.TotalSizeBytes,
			&b.Category, &hasOrbbecInt,
		); err != nil {
			return nil, err
		}
		b.HasOrbbec = hasOrbbecInt == 1
		items = append(items, b)
	}
	return items, rows.Err()
}

// UpsertSession 按规范化相对路径插入或更新工作记录，强制更新时保留另一端路径，返回动作类型（added/skipped/updated）
func (s *Store) UpsertSession(rec model.SessionRecord, forceUpdate bool) (string, error) {
	fillRecordPlatformPaths(&rec)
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
	var existingCategory, existingSourceOS, existingRelBase string
	var existingWinDir, existingWinBase, existingLinuxDir, existingLinuxBase string
	err = tx.QueryRow(`
		SELECT id, category, source_os, rel_base_video_path,
		       win_dir_path, win_base_video_path, linux_dir_path, linux_base_video_path
		FROM work_sessions
		WHERE rel_dir_path = ?`,
		rec.RelDirPath,
	).Scan(
		&existingID, &existingCategory, &existingSourceOS, &existingRelBase,
		&existingWinDir, &existingWinBase, &existingLinuxDir, &existingLinuxBase,
	)

	hasOrbbecInt := 0
	if rec.HasOrbbec {
		hasOrbbecInt = 1
	}

	if errors.Is(err, sql.ErrNoRows) {
		_, err = tx.Exec(`
			INSERT INTO work_sessions (
				rel_dir_path, rel_base_video_path, work_date, raw_task_name, scene_name,
				category, session_name, person_name, height_cm, seq_no, has_orbbec,
				duration_sec, total_size_bytes, video_size_bytes, base_video_size_bytes,
				file_count, video_count, source_os, win_dir_path, win_base_video_path,
				linux_dir_path, linux_base_video_path, scanned_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			rec.RelDirPath, rec.RelBaseVideoPath, rec.WorkDate, rec.RawTaskName, rec.SceneName,
			rec.Category, rec.SessionName, rec.PersonName, rec.HeightCm, rec.SeqNo, hasOrbbecInt,
			rec.DurationSec, rec.TotalSizeBytes, rec.VideoSizeBytes, rec.BaseVideoSizeBytes,
			rec.FileCount, rec.VideoCount, rec.SourceOS, rec.WinDirPath, rec.WinBaseVideoPath,
			rec.LinuxDirPath, rec.LinuxBaseVideoPath, rec.ScannedAt, rec.UpdatedAt,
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

	finalCategory := firstNonEmpty(strings.TrimSpace(rec.Category), existingCategory)
	finalSourceOS := mergeSourceOS(existingSourceOS, rec.SourceOS)
	finalRelBase := firstNonEmpty(rec.RelBaseVideoPath, existingRelBase)
	finalWinDir := firstNonEmpty(rec.WinDirPath, existingWinDir)
	finalWinBase := firstNonEmpty(rec.WinBaseVideoPath, existingWinBase)
	finalLinuxDir := firstNonEmpty(rec.LinuxDirPath, existingLinuxDir)
	finalLinuxBase := firstNonEmpty(rec.LinuxBaseVideoPath, existingLinuxBase)

	_, err = tx.Exec(`
		UPDATE work_sessions SET
			rel_base_video_path = ?, work_date = ?, raw_task_name = ?, scene_name = ?,
			category = ?, session_name = ?, person_name = ?, height_cm = ?, seq_no = ?,
			has_orbbec = ?, duration_sec = ?, total_size_bytes = ?, video_size_bytes = ?,
			base_video_size_bytes = ?, file_count = ?, video_count = ?, source_os = ?,
			win_dir_path = ?, win_base_video_path = ?, linux_dir_path = ?, linux_base_video_path = ?,
			updated_at = ?
		WHERE id = ?`,
		finalRelBase, rec.WorkDate, rec.RawTaskName, rec.SceneName,
		finalCategory, rec.SessionName, rec.PersonName, rec.HeightCm, rec.SeqNo,
		hasOrbbecInt, rec.DurationSec, rec.TotalSizeBytes, rec.VideoSizeBytes,
		rec.BaseVideoSizeBytes, rec.FileCount, rec.VideoCount, finalSourceOS,
		finalWinDir, finalWinBase, finalLinuxDir, finalLinuxBase,
		rec.UpdatedAt, existingID,
	)
	if err != nil {
		return "", fmt.Errorf("更新工作记录失败: %w", err)
	}
	if err = tx.Commit(); err != nil {
		return "", err
	}
	return "updated", nil
}

// BatchUpsertSessions 在单事务内使用预处理语句按相对路径批量插入或更新工作记录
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

	stmtSelect, err := tx.Prepare(`
		SELECT id, category, source_os, rel_base_video_path,
		       win_dir_path, win_base_video_path, linux_dir_path, linux_base_video_path
		FROM work_sessions
		WHERE rel_dir_path = ?`)
	if err != nil {
		return res, err
	}
	defer stmtSelect.Close()

	stmtInsert, err := tx.Prepare(`
		INSERT INTO work_sessions (
			rel_dir_path, rel_base_video_path, work_date, raw_task_name, scene_name,
			category, session_name, person_name, height_cm, seq_no, has_orbbec,
			duration_sec, total_size_bytes, video_size_bytes, base_video_size_bytes,
			file_count, video_count, source_os, win_dir_path, win_base_video_path,
			linux_dir_path, linux_base_video_path, scanned_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return res, err
	}
	defer stmtInsert.Close()

	stmtUpdate, err := tx.Prepare(`
		UPDATE work_sessions SET
			rel_base_video_path = ?, work_date = ?, raw_task_name = ?, scene_name = ?,
			category = ?, session_name = ?, person_name = ?, height_cm = ?, seq_no = ?,
			has_orbbec = ?, duration_sec = ?, total_size_bytes = ?, video_size_bytes = ?,
			base_video_size_bytes = ?, file_count = ?, video_count = ?, source_os = ?,
			win_dir_path = ?, win_base_video_path = ?, linux_dir_path = ?, linux_base_video_path = ?,
			updated_at = ?
		WHERE id = ?`)
	if err != nil {
		return res, err
	}
	defer stmtUpdate.Close()

	now := time.Now().Format(time.RFC3339)
	for _, rec := range records {
		fillRecordPlatformPaths(&rec)
		if rec.ScannedAt == "" {
			rec.ScannedAt = now
		}
		rec.UpdatedAt = now

		hasOrbbecInt := 0
		if rec.HasOrbbec {
			hasOrbbecInt = 1
		}

		var existingID int64
		var existingCategory, existingSourceOS, existingRelBase string
		var existingWinDir, existingWinBase, existingLinuxDir, existingLinuxBase string
		scanErr := stmtSelect.QueryRow(rec.RelDirPath).Scan(
			&existingID, &existingCategory, &existingSourceOS, &existingRelBase,
			&existingWinDir, &existingWinBase, &existingLinuxDir, &existingLinuxBase,
		)
		if errors.Is(scanErr, sql.ErrNoRows) {
			if _, err = stmtInsert.Exec(
				rec.RelDirPath, rec.RelBaseVideoPath, rec.WorkDate, rec.RawTaskName, rec.SceneName,
				rec.Category, rec.SessionName, rec.PersonName, rec.HeightCm, rec.SeqNo, hasOrbbecInt,
				rec.DurationSec, rec.TotalSizeBytes, rec.VideoSizeBytes, rec.BaseVideoSizeBytes,
				rec.FileCount, rec.VideoCount, rec.SourceOS, rec.WinDirPath, rec.WinBaseVideoPath,
				rec.LinuxDirPath, rec.LinuxBaseVideoPath, rec.ScannedAt, rec.UpdatedAt,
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

		finalCategory := firstNonEmpty(strings.TrimSpace(rec.Category), existingCategory)
		finalSourceOS := mergeSourceOS(existingSourceOS, rec.SourceOS)
		finalRelBase := firstNonEmpty(rec.RelBaseVideoPath, existingRelBase)
		finalWinDir := firstNonEmpty(rec.WinDirPath, existingWinDir)
		finalWinBase := firstNonEmpty(rec.WinBaseVideoPath, existingWinBase)
		finalLinuxDir := firstNonEmpty(rec.LinuxDirPath, existingLinuxDir)
		finalLinuxBase := firstNonEmpty(rec.LinuxBaseVideoPath, existingLinuxBase)

		if _, err = stmtUpdate.Exec(
			finalRelBase, rec.WorkDate, rec.RawTaskName, rec.SceneName,
			finalCategory, rec.SessionName, rec.PersonName, rec.HeightCm, rec.SeqNo,
			hasOrbbecInt, rec.DurationSec, rec.TotalSizeBytes, rec.VideoSizeBytes,
			rec.BaseVideoSizeBytes, rec.FileCount, rec.VideoCount, finalSourceOS,
			finalWinDir, finalWinBase, finalLinuxDir, finalLinuxBase,
			rec.UpdatedAt, existingID,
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

// MergeSessionEnvPath 为已存在的工作记录补充指定系统环境的目录与基准视频路径，并更新来源环境标记
func (s *Store) MergeSessionEnvPath(sessionID int64, scanOS, dirPath, baseVideoPath string) error {
	var existingSourceOS, winDir, winBase, linuxDir, linuxBase string
	err := s.db.QueryRow(`
		SELECT source_os, win_dir_path, win_base_video_path, linux_dir_path, linux_base_video_path
		FROM work_sessions WHERE id = ?`, sessionID,
	).Scan(&existingSourceOS, &winDir, &winBase, &linuxDir, &linuxBase)
	if err != nil {
		return fmt.Errorf("查询目标工作记录失败: %w", err)
	}

	normOS := normalizeSessionSourceOS(scanOS)
	if normOS == "windows" {
		winDir = firstNonEmpty(dirPath, winDir)
		winBase = firstNonEmpty(baseVideoPath, winBase)
	} else {
		linuxDir = firstNonEmpty(dirPath, linuxDir)
		linuxBase = firstNonEmpty(baseVideoPath, linuxBase)
	}

	finalSourceOS := mergeSourceOS(existingSourceOS, normOS)
	now := time.Now().Format(time.RFC3339)

	_, err = s.db.Exec(`
		UPDATE work_sessions SET
			source_os = ?, win_dir_path = ?, win_base_video_path = ?,
			linux_dir_path = ?, linux_base_video_path = ?, updated_at = ?
		WHERE id = ?`,
		finalSourceOS, winDir, winBase, linuxDir, linuxBase, now, sessionID,
	)
	return err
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
		clauses = append(clauses, "(person_name LIKE ? OR raw_task_name LIKE ? OR scene_name LIKE ? OR session_name LIKE ? OR rel_dir_path LIKE ?)")
		args = append(args, like, like, like, like, like)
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

// resolveSortOrder 白名单校验排序字段与方向，防止 SQL 注入（默认按最新入库优先）
func resolveSortOrder(sortBy, sortOrder string) string {
	col := "scanned_at"
	switch sortBy {
	case "scanned_at":
		col = "scanned_at"
	case "id":
		col = "id"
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
		SELECT id, rel_dir_path, rel_base_video_path, work_date, raw_task_name, scene_name,
		       category, session_name, person_name, height_cm, seq_no, has_orbbec,
		       duration_sec, total_size_bytes, video_size_bytes, base_video_size_bytes,
		       file_count, video_count, source_os, win_dir_path, win_base_video_path,
		       linux_dir_path, linux_base_video_path, scanned_at, updated_at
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
			&item.ID, &item.RelDirPath, &item.RelBaseVideoPath, &item.WorkDate, &item.RawTaskName, &item.SceneName,
			&item.Category, &item.SessionName, &item.PersonName, &item.HeightCm, &item.SeqNo, &hasOrbbecInt,
			&item.DurationSec, &item.TotalSizeBytes, &item.VideoSizeBytes, &item.BaseVideoSizeBytes,
			&item.FileCount, &item.VideoCount, &item.SourceOS, &item.WinDirPath, &item.WinBaseVideoPath,
			&item.LinuxDirPath, &item.LinuxBaseVideoPath, &item.ScannedAt, &item.UpdatedAt,
		); err != nil {
			return resp, err
		}
		item.HasOrbbec = hasOrbbecInt == 1
		resolveDisplayPaths(&item)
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
func (s *Store) CreateScanLog(scanOS, scanPath, category string, forceUpdate bool, startedAt string) (int64, error) {
	forceInt := 0
	if forceUpdate {
		forceInt = 1
	}
	res, err := s.db.Exec(`
		INSERT INTO scan_logs (scan_os, scan_path, category, force_update, status, started_at)
		VALUES (?, ?, ?, ?, 'running', ?)`,
		NormalizeOS(scanOS), scanPath, category, forceInt, startedAt,
	)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// FinishScanLog 在扫描结束或取消时回写扫描结果统计、异常详情与重复记录明细
func (s *Store) FinishScanLog(logItem model.ScanLog) error {
	if strings.TrimSpace(logItem.ErrorDetails) == "" {
		logItem.ErrorDetails = "[]"
	}
	if strings.TrimSpace(logItem.DuplicateDetails) == "" {
		logItem.DuplicateDetails = "[]"
	}
	_, err := s.db.Exec(`
		UPDATE scan_logs SET
			status = ?, total_found = ?, added_count = ?, skipped_count = ?,
			duplicate_count = ?, updated_count = ?, failed_count = ?,
			error_details = ?, duplicate_details = ?, finished_at = ?
		WHERE id = ?`,
		logItem.Status, logItem.TotalFound, logItem.AddedCount, logItem.SkippedCount,
		logItem.DuplicateCount, logItem.UpdatedCount, logItem.FailedCount,
		logItem.ErrorDetails, logItem.DuplicateDetails, logItem.FinishedAt, logItem.ID,
	)
	return err
}

// GetScanLog 根据扫描ID查询单条扫描日志详情
func (s *Store) GetScanLog(scanID int64) (model.ScanLog, error) {
	var item model.ScanLog
	var forceInt int
	err := s.db.QueryRow(`
		SELECT id, scan_os, scan_path, category, force_update, status,
		       total_found, added_count, skipped_count, duplicate_count, updated_count, failed_count,
		       error_details, duplicate_details, started_at, finished_at
		FROM scan_logs WHERE id = ?`, scanID,
	).Scan(
		&item.ID, &item.ScanOS, &item.ScanPath, &item.Category, &forceInt, &item.Status,
		&item.TotalFound, &item.AddedCount, &item.SkippedCount, &item.DuplicateCount, &item.UpdatedCount, &item.FailedCount,
		&item.ErrorDetails, &item.DuplicateDetails, &item.StartedAt, &item.FinishedAt,
	)
	if err != nil {
		return item, err
	}
	item.ForceUpdate = forceInt == 1
	return item, nil
}

// UpdateScanLogDuplicates 更新指定扫描日志中的重复记录处理状态 JSON
func (s *Store) UpdateScanLogDuplicates(scanID int64, duplicateDetailsJSON string) error {
	_, err := s.db.Exec(`UPDATE scan_logs SET duplicate_details = ? WHERE id = ?`, duplicateDetailsJSON, scanID)
	return err
}

// ListScanLogs 查询最近的扫描历史记录
func (s *Store) ListScanLogs(limit int) ([]model.ScanLog, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.db.Query(`
		SELECT id, scan_os, scan_path, category, force_update, status,
		       total_found, added_count, skipped_count, duplicate_count, updated_count, failed_count,
		       error_details, duplicate_details, started_at, finished_at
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
			&item.ID, &item.ScanOS, &item.ScanPath, &item.Category, &forceInt, &item.Status,
			&item.TotalFound, &item.AddedCount, &item.SkippedCount, &item.DuplicateCount, &item.UpdatedCount, &item.FailedCount,
			&item.ErrorDetails, &item.DuplicateDetails, &item.StartedAt, &item.FinishedAt,
		); err != nil {
			return nil, err
		}
		item.ForceUpdate = forceInt == 1
		logs = append(logs, item)
	}
	return logs, rows.Err()
}

// GetEnvSettings 读取按操作系统区分的全部 ffprobe 环境配置（固定返回 windows/linux/darwin 三项）
func (s *Store) GetEnvSettings() ([]model.EnvSetting, error) {
	rows, err := s.db.Query(`SELECT os_type, ffprobe_path, updated_at FROM env_settings`)
	if err != nil {
		return nil, fmt.Errorf("查询环境配置失败: %w", err)
	}
	defer rows.Close()

	saved := make([]model.EnvSetting, 0, 3)
	for rows.Next() {
		var item model.EnvSetting
		if err := rows.Scan(&item.OSType, &item.FFprobePath, &item.UpdatedAt); err != nil {
			return nil, err
		}
		saved = append(saved, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	result := make([]model.EnvSetting, 0, len(supportedEnvOSOrder))
	for _, osKey := range supportedEnvOSOrder {
		matched := model.EnvSetting{OSType: osKey}
		for _, item := range saved {
			if strings.EqualFold(item.OSType, osKey) {
				matched = item
				matched.OSType = osKey
				break
			}
		}
		result = append(result, matched)
	}
	return result, nil
}

// SaveEnvSettings 批量保存各操作系统环境的 ffprobe 路径配置
func (s *Store) SaveEnvSettings(items []model.EnvSetting) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()

	stmt, err := tx.Prepare(`
		INSERT INTO env_settings (os_type, ffprobe_path, updated_at)
		VALUES (?, ?, ?)
		ON CONFLICT(os_type) DO UPDATE SET
			ffprobe_path = excluded.ffprobe_path,
			updated_at = excluded.updated_at`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	now := time.Now().Format(time.RFC3339)
	for _, item := range items {
		osKey := strings.ToLower(strings.TrimSpace(item.OSType))
		if osKey != "windows" && osKey != "linux" && osKey != "darwin" {
			return fmt.Errorf("不支持的系统环境类型: %q", item.OSType)
		}
		if _, err = stmt.Exec(osKey, strings.TrimSpace(item.FFprobePath), now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// GetFFprobePath 读取指定操作系统环境已配置的 ffprobe 路径，未配置时返回空字符串
func (s *Store) GetFFprobePath(osType string) (string, error) {
	osKey := NormalizeOS(osType)
	var path string
	err := s.db.QueryRow(`SELECT ffprobe_path FROM env_settings WHERE os_type = ?`, osKey).Scan(&path)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(path), nil
}
