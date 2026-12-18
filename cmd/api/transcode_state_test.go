package main

import (
	"context"
	"encoding/binary"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// testMP3Frame 造一帧合法 MPEG1 Layer III（128kbps/44100），帧长 417 字节。
func testMP3Frame() []byte {
	data := make([]byte, 417)
	data[0], data[1], data[2], data[3] = 0xff, 0xfb, 0x90, 0x00
	return data
}

type transcodeRowState struct {
	attempts  int
	lastError string
	nextDue   int64
	due       int64
	state     string
}

func loadTranscodeRow(t *testing.T, s *store, mediaID, wavSHA string) transcodeRowState {
	t.Helper()
	var row transcodeRowState
	err := s.QueryRow("SELECT attempts,last_error,next_due,due,state FROM media_transcodes WHERE media_id=? AND wav_sha256=?",
		mediaID, wavSHA).Scan(&row.attempts, &row.lastError, &row.nextDue, &row.due, &row.state)
	if err != nil {
		t.Fatalf("load transcode row: %v", err)
	}
	return row
}

func transcodeFixture(t *testing.T, enc mp3FileEncoder) (*store, *mediaService, Media, Media) {
	t.Helper()
	s, dir := testStore(t)
	service := newMediaService(s, dir, "", "go")
	service.encodeFileFn = enc
	media, err := service.resolve("transcode state example", "normal", true)
	if err != nil {
		t.Fatal(err)
	}
	wav, err := service.saveAudio(media, wave())
	if err != nil {
		t.Fatal(err)
	}
	return s, service, media, wav
}

func TestTranscodeBackoffSequenceAndPermanentFailure(t *testing.T) {
	calls := 0
	s, service, media, wav := transcodeFixture(t, func(ctx context.Context, input, output string) error {
		calls++
		return errors.New("test encoder failure")
	})
	trigger := time.Now().Add(3 * time.Second)
	wantBackoff := []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute, 60 * time.Minute}
	for i, backoff := range wantBackoff {
		before := time.Now()
		if err := service.runTranscodeTask(context.Background(), trigger); err == nil {
			t.Fatal("encoder failure lost")
		}
		after := time.Now()
		row := loadTranscodeRow(t, s, media.ID, wav.SHA256)
		if row.attempts != i+1 {
			t.Fatalf("attempt %d: attempts=%d", i+1, row.attempts)
		}
		if row.state != "pending" {
			t.Fatalf("attempt %d: state=%q, want pending", i+1, row.state)
		}
		if !strings.Contains(row.lastError, "test encoder failure") {
			t.Fatalf("attempt %d: last_error=%q", i+1, row.lastError)
		}
		gotDue := time.UnixMilli(row.nextDue)
		// next_due 以毫秒存库，比较在毫秒粒度进行（允许 1ms 截断）。
		if row.nextDue < before.Add(backoff).UnixMilli()-1 || row.nextDue > after.Add(backoff).UnixMilli() {
			t.Fatalf("attempt %d: next_due=%v, want within [%v,%v]", i+1, gotDue, before.Add(backoff), after.Add(backoff))
		}
		if row.due != row.nextDue {
			t.Fatalf("attempt %d: due=%d next_due=%d must mirror", i+1, row.due, row.nextDue)
		}
		// next_due 之前重复触发不得再调 encoder。
		if err := service.runTranscodeTask(context.Background(), trigger); err != nil || calls != i+1 {
			t.Fatalf("attempt %d retry before due: calls=%d err=%v", i+1, calls, err)
		}
		trigger = gotDue
	}
	// 第 5 次失败 -> permanent_failed，之后永不自动重试。
	if err := service.runTranscodeTask(context.Background(), trigger); err == nil {
		t.Fatal("5th encoder failure lost")
	}
	row := loadTranscodeRow(t, s, media.ID, wav.SHA256)
	if row.attempts != 5 || row.state != "permanent_failed" {
		t.Fatalf("after 5 failures: %+v", row)
	}
	if err := service.runTranscodeTask(context.Background(), time.Now().Add(365*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if calls != 5 {
		t.Fatalf("permanent_failed job retried automatically: calls=%d", calls)
	}
	// WAV 仍保留可播。
	if !service.verifiedRecording(wav) {
		t.Fatal("WAV discarded after permanent transcode failure")
	}
}

func TestTranscodeBadWAVPermanentImmediately(t *testing.T) {
	calls := 0
	s, service, media, wav := transcodeFixture(t, func(ctx context.Context, input, output string) error {
		calls++
		return errors.New("encoder must not run for bad WAV")
	})
	// 同尺寸覆写破坏 WAV（头与哈希均无效）。
	garbage := []byte(strings.Repeat("X", len(wave())))
	if err := os.WriteFile(service.filename(wav), garbage, 0600); err != nil {
		t.Fatal(err)
	}
	if err := service.runTranscodeTask(context.Background(), time.Now().Add(3*time.Second)); err == nil {
		t.Fatal("bad WAV failure lost")
	}
	if calls != 0 {
		t.Fatalf("bad WAV reached encoder %d times", calls)
	}
	row := loadTranscodeRow(t, s, media.ID, wav.SHA256)
	if row.state != "permanent_failed" || row.attempts != 1 {
		t.Fatalf("bad WAV row: %+v", row)
	}
	if err := service.runTranscodeTask(context.Background(), time.Now().Add(365*24*time.Hour)); err != nil || calls != 0 {
		t.Fatalf("bad WAV retried: calls=%d err=%v", calls, err)
	}
}

func TestTranscodeManualRetryResetsAttempts(t *testing.T) {
	calls := 0
	s, service, media, wav := transcodeFixture(t, func(ctx context.Context, input, output string) error {
		calls++
		return errors.New("still failing")
	})
	// 先打到永久失败。
	for i := 0; i < 5; i++ {
		_ = service.runTranscodeTask(context.Background(), time.Now().Add(24*time.Hour))
		row := loadTranscodeRow(t, s, media.ID, wav.SHA256)
		if row.state == "pending" {
			// 推进到下次到期时间再失败（确定性，无 sleep）。
			_ = service.runTranscodeTask(context.Background(), time.UnixMilli(row.nextDue))
		}
	}
	row := loadTranscodeRow(t, s, media.ID, wav.SHA256)
	if row.state != "permanent_failed" {
		t.Fatalf("precondition permanent_failed expected, got %+v calls=%d", row, calls)
	}
	callsAtPermanent := calls
	// 管理员端点重置。
	mux := http.NewServeMux()
	service.transcodeAdminRoutes(mux)
	req := httptest.NewRequest("POST", "/api/admin/media/transcodes/"+media.ID+"/retry?wav="+wav.SHA256, nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req.WithContext(context.WithValue(req.Context(), adminContextKey{}, &PlatformAdmin{ID: "admin-1"})))
	if rec.Code != http.StatusOK {
		t.Fatalf("admin retry status=%d body=%s", rec.Code, rec.Body.String())
	}
	row = loadTranscodeRow(t, s, media.ID, wav.SHA256)
	if row.attempts != 0 || row.state != "pending" || row.lastError != "" {
		t.Fatalf("after manual retry: %+v", row)
	}
	// 重置后可再次被 worker 领取（encoder 仍失败则从 1 计数）。
	if err := service.runTranscodeTask(context.Background(), time.Now().Add(time.Second)); err == nil {
		t.Fatal("post-reset failure lost")
	}
	if calls != callsAtPermanent+1 {
		t.Fatalf("post-reset encoder calls=%d, want %d", calls, callsAtPermanent+1)
	}
	row = loadTranscodeRow(t, s, media.ID, wav.SHA256)
	if row.attempts != 1 || row.state != "pending" {
		t.Fatalf("post-reset row: %+v", row)
	}
	// 无管理员上下文拒绝。
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/admin/media/transcodes/"+media.ID+"/retry", nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("non-admin retry status=%d, want 403", rec.Code)
	}
}

func TestTranscodeSuccessViaEncodeFileAndRetired(t *testing.T) {
	calls := 0
	var gotInput string
	s, service, media, wav := transcodeFixture(t, func(ctx context.Context, input, output string) error {
		calls++
		gotInput = input
		if _, err := os.Stat(input); err != nil {
			return err
		}
		return os.WriteFile(output, testMP3Frame(), 0600)
	})
	if err := service.runTranscodeTask(context.Background(), time.Now().Add(3*time.Second)); err != nil {
		t.Fatal(err)
	}
	if calls != 1 || gotInput != service.filename(wav) {
		t.Fatalf("encodeFile input=%q calls=%d", gotInput, calls)
	}
	var mp3 Media
	if err := s.get("media", media.ID, &mp3); err != nil || mp3.Format != "mp3" || mp3.SHA256 == wav.SHA256 {
		t.Fatalf("transcoded media: %+v %v", mp3, err)
	}
	if !service.verifiedRecording(mp3) {
		t.Fatal("installed MP3 not verifiable")
	}
	row := loadTranscodeRow(t, s, media.ID, wav.SHA256)
	if row.state != "retired" {
		t.Fatalf("row after success: %+v", row)
	}
}

func TestEncodeFileTimeoutCountsAsFailure(t *testing.T) {
	old := encodeFileTimeout
	encodeFileTimeout = 30 * time.Millisecond
	defer func() { encodeFileTimeout = old }()
	s, service, media, wav := transcodeFixture(t, func(ctx context.Context, input, output string) error {
		<-ctx.Done()
		return ctx.Err()
	})
	if err := service.runTranscodeTask(context.Background(), time.Now().Add(3*time.Second)); err == nil {
		t.Fatal("encode timeout lost")
	}
	row := loadTranscodeRow(t, s, media.ID, wav.SHA256)
	if row.attempts != 1 || row.state != "pending" {
		t.Fatalf("timeout row: %+v", row)
	}
}

func TestTranscodeOutputOverLimitFailsWithoutInstall(t *testing.T) {
	old := transcodeOutputLimit
	transcodeOutputLimit = 100
	defer func() { transcodeOutputLimit = old }()
	s, service, media, wav := transcodeFixture(t, func(ctx context.Context, input, output string) error {
		return os.WriteFile(output, testMP3Frame(), 0600) // 417 字节 > 100 上限
	})
	if err := service.runTranscodeTask(context.Background(), time.Now().Add(3*time.Second)); err == nil {
		t.Fatal("oversized output failure lost")
	}
	row := loadTranscodeRow(t, s, media.ID, wav.SHA256)
	if row.attempts != 1 || row.state != "pending" {
		t.Fatalf("oversized row: %+v", row)
	}
	var current Media
	if err := s.get("media", media.ID, &current); err != nil || current.Format != "wav" {
		t.Fatalf("oversized output installed over WAV: %+v %v", current, err)
	}
}

func TestEncodeMP3FileWithRealFFmpeg(t *testing.T) {
	enc, err := findMP3FileEncoder(context.Background(), "ffmpeg")
	if err != nil {
		t.Skipf("optional MP3 file encoder unavailable: %v", err)
	}
	dir := t.TempDir()
	pcm := append(wave()[:44], make([]byte, 48000)...)
	binary.LittleEndian.PutUint32(pcm[4:], uint32(len(pcm)-8))
	binary.LittleEndian.PutUint32(pcm[40:], uint32(len(pcm)-44))
	input := dir + "/in.wav"
	output := dir + "/out.mp3"
	if err := os.WriteFile(input, pcm, 0600); err != nil {
		t.Fatal(err)
	}
	if err := enc(context.Background(), input, output); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(output)
	if err != nil || !validRecording("mp3", data) {
		t.Fatalf("real ffmpeg file output invalid: %d bytes, %v", len(data), err)
	}
	shaHex, size, err := validateMP3File(output)
	if err != nil || size != int64(len(data)) || shaHex == "" {
		t.Fatalf("validateMP3File: sha=%q size=%d err=%v", shaHex, size, err)
	}
}

func TestTranscodeMigration0005ColumnsAndReopen(t *testing.T) {
	s, _ := testStore(t)
	cols := map[string]bool{}
	rows, err := s.Query("PRAGMA table_info(media_transcodes)")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, typ string
		var notNull, pk int
		var dflt any
		if err := rows.Scan(&cid, &name, &typ, &notNull, &dflt, &pk); err != nil {
			t.Fatal(err)
		}
		cols[name] = true
	}
	for _, want := range []string{"attempts", "last_error", "next_due", "state"} {
		if !cols[want] {
			t.Fatalf("media_transcodes missing column %q (cols=%v)", want, cols)
		}
	}
	var version int
	if err := s.QueryRow("SELECT version FROM schema_migrations WHERE version=5").Scan(&version); err != nil {
		t.Fatalf("migration 0005 not registered: %v", err)
	}
}
