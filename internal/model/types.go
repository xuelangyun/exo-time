package model

// SessionRecord 表示单次有效采集工作的统计记录
type SessionRecord struct {
	ID                 int64   `json:"id"`                    // 主键ID
	WorkDate           string  `json:"work_date"`             // 采集日期（如 20261113）
	RawTaskName        string  `json:"raw_task_name"`         // 原始任务目录名称
	SceneName          string  `json:"scene_name"`            // 归一化后的场景名称
	Category           string  `json:"category"`              // 场景分类（如 家居、工业）
	SessionName        string  `json:"session_name"`          // 采集工作目录名（如 fanwenpeng-173-1）
	PersonName         string  `json:"person_name"`           // 采集人员姓名
	HeightCm           int     `json:"height_cm"`             // 人员身高（厘米）
	SeqNo              int     `json:"seq_no"`                // 序号
	HasOrbbec          bool    `json:"has_orbbec"`            // 是否有奥比设备
	DurationSec        float64 `json:"duration_sec"`          // 基准视频时长（秒）
	TotalSizeBytes     int64   `json:"total_size_bytes"`      // 工作目录内全部文件累计大小（字节）
	VideoSizeBytes     int64   `json:"video_size_bytes"`      // 纯视频文件累计大小（字节）
	BaseVideoSizeBytes int64   `json:"base_video_size_bytes"` // 基准视频自身大小（字节）
	FileCount          int     `json:"file_count"`            // 全部文件数量
	VideoCount         int     `json:"video_count"`           // 视频文件数量
	BaseVideoPath      string  `json:"base_video_path"`       // 时长基准视频文件路径
	DirPath            string  `json:"dir_path"`              // 工作目录完整路径
	ScannedAt          string  `json:"scanned_at"`            // 首次扫描时间（RFC3339）
	UpdatedAt          string  `json:"updated_at"`            // 最近更新时间（RFC3339）
}

// ScanLog 表示一次磁盘路径扫描任务的历史记录
type ScanLog struct {
	ID           int64  `json:"id"`            // 扫描记录ID
	ScanPath     string `json:"scan_path"`     // 扫描根路径
	Category     string `json:"category"`      // 本次扫描指定的默认场景分类
	ForceUpdate  bool   `json:"force_update"`  // 是否强制更新已存在记录
	Status       string `json:"status"`        // 状态：running/completed/cancelled/failed
	TotalFound   int    `json:"total_found"`   // 发现的有效工作目录总数
	AddedCount   int    `json:"added_count"`   // 新增入库数量
	SkippedCount int    `json:"skipped_count"` // 重复跳过数量
	UpdatedCount int    `json:"updated_count"` // 强制更新数量
	FailedCount  int    `json:"failed_count"`  // 失败数量
	ErrorDetails string `json:"error_details"` // 异常明细JSON字符串
	StartedAt    string `json:"started_at"`    // 开始时间
	FinishedAt   string `json:"finished_at"`   // 结束时间
}

// SessionKey 表示单次工作记录的业务去重唯一键
type SessionKey struct {
	WorkDate    string `json:"work_date"`     // 采集日期
	RawTaskName string `json:"raw_task_name"` // 原始任务名
	SessionName string `json:"session_name"`  // 工作目录名
}

// BatchUpsertResult 表示批量写入/更新工作记录的统计结果
type BatchUpsertResult struct {
	Added   int // 新增数量
	Updated int // 更新数量
	Skipped int // 跳过数量
}

// ScanRequest 表示启动磁盘扫描的请求参数（支持单路径与多路径）
type ScanRequest struct {
	Path        string   `json:"path"`         // 兼容旧单路径参数
	Paths       []string `json:"paths"`        // 要扫描的多个磁盘或目录路径
	Category    string   `json:"category"`     // 可选归属场景分类
	ForceUpdate bool     `json:"force_update"` // 是否强制更新已存在记录
}

