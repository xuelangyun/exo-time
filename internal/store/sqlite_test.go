package store

import (
	"path/filepath"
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
		BaseVideoPath:      `E:\test\ego\ego_left_0001.mp4`,
		DirPath:            `E:\test`,
	}

	// 1. 首次插入
	act, err := st.UpsertSession(rec1, false)
	if err != nil || act != "added" {
		t.Fatalf("首次插入失败: act=%s err=%v", act, err)
	}

	// 2. 相同业务键（换路径拷贝）不强制更新 -> 跳过
	recCopy := rec1
	recCopy.DirPath = `D:\backup\test`
	act, err = st.UpsertSession(recCopy, false)
	if err != nil || act != "skipped" {
		t.Fatalf("期望跳过重复记录: act=%s err=%v", act, err)
	}

	// 3. 强制更新且未指定分类时保留原分类“家居”
	recUpdate := rec1
	recUpdate.Category = ""
	recUpdate.DurationSec = 240.0
	act, err = st.UpsertSession(recUpdate, true)
	if err != nil || act != "updated" {
		t.Fatalf("强制更新失败: act=%s err=%v", act, err)
	}

	// 4. 插入一条无奥比记录
	rec2 := model.SessionRecord{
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
		BaseVideoPath:      `C:\test\ego_cam1.MP4`,
		DirPath:            `C:\test`,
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

	// 6. 验证分类被保留且可批量修改、删除
	list, err := st.QuerySessions(model.SessionFilter{DeviceType: "orbbec"})
	if err != nil || len(list.Items) != 1 || list.Items[0].Category != "家居" {
		t.Fatalf("查询或分类保留异常: %+v err=%v", list, err)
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

func TestStoreLoadKeysAndBatchUpsert(t *testing.T) {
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
	}
	r1 := base
	r1.SessionName = "yangqingsen-176-9"
	r1.PersonName = "yangqingsen"
	r2 := base
	r2.SessionName = "yangqingsen-176-10"
	r2.PersonName = "yangqingsen"

	res1, err := st.BatchUpsertSessions([]model.SessionRecord{r1, r2}, false)
	if err != nil {
		t.Fatalf("首次批量插入失败: %v", err)
	}
	if res1.Added != 2 || res1.Skipped != 0 || res1.Updated != 0 {
		t.Fatalf("首次批量计数异常: %+v", res1)
	}

	keys, err := st.LoadExistingKeys()
	if err != nil || len(keys) != 2 {
		t.Fatalf("加载唯一键失败: keys=%+v err=%v", keys, err)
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
