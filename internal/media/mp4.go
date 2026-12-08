package media

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
)

const mp4PrefetchSize = 8192

// mp4BoxHeader 表示 MP4 容器的单个 Box 头部信息
type mp4BoxHeader struct {
	boxType    string // 四字符 Box 类型（如 moov/mvhd/sidx/mdat）
	totalSize  int64  // 包含头部的完整 Box 字节数（0 表示延伸至文件尾）
	headerSize int64  // 头部占用字节数（8 或 16）
}

// prefetchedReadSeeker 预读文件头部到内存，减少小头部分段 MP4 的系统调用次数
type prefetchedReadSeeker struct {
	file     *os.File // 底层文件句柄
	fileSize int64    // 文件总字节数
	buf      []byte   // 头部预读缓冲区
	pos      int64    // 当前读取游标
}

// newPrefetchedReadSeeker 打开一次文件流并预读前 8 KB 头部数据
func newPrefetchedReadSeeker(f *os.File, fileSize int64) (*prefetchedReadSeeker, error) {
	readCap := mp4PrefetchSize
	if fileSize < int64(readCap) {
		readCap = int(fileSize)
	}
	buf := make([]byte, readCap)
	n, err := io.ReadFull(f, buf)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, err
	}
	return &prefetchedReadSeeker{
		file:     f,
		fileSize: fileSize,
		buf:      buf[:n],
	}, nil
}

// Read 优先从预读缓冲区读取，超出缓冲区后透传至 os.File.ReadAt
func (p *prefetchedReadSeeker) Read(dst []byte) (int, error) {
	if p.pos >= p.fileSize {
		return 0, io.EOF
	}
	if p.pos < int64(len(p.buf)) {
		n := copy(dst, p.buf[p.pos:])
		p.pos += int64(n)
		return n, nil
	}
	n, err := p.file.ReadAt(dst, p.pos)
	p.pos += int64(n)
	return n, err
}

// Seek 调整内部读取游标位置，在预读区间内不触发文件 Seek 系统调用
func (p *prefetchedReadSeeker) Seek(offset int64, whence int) (int64, error) {
	var next int64
	switch whence {
	case io.SeekStart:
		next = offset
	case io.SeekCurrent:
		next = p.pos + offset
	case io.SeekEnd:
		next = p.fileSize + offset
	default:
		return 0, errors.New("无效的 Seek whence")
	}
	if next < 0 {
		return 0, errors.New("无效的负偏移量")
	}
	p.pos = next
	return next, nil
}

// ParseMP4Duration 解析 MP4 文件时长（秒），优先纯 Go 解析 moov/mvhd/mvex/sidx，失败时回退到系统 PATH 的 ffprobe
func ParseMP4Duration(filePath string) (float64, error) {
	return ParseMP4DurationWithFFprobe(filePath, "")
}

// ParseMP4DurationWithFFprobe 解析 MP4 文件时长（秒），失败时回退到指定路径的 ffprobe
func ParseMP4DurationWithFFprobe(filePath, ffprobePath string) (float64, error) {
	dur, err := parseMP4DurationPureGo(filePath)
	if err == nil && dur > 0 {
		return dur, nil
	}

	probeDur, probeErr := ProbeDurationWithFFprobePath(filePath, ffprobePath)
	if probeErr == nil && probeDur > 0 {
		return probeDur, nil
	}

	if err != nil && probeErr != nil {
		return 0, fmt.Errorf("纯Go解析失败(%v)，ffprobe兜底失败(%w)", err, probeErr)
	}
	if err != nil {
		return 0, err
	}
	return 0, errors.New("解析到的视频时长无效")
}

// parseMP4DurationPureGo 纯 Go 解析标准 MP4（mvhd）与分段 fMP4（mehd/sidx）时长
func parseMP4DurationPureGo(filePath string) (float64, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return 0, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return 0, err
	}
	fileSize := info.Size()

	rs, err := newPrefetchedReadSeeker(f, fileSize)
	if err != nil {
		return 0, err
	}

	moovStart, moovEnd, moovBoxEnd, err := findTopBox(rs, 0, fileSize, "moov")
	if err != nil {
		return 0, fmt.Errorf("查找 moov box 失败: %w", err)
	}

	mvhdStart, mvhdEnd, err := findChildBox(rs, moovStart, moovEnd, "mvhd")
	if err != nil {
		return 0, fmt.Errorf("查找 mvhd box 失败: %w", err)
	}

	timescale, dur, err := readMVHDInfo(rs, mvhdStart, mvhdEnd)
	if err != nil {
		return 0, err
	}
	if dur > 0 {
		return dur, nil
	}

	// mvhd 时长为 0（fMP4），尝试读取 moov -> mvex -> mehd 的 fragment_duration
	if mvexStart, mvexEnd, mvexErr := findChildBox(rs, moovStart, moovEnd, "mvex"); mvexErr == nil {
		if mehdStart, mehdEnd, mehdErr := findChildBox(rs, mvexStart, mvexEnd, "mehd"); mehdErr == nil {
			if mehdDur, ok := readMEHDDuration(rs, mehdStart, mehdEnd, timescale); ok && mehdDur > 0 {
				return mehdDur, nil
			}
		}
	}

	// mehd 为 0 或不存在时，检查紧随 moov 之后的顶层 sidx 分片索引表（遇到 moof/mdat 即停止）
	if sidxDur, sidxErr := findSIDXDurationAfterMoov(rs, moovBoxEnd, fileSize); sidxErr == nil && sidxDur > 0 {
		return sidxDur, nil
	}

	return 0, errors.New("mvhd/mehd/sidx 均未包含有效时长")
}