// ScanProgress 表示实时扫描进度快照（用于状态接口和SSE推送）
type ScanProgress struct {
	Running        bool   `json:"running"`          // 是否正在扫描中
	ScanID         int64  `json:"scan_id"`          // 当前或最近一次扫描ID
	ScanPath       string `json:"scan_path"`        // 扫描目标路径摘要
	CurrentDir     string `json:"current_dir"`      // 当前正在处理的目录
	TotalPaths     int    `json:"total_paths"`      // 选中的总文件夹数量
	CurrentPathIdx int    `json:"current_path_idx"` // 当前正在扫描的文件夹序号（从1开始）
	TotalFound     int    `json:"total_found"`      // 已发现有效工作数
	AddedCount     int    `json:"added_count"`      // 新增数
	SkippedCount   int    `json:"skipped_count"`    // 跳过数
	UpdatedCount   int    `json:"updated_count"`    // 更新数
	FailedCount    int    `json:"failed_count"`     // 失败数
	ElapsedMs      int64  `json:"elapsed_ms"`       // 已耗时（毫秒）
	Status         string `json:"status"`           // 当前状态
	Message        string `json:"message"`          // 状态描述消息
	StartedAt      string `json:"started_at"`       // 开始时间
}

// ScanErrorItem 表示单条扫描异常目录详情
type ScanErrorItem struct {
	Path   string `json:"path"`   // 异常目录路径
	Reason string `json:"reason"` // 失败原因
}

// SessionFilter 表示明细列表和CSV导出的查询条件
type SessionFilter struct {
	DeviceType string `json:"device_type"` // 设备筛选：all/orbbec/non_orbbec
	SceneName  string `json:"scene_name"`  // 归一化场景名称
	Category   string `json:"category"`    // 场景分类
	DateFrom   string `json:"date_from"`   // 起始日期（YYYYMMDD或YYYY-MM-DD）
	DateTo     string `json:"date_to"`     // 结束日期
	Keyword    string `json:"keyword"`     // 关键词（人员/任务名/场景名）
	SortBy     string `json:"sort_by"`     // 排序字段白名单
	SortOrder  string `json:"sort_order"`  // 排序方向：asc/desc
	Page       int    `json:"page"`        // 页码（从1开始）
	PageSize   int    `json:"page_size"`   // 每页条数
}

// SessionListResponse 表示分页后的工作明细及当前筛选汇总
type SessionListResponse struct {
	Items               []SessionRecord `json:"items"`                  // 明细列表
	Total               int             `json:"total"`                  // 符合条件的总条数
	Page                int             `json:"page"`                   // 当前页码
	PageSize            int             `json:"page_size"`              // 每页条数
	TotalDurationSec    float64         `json:"total_duration_sec"`     // 筛选结果总时长（秒）
	TotalSizeBytes      int64           `json:"total_size_bytes"`       // 筛选结果总数据大小（字节）
	TotalVideoSizeBytes int64           `json:"total_video_size_bytes"` // 筛选结果纯视频大小（字节）
}

// StatsFilter 表示看板统计接口的筛选参数
type StatsFilter struct {
	DeviceType string `json:"device_type"` // 设备筛选：all/orbbec/non_orbbec
	Category   string `json:"category"`    // 场景分类
	DateFrom   string `json:"date_from"`   // 起始日期
	DateTo     string `json:"date_to"`     // 结束日期
}

// OverviewStats 表示顶部总览KPI指标
type OverviewStats struct {
	TotalSessions       int     `json:"total_sessions"`         // 有效工作总数
	TotalDurationSec    float64 `json:"total_duration_sec"`     // 视频总时长（秒）
	TotalSizeBytes      int64   `json:"total_size_bytes"`       // 目录累计总大小（字节）
	TotalVideoSizeBytes int64   `json:"total_video_size_bytes"` // 纯视频总大小（字节）
	SceneCount          int     `json:"scene_count"`            // 覆盖归一化场景数
	OrbbecCount         int     `json:"orbbec_count"`           // 有奥比工作数
	OrbbecDuration      float64 `json:"orbbec_duration"`        // 有奥比总时长（秒）
	OrbbecSizeBytes     int64   `json:"orbbec_size_bytes"`      // 有奥比总大小（字节）
	NonOrbbecCount      int     `json:"non_orbbec_count"`       // 无奥比工作数
	NonOrbbecDuration   float64 `json:"non_orbbec_duration"`    // 无奥比总时长（秒）
	NonOrbbecSizeBytes  int64   `json:"non_orbbec_size_bytes"`  // 无奥比总大小（字节）
}

