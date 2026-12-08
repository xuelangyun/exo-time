package media

import (
	"bytes"
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"testing"
)

// makeBox 构造标准 32 位长度的测试 MP4 Box
func makeBox(boxType string, payload []byte) []byte {
	var buf bytes.Buffer
	_ = binary.Write(&buf, binary.BigEndian, uint32(8+len(payload)))
	buf.WriteString(boxType)
	buf.Write(payload)
	return buf.Bytes()
}

// makeLargeBox 构造 64 位扩展长度（size=1）的测试 MP4 Box
func makeLargeBox(boxType string, payload []byte) []byte {
	var buf bytes.Buffer
	_ = binary.Write(&buf, binary.BigEndian, uint32(1))
	buf.WriteString(boxType)
	_ = binary.Write(&buf, binary.BigEndian, uint64(16+len(payload)))
	buf.Write(payload)
	return buf.Bytes()
}

func TestParseMP4DurationPureGoV0AndV1(t *testing.T) {
	tmpDir := t.TempDir()

	// 1. 构造 mvhd version 0（timescale=1000, duration=232895 => 232.895s），并在前面放置 64-bit largesize 的 mdat
	mvhdV0 := make([]byte, 100)
	mvhdV0[0] = 0
	binary.BigEndian.PutUint32(mvhdV0[12:16], 1000)
	binary.BigEndian.PutUint32(mvhdV0[16:20], 232895)

	ftyp := makeBox("ftyp", []byte("isom\x00\x00\x02\x00isom"))
	mdat := makeLargeBox("mdat", make([]byte, 16384))
	moovV0 := makeBox("moov", makeBox("mvhd", mvhdV0))

	v0Path := filepath.Join(tmpDir, "v0.mp4")
	var v0Data bytes.Buffer
	v0Data.Write(ftyp)
	v0Data.Write(mdat)
	v0Data.Write(moovV0)
	if err := os.WriteFile(v0Path, v0Data.Bytes(), 0o644); err != nil {
		t.Fatalf("写入测试文件失败: %v", err)
	}

	dur, err := parseMP4DurationPureGo(v0Path)
	if err != nil {
		t.Fatalf("解析 v0 MP4 失败: %v", err)
	}
	if math.Abs(dur-232.895) > 0.0001 {
		t.Fatalf("v0 时长不符: got=%f want=232.895", dur)
	}

	// 2. 构造 mvhd version 1（timescale=48000, duration=59561984 => 1240.874667s）
	mvhdV1 := make([]byte, 112)
	mvhdV1[0] = 1
	binary.BigEndian.PutUint32(mvhdV1[20:24], 48000)
	binary.BigEndian.PutUint64(mvhdV1[24:32], 59561984)

	moovV1 := makeBox("moov", makeBox("mvhd", mvhdV1))
	v1Path := filepath.Join(tmpDir, "v1.mp4")
	var v1Data bytes.Buffer
	v1Data.Write(ftyp)
	v1Data.Write(moovV1)
	if err := os.WriteFile(v1Path, v1Data.Bytes(), 0o644); err != nil {
		t.Fatalf("写入测试文件失败: %v", err)
	}

	durV1, err := parseMP4DurationPureGo(v1Path)
	if err != nil {
		t.Fatalf("解析 v1 MP4 失败: %v", err)
	}
	wantV1 := float64(59561984) / 48000.0
	if math.Abs(durV1-wantV1) > 0.0001 {
		t.Fatalf("v1 时长不符: got=%f want=%f", durV1, wantV1)
	}

	// 3. 损坏文件应返回错误
	badPath := filepath.Join(tmpDir, "bad.mp4")
	if err := os.WriteFile(badPath, []byte("not-a-mp4-file"), 0o644); err != nil {
		t.Fatalf("写入损坏测试文件失败: %v", err)
	}
	if _, err := parseMP4DurationPureGo(badPath); err == nil {
		t.Fatal("期望损坏文件返回错误，实际成功")
	}
}

