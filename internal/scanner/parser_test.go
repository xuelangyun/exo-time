package scanner

import (
	"os"
	"path/filepath"
	"testing"
)

func TestNormalizeSceneName(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{
			raw:  "无锡市-T45T46-未开封和已开封零食整理归纳-奥比-gopro02",
			want: "未开封和已开封零食整理归纳",
		},
		{
			raw:  "无锡市-T03T04T10放置桌布和摆放杯具并倒茶叶-奥比-gopro04",
			want: "放置桌布和摆放杯具并倒茶叶",
		},
		{
			raw:  "无锡市-T03T10将咖啡豆分到不同的杯中-奥比-gopro",
			want: "将咖啡豆分到不同的杯中",
		},
		{
			raw:  "无锡市-T04-T46-为餐桌摆放杯子及整理桌布-奥比-gopro07",
			want: "为餐桌摆放杯子及整理桌布",
		},
		{
			raw:  "无锡市-T45T46衣服的叠放与整理-奥比-gopro07",
			want: "衣服的叠放与整理",
		},
		{
			raw:  "装配零件分拣-天奇新动力",
			want: "装配零件分拣-天奇新动力",
		},
		{
			raw:  "装配螺丝分拣-天奇新动力无锡新吴区",
			want: "装配螺丝分拣-天奇新动力无锡新吴区",
		},
	}

	for _, tc := range cases {
		got := NormalizeSceneName(tc.raw)
		if got != tc.want {
			t.Errorf("NormalizeSceneName(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestExtractPathMetaAndDetectSessionDir(t *testing.T) {
	root := t.TempDir()

	// 1. 有奥比目录结构
	orbbecSession := filepath.Join(root, "20261113", "无锡市-T45T46-未开封和已开封零食整理归纳-奥比-gopro02", "fanwenpeng-173-1")
	if err := os.MkdirAll(filepath.Join(orbbecSession, "ego"), 0o755); err != nil {
		t.Fatalf("创建测试目录失败: %v", err)
	}
	orbbecVideo := filepath.Join(orbbecSession, "ego", "ego_left_0001.mp4")
	if err := os.WriteFile(orbbecVideo, []byte("dummy"), 0o644); err != nil {
		t.Fatalf("创建测试文件失败: %v", err)
	}

	isSess, hasOrbbec, basePath := DetectSessionDir(orbbecSession)
	if !isSess || !hasOrbbec || basePath != orbbecVideo {
		t.Fatalf("有奥比识别失败: isSess=%v hasOrbbec=%v basePath=%q", isSess, hasOrbbec, basePath)
	}

	meta := ExtractPathMeta(orbbecSession)
	if meta.WorkDate != "20261113" || meta.PersonName != "fanwenpeng" || meta.HeightCm != 173 || meta.SeqNo != 1 || meta.SceneName != "未开封和已开封零食整理归纳" {
		t.Fatalf("有奥比元数据解析错误: %+v", meta)
	}

	// 2. 无奥比目录结构（大写后缀 .MP4）
	nonOrbbecSession := filepath.Join(root, "20260827", "装配零件分拣-天奇新动力", "wangyuzhe-173-1")
	if err := os.MkdirAll(nonOrbbecSession, 0o755); err != nil {
		t.Fatalf("创建测试目录失败: %v", err)
	}
	nonOrbbecVideo := filepath.Join(nonOrbbecSession, "ego_cam1.MP4")
	if err := os.WriteFile(nonOrbbecVideo, []byte("dummy"), 0o644); err != nil {
		t.Fatalf("创建测试文件失败: %v", err)
	}

	isSess2, hasOrbbec2, basePath2 := DetectSessionDir(nonOrbbecSession)
	if !isSess2 || hasOrbbec2 || basePath2 != nonOrbbecVideo {
		t.Fatalf("无奥比识别失败: isSess=%v hasOrbbec=%v basePath=%q", isSess2, hasOrbbec2, basePath2)
	}

	meta2 := ExtractPathMeta(nonOrbbecSession)
	if meta2.WorkDate != "20260827" || meta2.PersonName != "wangyuzhe" || meta2.HeightCm != 173 || meta2.SeqNo != 1 || meta2.SceneName != "装配零件分拣-天奇新动力" {
		t.Fatalf("无奥比元数据解析错误: %+v", meta2)
	}
}

func TestExtractPathMetaRepeatedTaskDirectories(t *testing.T) {
	root := t.TempDir()

	// 重复两层任务目录
	nested2 := filepath.Join(
		root,
		"20260826",
		"装配螺丝分拣-天奇新动力无锡新吴区",
		"装配螺丝分拣-天奇新动力无锡新吴区",
		"yangqingsen-176-9",
	)
	metaNested2 := ExtractPathMeta(nested2)

	// 单层任务目录（应产生完全一致的唯一键字段）
	single := filepath.Join(
		root,
		"20260826",
		"装配螺丝分拣-天奇新动力无锡新吴区",
		"yangqingsen-176-9",
	)
	metaSingle := ExtractPathMeta(single)

	// 重复三层任务目录
	nested3 := filepath.Join(
		root,
		"20260826",
		"装配螺丝分拣-天奇新动力无锡新吴区",
		"装配螺丝分拣-天奇新动力无锡新吴区",
		"装配螺丝分拣-天奇新动力无锡新吴区",
		"yangqingsen-176-9",
	)
	metaNested3 := ExtractPathMeta(nested3)

	if metaNested2.WorkDate != "20260826" ||
		metaNested2.RawTaskName != "装配螺丝分拣-天奇新动力无锡新吴区" ||
		metaNested2.SceneName != "装配螺丝分拣-天奇新动力无锡新吴区" ||
		metaNested2.PersonName != "yangqingsen" ||
		metaNested2.HeightCm != 176 ||
		metaNested2.SeqNo != 9 {
		t.Fatalf("两层重复任务目录解析错误: %+v", metaNested2)
	}

	if metaNested2 != metaSingle || metaNested3 != metaSingle {
		t.Fatalf("重复任务目录与单层路径解析结果不一致: single=%+v nested2=%+v nested3=%+v", metaSingle, metaNested2, metaNested3)
	}

	wantRel := "20260826/装配螺丝分拣-天奇新动力无锡新吴区/yangqingsen-176-9"
	if metaNested2.RelDirPath != wantRel || metaSingle.RelDirPath != wantRel {
		t.Fatalf("规范化相对路径错误: got=%q want=%q", metaNested2.RelDirPath, wantRel)
	}

	relVideo := ComputeRelBaseVideoPath(single, filepath.Join(single, "ego", "ego_left_0001.mp4"))
	if relVideo != "ego/ego_left_0001.mp4" {
		t.Fatalf("基准视频相对路径错误: got=%q", relVideo)
	}

	noDateRoot := filepath.Join(root, "misc_batch")
	noDateSess := filepath.Join(noDateRoot, "sceneA", "worker-170-2")
	metaNoDate := ExtractPathMetaWithRoot(noDateSess, noDateRoot)
	if metaNoDate.RelDirPath != "UNKNOWN/sceneA/worker-170-2" {
		t.Fatalf("无日期目录相对路径错误: got=%q", metaNoDate.RelDirPath)
	}
}
