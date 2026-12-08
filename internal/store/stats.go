package store

import (
	"fmt"

	"video-stats/internal/model"
)

// GetDashboardStats 按筛选条件聚合看板所需的全部统计维度
func (s *Store) GetDashboardStats(filter model.StatsFilter) (model.DashboardResponse, error) {
	resp := model.DashboardResponse{
		ByScene:    make([]model.SceneStatItem, 0),
		ByCategory: make([]model.SceneStatItem, 0),
		ByRawTask:  make([]model.SceneStatItem, 0),
		ByDate:     make([]model.DateStatItem, 0),
		ByDevice:   make([]model.DeviceStatItem, 0),
		ByPerson:   make([]model.PersonStatItem, 0),
		AllScenes:  make([]string, 0),
		Categories: make([]string, 0),
	}

	whereSQL, args := buildSessionWhereClause(
		filter.DeviceType,
		"",
		filter.Category,
		filter.DateFrom,
		filter.DateTo,
		"",
	)

	// 1. 顶部总览 KPI 指标
	overviewSQL := fmt.Sprintf(`
		SELECT
			COUNT(*),
			COALESCE(SUM(duration_sec), 0),
			COALESCE(SUM(total_size_bytes), 0),
			COALESCE(SUM(video_size_bytes), 0),
			COUNT(DISTINCT scene_name),
			COALESCE(SUM(CASE WHEN has_orbbec = 1 THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN has_orbbec = 1 THEN duration_sec ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN has_orbbec = 1 THEN total_size_bytes ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN has_orbbec = 0 THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN has_orbbec = 0 THEN duration_sec ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN has_orbbec = 0 THEN total_size_bytes ELSE 0 END), 0)
		FROM work_sessions %s`, whereSQL)
	if err := s.db.QueryRow(overviewSQL, args...).Scan(
		&resp.Overview.TotalSessions,
		&resp.Overview.TotalDurationSec,
		&resp.Overview.TotalSizeBytes,
		&resp.Overview.TotalVideoSizeBytes,
		&resp.Overview.SceneCount,
		&resp.Overview.OrbbecCount,
		&resp.Overview.OrbbecDuration,
		&resp.Overview.OrbbecSizeBytes,
		&resp.Overview.NonOrbbecCount,
		&resp.Overview.NonOrbbecDuration,
		&resp.Overview.NonOrbbecSizeBytes,
	); err != nil {
		return resp, fmt.Errorf("查询总览统计失败: %w", err)
	}

	// 2. 按归一化场景汇总
	byScene, err := s.queryGroupedStats(fmt.Sprintf(`
		SELECT
			scene_name,
			COALESCE(MAX(NULLIF(category, '')), ''),
			COUNT(*),
			COALESCE(SUM(CASE WHEN has_orbbec = 1 THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN has_orbbec = 0 THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(duration_sec), 0),
			COALESCE(SUM(total_size_bytes), 0),
			COALESCE(SUM(video_size_bytes), 0)
		FROM work_sessions %s
		GROUP BY scene_name
		ORDER BY SUM(duration_sec) DESC, COUNT(*) DESC`, whereSQL), args)
	if err != nil {
		return resp, err
	}
	resp.ByScene = byScene

	// 3. 按场景分类汇总
	byCategory, err := s.queryGroupedStats(fmt.Sprintf(`
		SELECT
			CASE WHEN category = '' THEN '未分类' ELSE category END AS cat_label,
			category,
			COUNT(*),
			COALESCE(SUM(CASE WHEN has_orbbec = 1 THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN has_orbbec = 0 THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(duration_sec), 0),
			COALESCE(SUM(total_size_bytes), 0),
			COALESCE(SUM(video_size_bytes), 0)
		FROM work_sessions %s
		GROUP BY cat_label
		ORDER BY SUM(duration_sec) DESC, COUNT(*) DESC`, whereSQL), args)
	if err != nil {
		return resp, err
	}
	resp.ByCategory = byCategory

	// 4. 按原始任务名汇总
	byRawTask, err := s.queryGroupedStats(fmt.Sprintf(`
		SELECT
			raw_task_name,
			COALESCE(MAX(NULLIF(category, '')), ''),
			COUNT(*),
			COALESCE(SUM(CASE WHEN has_orbbec = 1 THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN has_orbbec = 0 THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(duration_sec), 0),
			COALESCE(SUM(total_size_bytes), 0),
			COALESCE(SUM(video_size_bytes), 0)
		FROM work_sessions %s
		GROUP BY raw_task_name
		ORDER BY SUM(duration_sec) DESC, COUNT(*) DESC`, whereSQL), args)
	if err != nil {
		return resp, err
	}
	resp.ByRawTask = byRawTask

	// 5. 按日期趋势汇总
	dateSQL := fmt.Sprintf(`
		SELECT
			work_date,
			COUNT(*),
			COALESCE(SUM(CASE WHEN has_orbbec = 1 THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN has_orbbec = 0 THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(duration_sec), 0),
			COALESCE(SUM(total_size_bytes), 0)
		FROM work_sessions %s
		GROUP BY work_date
		ORDER BY work_date ASC`, whereSQL)
	dateRows, err := s.db.Query(dateSQL, args...)
	if err != nil {
		return resp, fmt.Errorf("查询日期统计失败: %w", err)
	}
	defer dateRows.Close()
	for dateRows.Next() {
		var item model.DateStatItem
		if err := dateRows.Scan(
			&item.WorkDate, &item.SessionCount, &item.OrbbecCount,
			&item.NonOrbbecCount, &item.TotalDurationSec, &item.TotalSizeBytes,
		); err != nil {
			return resp, err
		}
		resp.ByDate = append(resp.ByDate, item)
	}
	if err := dateRows.Err(); err != nil {
		return resp, err
	}

	// 6. 按设备类型对比
	deviceSQL := fmt.Sprintf(`
		SELECT
			has_orbbec,
			COUNT(*),
			COALESCE(SUM(duration_sec), 0),
			COALESCE(SUM(total_size_bytes), 0),
			COALESCE(SUM(video_size_bytes), 0)
		FROM work_sessions %s
		GROUP BY has_orbbec
		ORDER BY has_orbbec DESC`, whereSQL)
	devRows, err := s.db.Query(deviceSQL, args...)
	if err != nil {
		return resp, fmt.Errorf("查询设备对比统计失败: %w", err)
	}
	defer devRows.Close()
	for devRows.Next() {
		var item model.DeviceStatItem
		var hasOrbbecInt int
		if err := devRows.Scan(
			&hasOrbbecInt, &item.SessionCount, &item.TotalDurationSec,
			&item.TotalSizeBytes, &item.TotalVideoSizeBytes,
		); err != nil {
			return resp, err
		}
		item.HasOrbbec = hasOrbbecInt == 1
		if item.HasOrbbec {
			item.Label = "有奥比设备"
		} else {
			item.Label = "无奥比设备"
		}
		resp.ByDevice = append(resp.ByDevice, item)
	}
	if err := devRows.Err(); err != nil {
		return resp, err
	}

	// 7. 按采集人员汇总
	personSQL := fmt.Sprintf(`
		SELECT
			person_name,
			MAX(height_cm),
			COUNT(*),
			COALESCE(SUM(duration_sec), 0),
			COALESCE(SUM(total_size_bytes), 0)
		FROM work_sessions %s
		GROUP BY person_name
		ORDER BY SUM(duration_sec) DESC, COUNT(*) DESC`, whereSQL)
	personRows, err := s.db.Query(personSQL, args...)
	if err != nil {
		return resp, fmt.Errorf("查询人员统计失败: %w", err)
	}
	defer personRows.Close()
	for personRows.Next() {
		var item model.PersonStatItem
		if err := personRows.Scan(
			&item.PersonName, &item.HeightCm, &item.SessionCount,
			&item.TotalDurationSec, &item.TotalSizeBytes,
		); err != nil {
			return resp, err
		}
		resp.ByPerson = append(resp.ByPerson, item)
	}
	if err := personRows.Err(); err != nil {
		return resp, err
	}

	// 8. 全部去重场景和分类（全库维度，用于筛选下拉选项）
	if scenes, err := s.queryDistinctStrings(`SELECT DISTINCT scene_name FROM work_sessions WHERE scene_name != '' ORDER BY scene_name ASC`); err == nil {
		resp.AllScenes = scenes
	}
	if cats, err := s.queryDistinctStrings(`SELECT DISTINCT category FROM work_sessions WHERE category != '' ORDER BY category ASC`); err == nil {
		resp.Categories = cats
	}

	return resp, nil
}

// queryGroupedStats 执行通用的分组聚合查询
func (s *Store) queryGroupedStats(querySQL string, args []any) ([]model.SceneStatItem, error) {
	rows, err := s.db.Query(querySQL, args...)
	if err != nil {
		return nil, fmt.Errorf("查询分组统计失败: %w", err)
	}
	defer rows.Close()

	items := make([]model.SceneStatItem, 0)
	for rows.Next() {
		var item model.SceneStatItem
		if err := rows.Scan(
			&item.Name, &item.Category, &item.SessionCount,
			&item.OrbbecCount, &item.NonOrbbecCount,
			&item.TotalDurationSec, &item.TotalSizeBytes, &item.TotalVideoSizeBytes,
		); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

// queryDistinctStrings 查询单列去重字符串列表
func (s *Store) queryDistinctStrings(querySQL string) ([]string, error) {
	rows, err := s.db.Query(querySQL)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items := make([]string, 0)
	for rows.Next() {
		var val string
		if err := rows.Scan(&val); err != nil {
			return nil, err
		}
		items = append(items, val)
	}
	return items, rows.Err()
}
