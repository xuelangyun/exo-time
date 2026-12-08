package store

import (
	"path/filepath"
	"strings"
	"testing"

	"video-stats/internal/model"
)

func TestStoreDedupForceUpdateAndStats(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "test.db")
	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("打开测试数据库失败: %v", err)
	}
	defer st.Close()

	rec1 := model.SessionRecord{
		RelDirPath:         "20261113/无锡市-T45T46-未开封和已开封零食整理归纳-奥比-gopro02/fanwenpeng-173-1",
		RelBaseVideoPath:   "ego/ego_left_0001.mp4",
		WorkDate:           "20261113",
		RawTaskName:        "无锡市-T45T46-未开封和已开封零食整理归纳-奥比-gopro02",
		SceneName:          "未开封和已开封零食整理归纳",
		Category:           "家居",
		SessionName:        "fanwenpeng-173-1",
		PersonName:         "fanwenpeng",
		HeightCm:           173,
		SeqNo:              1,
		HasOrbbec:          true,
		DurationSec:        232.9,
		TotalSizeBytes:     3500000000,
		VideoSizeBytes:     3400000000,
		BaseVideoSizeBytes: 245240483,
		FileCount:          14,
		VideoCount:         6,
		SourceOS:           "windows",
		WinBaseVideoPath:   `E:\test\ego\ego_left_0001.mp4`,
		WinDirPath:         `E:\test`,
	}

	// 1. 首次插入
	act, err := st.UpsertSession(rec1, false)
	if err != nil || act != "added" {
		t.Fatalf("首次插入失败: act=%s err=%v", act, err)
	}

	// 2. 相同相对路径（换目录/跨系统拷贝）不强制更新 -> 跳过
	recCopy := rec1
	recCopy.SourceOS = "linux"
	recCopy.WinDirPath = ""
	recCopy.WinBaseVideoPath = ""
	recCopy.LinuxDirPath = "/mnt/nas/20261113/task/fanwenpeng-173-1"
	recCopy.LinuxBaseVideoPath = "/mnt/nas/20261113/task/fanwenpeng-173-1/ego/ego_left_0001.mp4"
	act, err = st.UpsertSession(recCopy, false)
	if err != nil || act != "skipped" {
		t.Fatalf("期望跳过重复记录: act=%s err=%v", act, err)
	}

	// 3. 强制更新且未指定分类时保留原分类“家居”，同时保留原有 Windows 路径并合并为 both
	recUpdate := recCopy
	recUpdate.Category = ""
	recUpdate.DurationSec = 240.0
	act, err = st.UpsertSession(recUpdate, true)
	if err != nil || act != "updated" {
		t.Fatalf("强制更新失败: act=%s err=%v", act, err)
	}

	// 4. 插入一条无奥比记录
	rec2 := model.SessionRecord{
		RelDirPath:         "20260827/装配零件分拣-天奇新动力/wangyuzhe-173-1",
		RelBaseVideoPath:   "ego_cam1.MP4",
		WorkDate:           "20260827",
		RawTaskName:        "装配零件分拣-天奇新动力",
		SceneName:          "装配零件分拣-天奇新动力",
		Category:           "工业",
		SessionName:        "wangyuzhe-173-1",
		PersonName:         "wangyuzhe",
		HeightCm:           173,
		SeqNo:              1,
		HasOrbbec:          false,
		DurationSec:        1240.87,
		TotalSizeBytes:     10882988139,
		VideoSizeBytes:     10882988139,
		BaseVideoSizeBytes: 1117981176,
		FileCount:          4,
		VideoCount:         4,
		SourceOS:           "windows",
		WinBaseVideoPath:   `C:\test\ego_cam1.MP4`,
		WinDirPath:         `C:\test`,
	}
	if _, err := st.UpsertSession(rec2, false); err != nil {
		t.Fatalf("插入无奥比记录失败: %v", err)
	}

	// 5. 验证看板聚合统计
	dash, err := st.GetDashboardStats(model.StatsFilter{DeviceType: "all"})
	if err != nil {
		t.Fatalf("统计查询失败: %v", err)
	}
	if dash.Overview.TotalSessions != 2 || dash.Overview.OrbbecCount != 1 || dash.Overview.NonOrbbecCount != 1 {
		t.Fatalf("总览计数异常: %+v", dash.Overview)
	}

	// 6. 验证分类被保留、双端路径共存且可批量修改、删除
	list, err := st.QuerySessions(model.SessionFilter{DeviceType: "orbbec"})
	if err != nil || len(list.Items) != 1 || list.Items[0].Category != "家居" {
		t.Fatalf("查询或分类保留异常: %+v err=%v", list, err)
	}
	if list.Items[0].SourceOS != "both" || list.Items[0].WinDirPath != `E:\test` || list.Items[0].LinuxDirPath == "" {
		t.Fatalf("双端路径合并异常: %+v", list.Items[0])
	}

	affected, err := st.BatchUpdateCategory(model.BatchCategoryRequest{IDs: []int64{list.Items[0].ID}, Category: "居家整理"})
	if err != nil || affected != 1 {
		t.Fatalf("批量修改分类失败: affected=%d err=%v", affected, err)
	}

	deleted, err := st.BatchDeleteSessions(model.BatchDeleteRequest{IDs: []int64{list.Items[0].ID}})
	if err != nil || deleted != 1 {
		t.Fatalf("批量删除失败: deleted=%d err=%v", deleted, err)
	}
}

