package scanner

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

var (
	reWorkDate       = regexp.MustCompile(`^\d{8}$`)
	reDeviceSuffix   = regexp.MustCompile(`(?i)(?:-奥比)?(?:-gopro\d*)$`)
	reOrbbecSuffix   = regexp.MustCompile(`(?i)-奥比$`)
	reCityPrefix     = regexp.MustCompile(`^[\p{Han}]{2,6}[市省区县]-`)
	reTaskCodePrefix = regexp.MustCompile(`^(?:T\d+-?)+`)
)

// PathMeta 表示从有效工作目录路径中解析出的业务元数据
type PathMeta struct {
	RelDirPath  string // 跨平台规范化相对目录路径（统一使用 / 分隔）
	WorkDate    string // 采集日期（YYYYMMDD，未匹配到则为 UNKNOWN）
	RawTaskName string // 原始任务目录名称
	SceneName   string // 归一化后的场景名称
	SessionName string // 工作目录名称（如 fanwenpeng-173-1）
	PersonName  string // 采集人员姓名
	HeightCm    int    // 人员身高（厘米）
	SeqNo       int    // 任务序号
}

// DetectSessionDir 判断目录是否为有效工作目录，并区分有奥比与无奥比设备返回时长基准视频路径
func DetectSessionDir(dirPath string) (isSession bool, hasOrbbec bool, baseVideoPath string) {
	entries, err := os.ReadDir(dirPath)
	if err != nil {
		return false, false, ""
	}
	isSess, hasOrb, basePath, _ := DetectSessionFromEntries(dirPath, entries)
	return isSess, hasOrb, basePath
}

// DetectSessionFromEntries 复用已读取的目录条目判定工作目录，避免重复 os.ReadDir 系统调用
func DetectSessionFromEntries(dirPath string, entries []os.DirEntry) (isSession bool, hasOrbbec bool, baseVideoPath string, egoEntries []os.DirEntry) {
	var hasEgoSubDir bool
	var egoSubDirName string

	// 先在内存中单次扫描当前目录条目，直接检查是否存在基准视频或 ego 子目录
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() {
			if strings.EqualFold(name, "ego") {
				hasEgoSubDir = true
				egoSubDirName = name
			}
			continue
		}
		if strings.EqualFold(name, "ego_left_0001.mp4") {
			return true, true, filepath.Join(dirPath, name), nil
		}
		if strings.EqualFold(name, "ego_cam1.mp4") {
			return true, false, filepath.Join(dirPath, name), nil
		}
	}

	// 仅在存在 ego 子目录时才读取一次 ego 目录，并将列表回传给文件大小统计步骤复用
	if hasEgoSubDir {
		egoDir := filepath.Join(dirPath, egoSubDirName)
		subEntries, err := os.ReadDir(egoDir)
		if err == nil {
			for _, sub := range subEntries {
				if sub.IsDir() {
					continue
				}
				subName := sub.Name()
				if strings.EqualFold(subName, "ego_left_0001.mp4") {
					return true, true, filepath.Join(egoDir, subName), subEntries
				}
				if strings.EqualFold(subName, "ego_cam1.mp4") {
					return true, false, filepath.Join(egoDir, subName), subEntries
				}
			}
		}
	}

	return false, false, "", nil
}

// ExtractPathMeta 从有效工作目录路径向上追溯日期目录，并生成跨平台一致的规范化相对路径
func ExtractPathMeta(sessionDir string) PathMeta {
	return ExtractPathMetaWithRoot(sessionDir, "")
}

// ExtractPathMetaWithRoot 从工作目录路径解析业务元数据，并结合扫描根目录生成跨平台规范化相对路径
func ExtractPathMetaWithRoot(sessionDir, scanRoot string) PathMeta {
	cleanDir := filepath.Clean(sessionDir)
	sessionName := filepath.Base(cleanDir)

	workDate := "UNKNOWN"
	var betweenReversed []string

	cur := filepath.Dir(cleanDir)
	for depth := 0; depth < 6; depth++ {
		base := filepath.Base(cur)
		if base == "" || base == "." || base == string(filepath.Separator) {
			break
		}
		if reWorkDate.MatchString(base) {
			workDate = base
			break
		}
		betweenReversed = append(betweenReversed, base)
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}

	var collapsed []string
	var rawTaskName string
	if workDate != "UNKNOWN" && len(betweenReversed) > 0 {
		// 反转为自日期目录向下的顺序，并对重复目录名做不区分大小写折叠
		collapsed = make([]string, 0, len(betweenReversed))
		for i := len(betweenReversed) - 1; i >= 0; i-- {
			seg := strings.TrimSpace(betweenReversed[i])
			if seg == "" {
				continue
			}
			dup := false
			for _, existing := range collapsed {
				if strings.EqualFold(existing, seg) {
					dup = true
					break
				}
			}
			if !dup {
				collapsed = append(collapsed, seg)
			}
		}
		if len(collapsed) > 0 {
			rawTaskName = collapsed[0]
		}
	}

	if rawTaskName == "" {
		rawTaskName = filepath.Base(filepath.Dir(cleanDir))
	}

	relDirPath := buildNormalizedRelDirPath(workDate, collapsed, rawTaskName, sessionName, cleanDir, scanRoot)
	person, heightCm, seqNo := parseSessionName(sessionName)
	return PathMeta{
		RelDirPath:  relDirPath,
		WorkDate:    workDate,
		RawTaskName: rawTaskName,
		SceneName:   NormalizeSceneName(rawTaskName),
		SessionName: sessionName,
		PersonName:  person,
		HeightCm:    heightCm,
		SeqNo:       seqNo,
	}
}