func TestParseMP4DurationFMP4MEHDAndSIDX(t *testing.T) {
	tmpDir := t.TempDir()
	ftyp := makeBox("ftyp", []byte("iso5\x00\x00\x00\x01iso5"))

	// mvhd duration=0, timescale=1000
	mvhdZero := make([]byte, 100)
	mvhdZero[0] = 0
	binary.BigEndian.PutUint32(mvhdZero[12:16], 1000)

	// 1. 测试 mvex/mehd version 0（fragment_duration=125500 => 125.5s）
	mehdV0 := make([]byte, 8)
	mehdV0[0] = 0
	binary.BigEndian.PutUint32(mehdV0[4:8], 125500)
	moovMEHD := makeBox("moov", append(makeBox("mvhd", mvhdZero), makeBox("mvex", makeBox("mehd", mehdV0))...))

	mehdPath := filepath.Join(tmpDir, "mehd_v0.mp4")
	if err := os.WriteFile(mehdPath, append(append([]byte{}, ftyp...), moovMEHD...), 0o644); err != nil {
		t.Fatalf("写入 mehd 测试文件失败: %v", err)
	}
	durMEHD, err := parseMP4DurationPureGo(mehdPath)
	if err != nil {
		t.Fatalf("解析 mehd MP4 失败: %v", err)
	}
	if math.Abs(durMEHD-125.5) > 0.0001 {
		t.Fatalf("mehd 时长不符: got=%f want=125.5", durMEHD)
	}

	// 2. 测试 mvex/mehd duration=0 时回退读取 sidx version 0（timescale=90000，两段共 20960591 => 232.895456s）
	mehdZero := make([]byte, 8)
	moovZero := makeBox("moov", append(makeBox("mvhd", mvhdZero), makeBox("mvex", makeBox("mehd", mehdZero))...))

	sidxV0 := make([]byte, 24+2*12)
	sidxV0[0] = 0
	binary.BigEndian.PutUint32(sidxV0[8:12], 90000)
	binary.BigEndian.PutUint16(sidxV0[22:24], 2)
	binary.BigEndian.PutUint32(sidxV0[24+4:24+8], 10000000)
	binary.BigEndian.PutUint32(sidxV0[36+4:36+8], 10960591)

	sidxPath := filepath.Join(tmpDir, "sidx_v0.mp4")
	var sidxData bytes.Buffer
	sidxData.Write(ftyp)
	sidxData.Write(moovZero)
	sidxData.Write(makeBox("sidx", sidxV0))
	sidxData.Write(makeBox("moof", []byte{0, 0, 0, 0}))
	if err := os.WriteFile(sidxPath, sidxData.Bytes(), 0o644); err != nil {
		t.Fatalf("写入 sidx v0 测试文件失败: %v", err)
	}

	durSIDX, err := parseMP4DurationPureGo(sidxPath)
	if err != nil {
		t.Fatalf("解析 sidx v0 MP4 失败: %v", err)
	}
	wantSIDX := 20960591.0 / 90000.0
	if math.Abs(durSIDX-wantSIDX) > 0.0001 {
		t.Fatalf("sidx v0 时长不符: got=%f want=%f", durSIDX, wantSIDX)
	}

	// 3. 测试 sidx version 1（timescale=1000，单段 45678 => 45.678s）
	sidxV1 := make([]byte, 32+12)
	sidxV1[0] = 1
	binary.BigEndian.PutUint32(sidxV1[8:12], 1000)
	binary.BigEndian.PutUint16(sidxV1[30:32], 1)
	binary.BigEndian.PutUint32(sidxV1[32+4:32+8], 45678)

	sidxV1Path := filepath.Join(tmpDir, "sidx_v1.mp4")
	var sidxV1Data bytes.Buffer
	sidxV1Data.Write(ftyp)
	sidxV1Data.Write(moovZero)
	sidxV1Data.Write(makeBox("sidx", sidxV1))
	if err := os.WriteFile(sidxV1Path, sidxV1Data.Bytes(), 0o644); err != nil {
		t.Fatalf("写入 sidx v1 测试文件失败: %v", err)
	}

	durSIDXV1, err := parseMP4DurationPureGo(sidxV1Path)
	if err != nil {
		t.Fatalf("解析 sidx v1 MP4 失败: %v", err)
	}
	if math.Abs(durSIDXV1-45.678) > 0.0001 {
		t.Fatalf("sidx v1 时长不符: got=%f want=45.678", durSIDXV1)
	}
}

func TestFFprobePathValidation(t *testing.T) {
	missingBin := filepath.Join(t.TempDir(), "not-exist-ffprobe")
	if _, _, err := TestFFprobePath(missingBin); err == nil {
		t.Fatal("期望不存在的 ffprobe 路径返回错误")
	}
	if _, err := ProbeDurationWithFFprobePath("dummy.mp4", missingBin); err == nil {
		t.Fatal("期望无效 ffprobe 路径探测返回错误")
	}
}