// findTopBox 在文件区间内定位顶层目标 Box，返回载荷起止偏移及整个 Box 结束位置
func findTopBox(rs io.ReadSeeker, start, end int64, target string) (int64, int64, int64, error) {
	pos := start
	for pos+8 <= end {
		if _, err := rs.Seek(pos, io.SeekStart); err != nil {
			return 0, 0, 0, err
		}
		hdr, err := readBoxHeader(rs)
		if err != nil {
			return 0, 0, 0, err
		}

		boxEnd := end
		if hdr.totalSize > 0 {
			boxEnd = pos + hdr.totalSize
		}
		if boxEnd <= pos+hdr.headerSize && hdr.totalSize != 0 {
			return 0, 0, 0, fmt.Errorf("无效的 box 长度: type=%s size=%d", hdr.boxType, hdr.totalSize)
		}
		if boxEnd > end {
			boxEnd = end
		}

		if hdr.boxType == target {
			return pos + hdr.headerSize, boxEnd, boxEnd, nil
		}
		if hdr.totalSize == 0 {
			break
		}
		pos = boxEnd
	}
	return 0, 0, 0, fmt.Errorf("未找到 %s box", target)
}

// findChildBox 在指定区间 [start, end) 内顺序搜索目标名称的子 Box，返回其载荷起止偏移
func findChildBox(rs io.ReadSeeker, start, end int64, target string) (int64, int64, error) {
	payloadStart, payloadEnd, _, err := findTopBox(rs, start, end, target)
	return payloadStart, payloadEnd, err
}

// readBoxHeader 读取单个 MP4 Box 头部，兼容 64 位扩展大小
func readBoxHeader(r io.Reader) (mp4BoxHeader, error) {
	var buf [8]byte
	if _, err := io.ReadFull(r, buf[:]); err != nil {
		return mp4BoxHeader{}, err
	}

	size32 := binary.BigEndian.Uint32(buf[0:4])
	boxType := string(buf[4:8])
	hdr := mp4BoxHeader{
		boxType:    boxType,
		totalSize:  int64(size32),
		headerSize: 8,
	}

	// size == 1 时紧随其后的是 8 字节大端无符号 64 位 largesize（常见于大于 4GB 的 mdat）
	if size32 == 1 {
		var largeBuf [8]byte
		if _, err := io.ReadFull(r, largeBuf[:]); err != nil {
			return mp4BoxHeader{}, err
		}
		hdr.totalSize = int64(binary.BigEndian.Uint64(largeBuf[:]))
		hdr.headerSize = 16
	}
	return hdr, nil
}

// readMVHDInfo 解析 mvhd 载荷的 timescale 与换算后的秒级时长（若 duration==0 返回 timescale, 0, nil）
func readMVHDInfo(rs io.ReadSeeker, payloadStart, payloadEnd int64) (uint32, float64, error) {
	if _, err := rs.Seek(payloadStart, io.SeekStart); err != nil {
		return 0, 0, err
	}
	payloadLen := payloadEnd - payloadStart
	if payloadLen < 20 {
		return 0, 0, errors.New("mvhd box 长度不足")
	}

	// 只读取 mvhd 前 32 字节（足够覆盖 version 0 的 20 字节和 version 1 的 32 字节头部）
	readLen := payloadLen
	if readLen > 32 {
		readLen = 32
	}
	buf := make([]byte, readLen)
	if _, err := io.ReadFull(rs, buf); err != nil {
		return 0, 0, err
	}

	version := buf[0]
	var timescale uint32
	var duration uint64

	switch version {
	case 0:
		if len(buf) < 20 {
			return 0, 0, errors.New("mvhd v0 字节不足")
		}
		timescale = binary.BigEndian.Uint32(buf[12:16])
		duration = uint64(binary.BigEndian.Uint32(buf[16:20]))
	case 1:
		if len(buf) < 32 {
			return 0, 0, errors.New("mvhd v1 字节不足")
		}
		timescale = binary.BigEndian.Uint32(buf[20:24])
		duration = binary.BigEndian.Uint64(buf[24:32])
	default:
		return 0, 0, fmt.Errorf("不支持的 mvhd 版本: %d", version)
	}

	if timescale == 0 {
		return 0, 0, errors.New("mvhd timescale 为 0")
	}
	if duration == 0 {
		return timescale, 0, nil
	}
	return timescale, float64(duration) / float64(timescale), nil
}