// buildNormalizedRelDirPath 构造从日期目录或扫描根目录起算的统一 / 分隔相对路径
func buildNormalizedRelDirPath(workDate string, collapsed []string, rawTaskName, sessionName, cleanDir, scanRoot string) string {
	if workDate != "UNKNOWN" {
		parts := make([]string, 0, len(collapsed)+2)
		parts = append(parts, workDate)
		parts = append(parts, collapsed...)
		parts = append(parts, sessionName)
		return strings.Join(parts, "/")
	}

	cleanRoot := strings.TrimSpace(scanRoot)
	if cleanRoot != "" {
		if rel, err := filepath.Rel(filepath.Clean(cleanRoot), cleanDir); err == nil {
			if rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				if rel == "." {
					return "UNKNOWN/" + sessionName
				}
				return "UNKNOWN/" + filepath.ToSlash(rel)
			}
		}
	}
	return "UNKNOWN/" + rawTaskName + "/" + sessionName
}

// ComputeRelBaseVideoPath 计算基准视频相对于工作目录的路径（统一使用 / 分隔）
func ComputeRelBaseVideoPath(sessionDir, baseVideoPath string) string {
	rel, err := filepath.Rel(filepath.Clean(sessionDir), filepath.Clean(baseVideoPath))
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return filepath.Base(baseVideoPath)
	}
	return filepath.ToSlash(rel)
}

// parseSessionName 解析 <person>-<height>-<seq> 格式；若不匹配则保留完整名称作为人员名
func parseSessionName(name string) (person string, heightCm int, seqNo int) {
	parts := strings.Split(name, "-")
	if len(parts) >= 3 {
		h, errH := strconv.Atoi(parts[len(parts)-2])
		s, errS := strconv.Atoi(parts[len(parts)-1])
		if errH == nil && errS == nil && h > 0 && s > 0 {
			personName := strings.Join(parts[:len(parts)-2], "-")
			if personName != "" {
				return personName, h, s
			}
		}
	}
	return name, 0, 0
}

// NormalizeSceneName 清洗原始任务名中的城市前缀、任务编号与设备后缀，提取归一化场景名
func NormalizeSceneName(rawTaskName string) string {
	s := strings.TrimSpace(rawTaskName)
	if s == "" {
		return ""
	}

	for {
		trimmed := reDeviceSuffix.ReplaceAllString(s, "")
		trimmed = reOrbbecSuffix.ReplaceAllString(trimmed, "")
		if trimmed == s {
			break
		}
		s = trimmed
	}

	s = reCityPrefix.ReplaceAllString(s, "")
	s = reTaskCodePrefix.ReplaceAllString(s, "")
	s = strings.Trim(s, "-_ ")

	if s == "" {
		return strings.TrimSpace(rawTaskName)
	}
	return s
}

// SuggestCategoryFromPath 根据路径关键字推断默认场景分类建议
func SuggestCategoryFromPath(dirPath string) string {
	lower := strings.ToLower(dirPath)
	switch {
	case strings.Contains(dirPath, "家居"), strings.Contains(dirPath, "家政"), strings.Contains(dirPath, "餐桌"), strings.Contains(dirPath, "厨房"):
		return "家居"
	case strings.Contains(dirPath, "工业"), strings.Contains(dirPath, "工厂"), strings.Contains(dirPath, "装配"), strings.Contains(dirPath, "产线"), strings.Contains(dirPath, "天奇"):
		return "工业"
	case strings.Contains(dirPath, "商超"), strings.Contains(dirPath, "零售"), strings.Contains(dirPath, "便利店"):
		return "商超"
	case strings.Contains(lower, "office"), strings.Contains(dirPath, "办公"):
		return "办公"
	default:
		return ""
	}
}