// SceneStatItem 表示按归一化场景、分类或原始任务维度的聚合项
type SceneStatItem struct {
	Name                string  `json:"name"`                   // 维度名称
	Category            string  `json:"category"`               // 关联分类（按场景/任务汇总时返回）
	SessionCount        int     `json:"session_count"`          // 有效工作次数
	OrbbecCount         int     `json:"orbbec_count"`           // 有奥比次数
	NonOrbbecCount      int     `json:"non_orbbec_count"`       // 无奥比次数
	TotalDurationSec    float64 `json:"total_duration_sec"`     // 总时长（秒）
	TotalSizeBytes      int64   `json:"total_size_bytes"`       // 总大小（字节）
	TotalVideoSizeBytes int64   `json:"total_video_size_bytes"` // 纯视频总大小（字节）
}

// DateStatItem 表示按日期维度的统计项
type DateStatItem struct {
	WorkDate         string  `json:"work_date"`          // 日期
	SessionCount     int     `json:"session_count"`      // 工作次数
	OrbbecCount      int     `json:"orbbec_count"`       // 有奥比次数
	NonOrbbecCount   int     `json:"non_orbbec_count"`   // 无奥比次数
	TotalDurationSec float64 `json:"total_duration_sec"` // 总时长（秒）
	TotalSizeBytes   int64   `json:"total_size_bytes"`   // 总大小（字节）
}

// DeviceStatItem 表示按有/无奥比设备维度的对比统计项
type DeviceStatItem struct {
	HasOrbbec           bool    `json:"has_orbbec"`             // 是否有奥比设备
	Label               string  `json:"label"`                  // 展示名称
	SessionCount        int     `json:"session_count"`          // 工作次数
	TotalDurationSec    float64 `json:"total_duration_sec"`     // 总时长（秒）
	TotalSizeBytes      int64   `json:"total_size_bytes"`       // 总大小（字节）
	TotalVideoSizeBytes int64   `json:"total_video_size_bytes"` // 纯视频总大小（字节）
}

// PersonStatItem 表示按采集人员维度的聚合统计项
type PersonStatItem struct {
	PersonName       string  `json:"person_name"`        // 人员姓名
	HeightCm         int     `json:"height_cm"`          // 身高（厘米）
	SessionCount     int     `json:"session_count"`      // 工作次数
	TotalDurationSec float64 `json:"total_duration_sec"` // 总时长（秒）
	TotalSizeBytes   int64   `json:"total_size_bytes"`   // 总大小（字节）
}

// DashboardResponse 表示看板聚合统计接口完整响应
type DashboardResponse struct {
	Overview   OverviewStats    `json:"overview"`    // 顶部总览指标
	ByScene    []SceneStatItem  `json:"by_scene"`    // 按归一化场景汇总
	ByCategory []SceneStatItem  `json:"by_category"` // 按场景分类汇总
	ByRawTask  []SceneStatItem  `json:"by_raw_task"` // 按原始任务名汇总
	ByDate     []DateStatItem   `json:"by_date"`     // 按日期趋势汇总
	ByDevice   []DeviceStatItem `json:"by_device"`   // 按设备类型汇总
	ByPerson   []PersonStatItem `json:"by_person"`   // 按采集人员汇总
	AllScenes  []string         `json:"all_scenes"`  // 全部去重归一化场景（用于筛选器）
	Categories []string         `json:"categories"`  // 全部去重场景分类（用于筛选器）
}

// BatchCategoryRequest 表示批量修改场景分类的请求
type BatchCategoryRequest struct {
	IDs      []int64 `json:"ids"`      // 需要更新的记录ID列表
	Category string  `json:"category"` // 目标场景分类
}

// BatchDeleteRequest 表示批量删除记录的请求
type BatchDeleteRequest struct {
	IDs []int64 `json:"ids"` // 需要删除的记录ID列表
}

// ActionResult 表示写操作的通用响应
type ActionResult struct {
	Affected int64  `json:"affected"` // 影响行数
	Message  string `json:"message"`  // 提示信息
}

// DirEntryItem 表示磁盘浏览器的单个子目录项
type DirEntryItem struct {
	Name string `json:"name"` // 目录名
	Path string `json:"path"` // 完整路径
}

// BrowseDirResponse 表示服务端磁盘目录浏览结果
type BrowseDirResponse struct {
	CurrentPath       string         `json:"current_path"`       // 当前路径
	ParentPath        string         `json:"parent_path"`        // 上级路径
	Drives            []string       `json:"drives"`             // 可用盘符列表
	Entries           []DirEntryItem `json:"entries"`            // 子目录列表
	SuggestedCategory string         `json:"suggested_category"` // 根据路径推断的建议场景分类
}
