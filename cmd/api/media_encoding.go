package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"
)

const audioFileLimit = 10 << 20

var errInvalidRecording = errors.New("音频格式无效或超过 10 MB")

type mp3Encoder func(context.Context, []byte) ([]byte, error)

// mp3FileEncoder 以文件输入/输出执行转码，不把 WAV/MP3 整读入内存。
type mp3FileEncoder func(ctx context.Context, inputPath, outputPath string) error

// encodeFileTimeout 为单次文件转码超时（包级变量以便测试注入短超时，生产默认 15 秒）。
var encodeFileTimeout = 15 * time.Second

// transcodeOutputLimit 为转码输出字节上限（默认与音频文件上限一致；测试可注入更小值）。
var transcodeOutputLimit = int64(audioFileLimit)

func findMP3Encoder(ctx context.Context, binary string) (mp3Encoder, error) {
	path, err := exec.LookPath(binary)
	if err != nil {
		return nil, err
	}
	probe, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	output, err := exec.CommandContext(probe, path, "-hide_banner", "-encoders").Output()
	if err != nil {
		return nil, err
	}
	for _, line := range strings.Split(string(output), "\n") {
		fields := strings.Fields(line)
		if len(fields) > 1 && fields[1] == "libmp3lame" {
			return func(ctx context.Context, wav []byte) ([]byte, error) {
				return encodeMP3(ctx, path, wav)
			}, nil
		}
	}
	return nil, errors.New("FFmpeg does not provide libmp3lame")
}

func encodeMP3(ctx context.Context, binary string, wav []byte) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "-hide_banner", "-loglevel", "error", "-nostdin",
		"-protocol_whitelist", "pipe", "-f", "wav", "-i", "pipe:0",
		"-ac", "1", "-ar", "24000", "-c:a", "libmp3lame", "-b:a", "64k", "-threads", "1",
		"-write_xing", "0", "-id3v2_version", "0", "-f", "mp3", "pipe:1")
	cmd.Stdin = bytes.NewReader(wav)
	output, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("FFmpeg encode: %w", err)
	}
	if !validRecording("mp3", output) {
		return nil, errors.New("FFmpeg returned an invalid MP3")
	}
	return output, nil
}

// findMP3FileEncoder 探测 ffmpeg 的 libmp3lame 并返回文件版编码器（与 findMP3Encoder 共用探测口径）。
func findMP3FileEncoder(ctx context.Context, binary string) (mp3FileEncoder, error) {
	path, err := exec.LookPath(binary)
	if err != nil {
		return nil, err
	}
	probe, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	output, err := exec.CommandContext(probe, path, "-hide_banner", "-encoders").Output()
	if err != nil {
		return nil, err
	}
	for _, line := range strings.Split(string(output), "\n") {
		fields := strings.Fields(line)
		if len(fields) > 1 && fields[1] == "libmp3lame" {
			return func(ctx context.Context, inputPath, outputPath string) error {
				return encodeMP3File(ctx, path, inputPath, outputPath)
			}, nil
		}
	}
	return nil, errors.New("FFmpeg does not provide libmp3lame")
}

// encodeMP3File 以文件参数调用 FFmpeg（参数数组、不用 shell；-y 允许写我们自建的临时输出路径）。
// 调用方负责对输出再做大小/格式/哈希校验，本函数只保证进程成功与输出不越上限上限即失败。
func encodeMP3File(ctx context.Context, binary, inputPath, outputPath string) error {
	ctx, cancel := context.WithTimeout(ctx, encodeFileTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "-hide_banner", "-loglevel", "error", "-nostdin",
		"-y", "-i", inputPath,
		"-ac", "1", "-ar", "24000", "-c:a", "libmp3lame", "-b:a", "64k", "-threads", "1",
		"-write_xing", "0", "-id3v2_version", "0", "-f", "mp3", outputPath)
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("FFmpeg encode file: %w", err)
	}
	info, err := os.Stat(outputPath)
	if err != nil {
		return err
	}
	if info.Size() == 0 || info.Size() > transcodeOutputLimit {
		return fmt.Errorf("FFmpeg output size %d exceeds limit %d", info.Size(), transcodeOutputLimit)
	}
	return nil
}

