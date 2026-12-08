package server

import (
	"encoding/csv"
	"encoding/json"
	"log"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"video-stats/internal/model"
)

// handleDashboardStats 查询看板聚合统计数据
func (s *Server) handleDashboardStats(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	filter := model.StatsFilter{
		DeviceType: strings.TrimSpace(q.Get("device_type")),
		Category:   strings.TrimSpace(q.Get("category")),
		DateFrom:   strings.TrimSpace(q.Get("date_from")),
		DateTo:     strings.TrimSpace(q.Get("date_to")),
	}
	resp, err := s.store.GetDashboardStats(filter)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// handleListSessions 分页与多维筛选查询有效工作明细
func (s *Server) handleListSessions(w http.ResponseWriter, r *http.Request) {
	filter := parseSessionFilterFromQuery(r)
	resp, err := s.store.QuerySessions(filter)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// handleBatchUpdateCategory 批量修改选中记录的场景分类
func (s *Server) handleBatchUpdateCategory(w http.ResponseWriter, r *http.Request) {
	var req model.BatchCategoryRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "请求体 JSON 格式错误")
		return
	}
	if len(req.IDs) == 0 {
		writeError(w, http.StatusBadRequest, "请先选择至少一条记录")
		return
	}

	affected, err := s.store.BatchUpdateCategory(req)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, model.ActionResult{
		Affected: affected,
		Message:  fmt.Sprintf("已更新 %d 条记录的场景分类", affected),
	})
}

// handleBatchDeleteSessions 批量或单条删除工作记录
func (s *Server) handleBatchDeleteSessions(w http.ResponseWriter, r *http.Request) {
	var req model.BatchDeleteRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "请求体 JSON 格式错误")
		return
	}
	if len(req.IDs) == 0 {
		writeError(w, http.StatusBadRequest, "请先选择要删除的记录")
		return
	}

	affected, err := s.store.BatchDeleteSessions(req)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, model.ActionResult{
		Affected: affected,
		Message:  fmt.Sprintf("已删除 %d 条记录", affected),
	})
}

// handleExportCSV 按当前筛选条件导出 UTF-8 BOM CSV 文件
func (s *Server) handleExportCSV(w http.ResponseWriter, r *http.Request) {
	filter := parseSessionFilterFromQuery(r)
	filter.Page = 1
	filter.PageSize = 5000

	firstPage, err := s.store.QuerySessions(filter)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	filename := fmt.Sprintf("video_stats_%s.csv", time.Now().Format("20060102_150405"))
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))

	// 写入 UTF-8 BOM 以确保 Windows Excel 直接双击不乱码
	_, _ = w.Write([]byte{0xEF, 0xBB, 0xBF})

	cw := csv.NewWriter(w)
	_ = cw.Write([]string{
		"ID", "采集日期", "场景分类", "任务", "原始任务名",
		"工作目录名", "人员", "身高(cm)", "序号", "设备类型",
		"视频时长(秒)", "总大小(字节)", "总大小(GB)", "纯视频大小(字节)", "纯视频大小(GB)",
		"基准视频大小(字节)", "文件数", "视频数", "工作目录路径", "基准视频路径", "更新时间",
	})

	totalPages := (firstPage.Total + filter.PageSize - 1) / filter.PageSize
	for page := 1; page <= totalPages; page++ {
		resp := firstPage
		if page > 1 {
			filter.Page = page
			resp, err = s.store.QuerySessions(filter)
			if err != nil {
				log.Printf("CSV 导出读取第 %d 页失败: %v", page, err)
				return
			}
		}
		for _, item := range resp.Items {
		devLabel := "无奥比"
		if item.HasOrbbec {
			devLabel = "有奥比"
		}
		_ = cw.Write([]string{
			strconv.FormatInt(item.ID, 10),
			csvSafeCell(item.WorkDate),
			csvSafeCell(item.Category),
			csvSafeCell(item.SceneName),
			csvSafeCell(item.RawTaskName),
			csvSafeCell(item.SessionName),
			csvSafeCell(item.PersonName),
			strconv.Itoa(item.HeightCm),
			strconv.Itoa(item.SeqNo),
			devLabel,
			fmt.Sprintf("%.2f", item.DurationSec),
			strconv.FormatInt(item.TotalSizeBytes, 10),
			fmt.Sprintf("%.3f", float64(item.TotalSizeBytes)/(1024*1024*1024)),
			strconv.FormatInt(item.VideoSizeBytes, 10),
			fmt.Sprintf("%.3f", float64(item.VideoSizeBytes)/(1024*1024*1024)),
			strconv.FormatInt(item.BaseVideoSizeBytes, 10),
			strconv.Itoa(item.FileCount),
			strconv.Itoa(item.VideoCount),
			csvSafeCell(item.DirPath),
			csvSafeCell(item.BaseVideoPath),
			csvSafeCell(item.UpdatedAt),
		})
		}
	}
	cw.Flush()
}

// parseSessionFilterFromQuery 从 URL Query 参数解析 SessionFilter 结构体
func parseSessionFilterFromQuery(r *http.Request) model.SessionFilter {
	q := r.URL.Query()
	page, _ := strconv.Atoi(q.Get("page"))
	pageSize, _ := strconv.Atoi(q.Get("page_size"))

	return model.SessionFilter{
		DeviceType: strings.TrimSpace(q.Get("device_type")),
		SceneName:  strings.TrimSpace(q.Get("scene_name")),
		Category:   strings.TrimSpace(q.Get("category")),
		DateFrom:   strings.TrimSpace(q.Get("date_from")),
		DateTo:     strings.TrimSpace(q.Get("date_to")),
		Keyword:    strings.TrimSpace(q.Get("keyword")),
		SortBy:     strings.TrimSpace(q.Get("sort_by")),
		SortOrder:  strings.TrimSpace(q.Get("sort_order")),
		Page:       page,
		PageSize:   pageSize,
	}
}

// csvSafeCell 防范 Excel CSV 公式注入（对以 =/+/-/@ 开头的单元格前缀单引号）
func csvSafeCell(val string) string {
	if val == "" {
		return ""
	}
	switch val[0] {
	case '=', '+', '-', '@':
		return "'" + val
	default:
		return val
	}
}