// readMEHDDuration 解析 mvex/mehd 的 fragment_duration（支持 version 0/1）
func readMEHDDuration(rs io.ReadSeeker, payloadStart, payloadEnd int64, mvhdTimescale uint32) (float64, bool) {
	if mvhdTimescale == 0 {
		return 0, false
	}
	payloadLen := payloadEnd - payloadStart
	if payloadLen < 8 {
		return 0, false
	}
	if _, err := rs.Seek(payloadStart, io.SeekStart); err != nil {
		return 0, false
	}
	readLen := payloadLen
	if readLen > 12 {
		readLen = 12
	}
	buf := make([]byte, readLen)
	if _, err := io.ReadFull(rs, buf); err != nil {
		return 0, false
	}

	version := buf[0]
	var fragDur uint64
	switch version {
	case 0:
		fragDur = uint64(binary.BigEndian.Uint32(buf[4:8]))
	case 1:
		if len(buf) < 12 {
			return 0, false
		}
		fragDur = binary.BigEndian.Uint64(buf[4:12])
	default:
		return 0, false
	}
	if fragDur == 0 {
		return 0, false
	}
	return float64(fragDur) / float64(mvhdTimescale), true
}

// findSIDXDurationAfterMoov 检查紧随 moov 之后（moof/mdat 之前）的 sidx Box 并汇总总时长
func findSIDXDurationAfterMoov(rs io.ReadSeeker, start, fileSize int64) (float64, error) {
	pos := start
	for pos+8 <= fileSize {
		if _, err := rs.Seek(pos, io.SeekStart); err != nil {
			return 0, err
		}
		hdr, err := readBoxHeader(rs)
		if err != nil {
			return 0, err
		}

		boxEnd := fileSize
		if hdr.totalSize > 0 {
			boxEnd = pos + hdr.totalSize
		}
		if boxEnd <= pos+hdr.headerSize && hdr.totalSize != 0 {
			return 0, errors.New("sidx 扫描遇到无效 box 长度")
		}
		if boxEnd > fileSize {
			boxEnd = fileSize
		}

		if hdr.boxType == "sidx" {
			return readSIDXDuration(rs, pos+hdr.headerSize, boxEnd)
		}
		// 一旦进入媒体分片数据区（moof/mdat）立即停止，避免无意义遍历全文件
		if hdr.boxType == "moof" || hdr.boxType == "mdat" || hdr.totalSize == 0 {
			break
		}
		pos = boxEnd
	}
	return 0, errors.New("未找到前置 sidx box")
}

// readSIDXDuration 解析单个 sidx Box 中的所有分片 reference 时长之和（支持 version 0/1）
func readSIDXDuration(rs io.ReadSeeker, payloadStart, payloadEnd int64) (float64, error) {
	payloadLen := payloadEnd - payloadStart
	if payloadLen < 24 || payloadLen > 4*1024*1024 {
		return 0, errors.New("sidx box 长度无效")
	}
	if _, err := rs.Seek(payloadStart, io.SeekStart); err != nil {
		return 0, err
	}

	buf := make([]byte, payloadLen)
	if _, err := io.ReadFull(rs, buf); err != nil {
		return 0, err
	}

	version := buf[0]
	timescale := binary.BigEndian.Uint32(buf[8:12])
	if timescale == 0 {
		return 0, errors.New("sidx timescale 为 0")
	}

	var refCount int
	var entriesOffset int
	switch version {
	case 0:
		refCount = int(binary.BigEndian.Uint16(buf[22:24]))
		entriesOffset = 24
	case 1:
		if len(buf) < 32 {
			return 0, errors.New("sidx v1 字节不足")
		}
		refCount = int(binary.BigEndian.Uint16(buf[30:32]))
		entriesOffset = 32
	default:
		return 0, fmt.Errorf("不支持的 sidx 版本: %d", version)
	}

	if refCount == 0 || entriesOffset+refCount*12 > len(buf) {
		return 0, errors.New("sidx reference 条目越界或为空")
	}

	var totalUnits uint64
	for i := 0; i < refCount; i++ {
		off := entriesOffset + i*12
		subDur := binary.BigEndian.Uint32(buf[off+4 : off+8])
		totalUnits += uint64(subDur)
	}
	if totalUnits == 0 {
		return 0, errors.New("sidx 累计时长为 0")
	}
	return float64(totalUnits) / float64(timescale), nil
}