func TestStoreLoadSessionsAndBatchUpsert(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "batch.db")
	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("打开测试数据库失败: %v", err)
	}
	defer st.Close()

	base := model.SessionRecord{
		WorkDate:    "20260826",
		RawTaskName: "装配螺丝分拣-天奇新动力无锡新吴区",
		SceneName:   "装配螺丝分拣-天奇新动力无锡新吴区",
		Category:    "工业",
		HasOrbbec:   false,
		DurationSec: 600,
		SourceOS:    "linux",
	}
	r1 := base
	r1.SessionName = "yangqingsen-176-9"
	r1.PersonName = "yangqingsen"
	r1.RelDirPath = "20260826/装配螺丝分拣-天奇新动力无锡新吴区/yangqingsen-176-9"
	r2 := base
	r2.SessionName = "yangqingsen-176-10"
	r2.PersonName = "yangqingsen"
	r2.RelDirPath = "20260826/装配螺丝分拣-天奇新动力无锡新吴区/yangqingsen-176-10"

	res1, err := st.BatchUpsertSessions([]model.SessionRecord{r1, r2}, false)
	if err != nil {
		t.Fatalf("首次批量插入失败: %v", err)
	}
	if res1.Added != 2 || res1.Skipped != 0 || res1.Updated != 0 {
		t.Fatalf("首次批量计数异常: %+v", res1)
	}

	briefs, err := st.LoadExistingSessions()
	if err != nil || len(briefs) != 2 {
		t.Fatalf("加载已有记录摘要失败: briefs=%+v err=%v", briefs, err)
	}

	// 非强制更新再次批量写入：全部跳过
	res2, err := st.BatchUpsertSessions([]model.SessionRecord{r1, r2}, false)
	if err != nil || res2.Skipped != 2 || res2.Added != 0 {
		t.Fatalf("重复批量跳过异常: %+v err=%v", res2, err)
	}

	// 强制更新且 r1.Category 为空时保留原分类“工业”
	r1.Category = ""
	r1.DurationSec = 720
	res3, err := st.BatchUpsertSessions([]model.SessionRecord{r1}, true)
	if err != nil || res3.Updated != 1 {
		t.Fatalf("批量强制更新异常: %+v err=%v", res3, err)
	}

	list, err := st.QuerySessions(model.SessionFilter{DeviceType: "non_orbbec"})
	if err != nil || len(list.Items) != 2 {
		t.Fatalf("查询批量写入记录失败: %+v err=%v", list, err)
	}
	for _, it := range list.Items {
		if it.Category != "工业" {
			t.Fatalf("期望保留分类为工业，实际: %q", it.Category)
		}
	}
}