// copyBounded 拷贝至多 limit 字节，超限返回错误（不整读入内存的流式拷贝）。
func copyBounded(dst io.Writer, src io.Reader, limit int64) (int64, error) {
	n, err := io.Copy(dst, io.LimitReader(src, limit+1))
	if err != nil {
		return n, err
	}
	if n > limit {
		return n, fmt.Errorf("audio exceeds %d bytes", limit)
	}
	return n, nil
}

// hashFileBounded 流式计算文件 SHA256，超限失败。
func hashFileBounded(path string, limit int64) (string, int64, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer file.Close()
	h := sha256.New()
	n, err := copyBounded(h, file, limit)
	if err != nil {
		return "", n, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// validateWAVFile 以 ReadAt 分块校验 WAV 头/块结构（不整读入内存），并流式返回 SHA256 与大小。
// 业务口径与 validWAV 一致：RIFF 大小、fmt PCM16 声道/采样率、data 非空偶数。
func validateWAVFile(path string) (sha256Hex string, size int64, err error) {
	file, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return "", 0, err
	}
	size = info.Size()
	invalid := func(reason string) (string, int64, error) {
		return "", size, fmt.Errorf("%w: %s", errInvalidTranscodeSource, reason)
	}
	if size < 44 || size > audioFileLimit {
		return invalid("WAV size out of range")
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return "", size, err
	}
	h := sha256.New()
	if _, err := copyBounded(h, file, audioFileLimit); err != nil {
		return "", size, err
	}
	readAt := func(off int64, buf []byte) bool {
		_, err := file.ReadAt(buf, off)
		return err == nil
	}
	head := make([]byte, 12)
	if !readAt(0, head) || string(head[:4]) != "RIFF" || string(head[8:12]) != "WAVE" ||
		int64(binary.LittleEndian.Uint32(head[4:8]))+8 != size {
		return invalid("WAV RIFF header mismatch")
	}
	formatOK, dataOK := false, false
	for offset := int64(12); offset+8 <= size; {
		var chunkHead [8]byte
		if !readAt(offset, chunkHead[:]) {
			return invalid("WAV chunk header unreadable")
		}
		chunkSize := int64(binary.LittleEndian.Uint32(chunkHead[4:8]))
		start := offset + 8
		if start+chunkSize > size {
			return invalid("WAV chunk exceeds file")
		}
		switch string(chunkHead[:4]) {
		case "fmt ":
			if chunkSize >= 16 {
				var format [16]byte
				if !readAt(start, format[:]) {
					return invalid("WAV fmt chunk unreadable")
				}
				channels := binary.LittleEndian.Uint16(format[2:4])
				formatOK = binary.LittleEndian.Uint16(format[:2]) == 1 &&
					(channels == 1 || channels == 2) &&
					binary.LittleEndian.Uint32(format[4:8]) >= 8000 &&
					binary.LittleEndian.Uint16(format[14:16]) == 16
			}
		case "data":
			dataOK = chunkSize > 0 && chunkSize%2 == 0
		}
		offset = start + chunkSize + chunkSize%2
	}
	if !formatOK || !dataOK {
		return invalid("WAV fmt/data chunk invalid")
	}
	return hex.EncodeToString(h.Sum(nil)), size, nil
}

// validateMP3File 以 ReadAt 逐帧校验 MP3（逻辑与 validMP3 一致），并流式返回 SHA256 与大小；不整读入内存。
func validateMP3File(path string) (string, int64, error) {
	shaHex, size, err := hashFileBounded(path, transcodeOutputLimit)
	if err != nil {
		return "", 0, err
	}
	if size == 0 {
		return "", size, errors.New("empty MP3 output")
	}
	file, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer file.Close()
	readAt := func(off int64, buf []byte) bool {
		_, err := file.ReadAt(buf, off)
		return err == nil
	}
	offset := int64(0)
	var head [4]byte
	if size >= 10 && readAt(0, head[:]) && head[0] == 'I' && head[1] == 'D' && head[2] == '3' {
		var id3 [10]byte
		if !readAt(0, id3[:]) || id3[3] < 2 || id3[3] > 4 || id3[4] == 0xff {
			return "", size, errors.New("invalid ID3 header")
		}
		tagSize := int64(0)
		for _, b := range id3[6:10] {
			if b&0x80 != 0 {
				return "", size, errors.New("invalid ID3 size")
			}
			tagSize = tagSize<<7 | int64(b)
		}
		offset = 10 + tagSize
		if id3[3] == 4 && id3[5]&0x10 != 0 {
			var footer [4]byte
			if !readAt(offset, footer[:]) || string(footer[:]) != "3DI" {
				return "", size, errors.New("invalid ID3 footer")
			}
			offset += 10
		}
		if offset >= size {
			return "", size, errors.New("MP3 has no frames after ID3")
		}
	}
	frames := 0
	for offset < size {
		if size-offset == 128 {
			var tag [3]byte
			if readAt(offset, tag[:]) && string(tag[:]) == "TAG" {
				break
			}
		}
		if !readAt(offset, head[:]) {
			return "", size, errors.New("MP3 frame header unreadable")
		}
		frameSize := int64(mp3FrameSize(head[:]))
		if frameSize == 0 || offset+frameSize > size {
			return "", size, errors.New("invalid MP3 frame size")
		}
		offset += frameSize
		frames++
	}
	if frames == 0 {
		return "", size, errors.New("no MP3 frames")
	}
	return shaHex, size, nil
}

func (m Media) fileFormat() string {
	if m.Format == "mp3" {
		return "mp3"
	}
	return "wav"
}

func (m Media) contentType() string {
	if m.fileFormat() == "mp3" {
		return "audio/mpeg"
	}
	return "audio/wav"
}

func validRecording(format string, data []byte) bool {
	if len(data) > audioFileLimit {
		return false
	}
	if format == "wav" {
		return validWAV(data)
	}
	return format == "mp3" && validMP3(data)
}

var mp3Rates = [...]int{44100, 48000, 32000}
var mp3MPEG1Bitrates = [...]int{0, 32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320}
var mp3MPEG2Bitrates = [...]int{0, 8, 16, 24, 32, 40, 48, 56, 64, 80, 96, 112, 128, 144, 160}

// Validate the length of every Layer III frame, including files with ID3 tags.
func validMP3(data []byte) bool {
	if bytes.HasPrefix(data, []byte("ID3")) {
		if len(data) < 10 || data[3] < 2 || data[3] > 4 || data[4] == 0xff {
			return false
		}
		tagSize := 0
		for _, value := range data[6:10] {
			if value&0x80 != 0 {
				return false
			}
			tagSize = tagSize<<7 | int(value)
		}
		end := 10 + tagSize
		if data[3] == 4 && data[5]&0x10 != 0 {
			if len(data) < end+10 || !bytes.HasPrefix(data[end:], []byte("3DI")) {
				return false
			}
			end += 10
		}
		if end >= len(data) {
			return false
		}
		data = data[end:]
	}
	frames := 0
	for len(data) > 0 {
		if len(data) == 128 && bytes.HasPrefix(data, []byte("TAG")) {
			break
		}
		size := mp3FrameSize(data)
		if size == 0 || size > len(data) {
			return false
		}
		data = data[size:]
		frames++
	}
	return frames > 0
}

func mp3FrameSize(data []byte) int {
	if len(data) < 4 || data[0] != 0xff || data[1]&0xe6 != 0xe2 {
		return 0
	}
	version, bitrate, rate := (data[1]>>3)&3, data[2]>>4, (data[2]>>2)&3
	if version == 1 || bitrate == 0 || bitrate == 15 || rate == 3 {
		return 0
	}
	padding := int((data[2] >> 1) & 1)
	hz := mp3Rates[rate]
	if version == 3 {
		return 144000*mp3MPEG1Bitrates[bitrate]/hz + padding
	}
	hz /= 2
	if version == 0 {
		hz /= 2
	}
	return 72000*mp3MPEG2Bitrates[bitrate]/hz + padding
}
