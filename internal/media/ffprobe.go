package media

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// ProbeDurationWithFFprobe 使用默认系统 PATH 中的 ffprobe 命令探测视频时长（秒）
func ProbeDurationWithFFprobe(filePath string) (float64, error) {
	return ProbeDurationWithFFprobePath(filePath, "")
}

// ProbeDurationWithFFprobePath 使用指定路径或系统 PATH 的 ffprobe 命令探测视频时长（秒）
func ProbeDurationWithFFprobePath(filePath, ffprobePath string) (float64, error) {
	bin, err := resolveFFprobeBinary(ffprobePath)
	if err != nil {
		return 0, err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	cmd := exec.CommandContext(
		ctx,
		bin,
		"-v", "error",
		"-show_entries", "format=duration",
		"-of", "default=noprint_wrappers=1:nokey=1",
		filePath,
	)
	out, err := cmd.Output()
	if err != nil {
		return 0, fmt.Errorf("执行 ffprobe(%s) 失败: %w", bin, err)
	}

	raw := strings.TrimSpace(string(out))
	dur, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return 0, fmt.Errorf("解析 ffprobe 输出失败(%q): %w", raw, err)
	}
	return dur, nil
}

// TestFFprobePath 检测指定或默认 ffprobe 可执行文件是否可用，并返回实际解析路径与首行版本信息
func TestFFprobePath(ffprobePath string) (resolvedPath string, versionLine string, err error) {
	bin, err := resolveFFprobeBinary(ffprobePath)
	if err != nil {
		return "", "", err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	out, err := exec.CommandContext(ctx, bin, "-version").CombinedOutput()
	if err != nil {
		return bin, "", fmt.Errorf("执行 ffprobe -version 失败: %w", err)
	}

	lines := strings.Split(strings.ReplaceAll(string(out), "\r\n", "\n"), "\n")
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			versionLine = trimmed
			break
		}
	}
	return bin, versionLine, nil
}

// resolveFFprobeBinary 解析 ffprobe 可执行路径；入参为空时从系统 PATH 查找
func resolveFFprobeBinary(ffprobePath string) (string, error) {
	trimmed := strings.TrimSpace(ffprobePath)
	if trimmed == "" {
		resolved, err := exec.LookPath("ffprobe")
		if err != nil {
			return "", fmt.Errorf("系统 PATH 中未找到 ffprobe: %w", err)
		}
		return resolved, nil
	}

	if !strings.ContainsAny(trimmed, `/\`) {
		resolved, err := exec.LookPath(trimmed)
		if err != nil {
			return "", fmt.Errorf("未找到 ffprobe 命令 %q: %w", trimmed, err)
		}
		return resolved, nil
	}

	cleaned := filepath.Clean(trimmed)
	info, err := os.Stat(cleaned)
	if err != nil {
		return "", fmt.Errorf("访问 ffprobe 路径 %q 失败: %w", cleaned, err)
	}
	if info.IsDir() {
		return "", fmt.Errorf("ffprobe 路径 %q 是目录而非可执行文件", cleaned)
	}
	return cleaned, nil
}