func TestStoreCommentsEnvSettingsAndCrossPlatformMerge(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "cross.db")
	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("打开测试数据库失败: %v", err)
	}
	defer st.Close()

	// 1. 验证日志模式为 DELETE（单文件跨系统拷贝安全）
	var journalMode string
	if err := st.db.QueryRow(`PRAGMA journal_mode;`).Scan(&journalMode); err != nil {
		t.Fatalf("查询 journal_mode 失败: %v", err)
	}
	if !strings.EqualFold(journalMode, "delete") {
		t.Fatalf("期望 journal_mode=delete，实际=%q", journalMode)
	}

	// 2. 验证 sqlite_master 建表语句包含中文注释且 table_column_comments 表完整
	for _, tbl := range []string{"work_sessions", "scan_logs", "env_settings", "table_column_comments"} {
		var ddl string
		if err := st.db.QueryRow(`SELECT sql FROM sqlite_master WHERE type='table' AND name=?`, tbl).Scan(&ddl); err != nil {
			t.Fatalf("查询表 %s DDL 失败: %v", tbl, err)
		}
		if !strings.Contains(ddl, "-- ") {
			t.Fatalf("表 %s 的 DDL 缺少中文注释: %s", tbl, ddl)
		}

		var cnt int
		if err := st.db.QueryRow(`SELECT COUNT(*) FROM table_column_comments WHERE table_name = ?`, tbl).Scan(&cnt); err != nil || cnt == 0 {
			t.Fatalf("表 %s 在 table_column_comments 中无字段注释记录: cnt=%d err=%v", tbl, cnt, err)
		}
	}

	// 3. 验证环境配置按 windows / linux / darwin 区分保存和读取
	err = st.SaveEnvSettings([]model.EnvSetting{
		{OSType: "windows", FFprobePath: `D:\tools\ffprobe.exe`},
		{OSType: "linux", FFprobePath: `/usr/local/bin/ffprobe`},
		{OSType: "darwin", FFprobePath: `/opt/homebrew/bin/ffprobe`},
	})
	if err != nil {
		t.Fatalf("保存环境配置失败: %v", err)
	}
	if p, err := st.GetFFprobePath("windows"); err != nil || p != `D:\tools\ffprobe.exe` {
		t.Fatalf("读取 windows ffprobe 路径异常: p=%q err=%v", p, err)
	}
	if p, err := st.GetFFprobePath("linux"); err != nil || p != `/usr/local/bin/ffprobe` {
		t.Fatalf("读取 linux ffprobe 路径异常: p=%q err=%v", p, err)
	}
	settings, err := st.GetEnvSettings()
	if err != nil || len(settings) != 3 {
		t.Fatalf("获取全部环境配置异常: settings=%+v err=%v", settings, err)
	}

	// 4. 验证 Win 写入 -> Linux 补充路径合并
	rec := model.SessionRecord{
		RelDirPath:       "20261201/测试任务/tester-175-1",
		RelBaseVideoPath: "ego_cam1.MP4",
		WorkDate:         "20261201",
		RawTaskName:      "测试任务",
		SceneName:        "测试任务",
		SessionName:      "tester-175-1",
		HasOrbbec:        false,
		DurationSec:      100,
		SourceOS:         "windows",
		WinDirPath:       `E:\data\20261201\测试任务\tester-175-1`,
		WinBaseVideoPath: `E:\data\20261201\测试任务\tester-175-1\ego_cam1.MP4`,
	}
	if _, err := st.UpsertSession(rec, false); err != nil {
		t.Fatalf("写入测试记录失败: %v", err)
	}
	briefs, _ := st.LoadExistingSessions()
	if len(briefs) != 1 {
		t.Fatalf("期望 1 条记录，实际 %d", len(briefs))
	}
	if err := st.MergeSessionEnvPath(
		briefs[0].ID,
		"linux",
		"/data/20261201/测试任务/tester-175-1",
		"/data/20261201/测试任务/tester-175-1/ego_cam1.MP4",
	); err != nil {
		t.Fatalf("补充 Linux 路径失败: %v", err)
	}
	listed, err := st.QuerySessions(model.SessionFilter{})
	if err != nil || len(listed.Items) != 1 {
		t.Fatalf("查询合并后记录失败: %v", err)
	}
	got := listed.Items[0]
	if got.SourceOS != "both" || got.WinDirPath == "" || got.LinuxDirPath == "" {
		t.Fatalf("期望合并后为双端路径，实际: %+v", got)
	}
}

func TestQuerySessionsDefaultOrderByLatestIngest(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "order.db")
	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("打开测试数据库失败: %v", err)
	}
	defer st.Close()

	// 先写入日期较新的记录，再写入日期较旧但刚入库的记录
	first := model.SessionRecord{
		RelDirPath:  "20261202/任务A/user-170-1",
		WorkDate:    "20261202",
		RawTaskName: "任务A",
		SceneName:   "任务A",
		SessionName: "user-170-1",
		DurationSec: 60,
		SourceOS:    "linux",
		ScannedAt:   "2026-12-08T10:00:00Z",
	}
	second := model.SessionRecord{
		RelDirPath:  "20260801/任务B/user-170-2",
		WorkDate:    "20260801",
		RawTaskName: "任务B",
		SceneName:   "任务B",
		SessionName: "user-170-2",
		DurationSec: 60,
		SourceOS:    "linux",
		ScannedAt:   "2026-12-08T10:05:00Z",
	}

	if _, err := st.UpsertSession(first, false); err != nil {
		t.Fatalf("写入第一条记录失败: %v", err)
	}
	if _, err := st.UpsertSession(second, false); err != nil {
		t.Fatalf("写入第二条记录失败: %v", err)
	}

	listed, err := st.QuerySessions(model.SessionFilter{})
	if err != nil || len(listed.Items) != 2 {
		t.Fatalf("查询默认排序失败: items=%+v err=%v", listed.Items, err)
	}
	if listed.Items[0].WorkDate != "20260801" {
		t.Fatalf("期望刚入库的 20260801 排在第一位，实际=%q", listed.Items[0].WorkDate)
	}
}
