package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func audioSettingPCM() []byte {
	pcm := append(wave()[:44], make([]byte, 48000)...)
	binary.LittleEndian.PutUint32(pcm[4:], uint32(len(pcm)-8))
	binary.LittleEndian.PutUint32(pcm[40:], uint32(len(pcm)-44))
	return pcm
}

func TestAudioFormatSettingGatesMP3Generation(t *testing.T) {
	s, dir := testStore(t)
	service := newMediaService(s, dir, "", "go")
	service.encode = func(context.Context, []byte) ([]byte, error) { return []byte("stub-mp3"), nil }

	mux := http.NewServeMux()
	service.adminSettingsRoutes(mux)
	server := httptest.NewServer(mux)
	defer server.Close()

	get := func() audioSettingsResponse {
		t.Helper()
		resp, err := server.Client().Get(server.URL + "/api/admin/settings/audio")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Fatalf("GET audio settings status %d", resp.StatusCode)
		}
		var out audioSettingsResponse
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	post := func(format string) (int, audioSettingsResponse) {
		t.Helper()
		body, _ := json.Marshal(map[string]string{"format": format})
		resp, err := server.Client().Post(server.URL+"/api/admin/settings/audio", "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out audioSettingsResponse
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}
	transcodes := func(mediaID string) int {
		t.Helper()
		var n int
		if err := s.QueryRow("SELECT count(*) FROM media_transcodes WHERE media_id=?", mediaID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	save := func(id string) Media {
		t.Helper()
		media, err := service.saveAudio(Media{ID: id, Scope: "shared", Format: "wav", Speed: "normal", Text: "audio setting probe", Source: "tts"}, audioSettingPCM())
		if err != nil {
			t.Fatal(err)
		}
		return media
	}

	// 未配置：跟随缺省 mp3，编码器可用时实际转码，生成后排队转码。
	snap := get()
	if snap.Configured != "" || snap.Format != "mp3" || !snap.EffectiveMP3 || !snap.EncoderAvailable {
		t.Fatalf("default snapshot = %+v", snap)
	}
	if got := save("audio-setting-default"); got.Format != "wav" {
		t.Fatalf("saved format = %s, want wav (transcode is async)", got.Format)
	}
	if n := transcodes("audio-setting-default"); n != 1 {
		t.Fatalf("default transcode jobs = %d, want 1", n)
	}

	// 管理员设 wav：即时生效，新生成不再排队转码。
	if status, snap := post("wav"); status != 200 || snap.Configured != "wav" || snap.Format != "wav" || snap.EffectiveMP3 {
		t.Fatalf("post wav = %d %+v", status, snap)
	}
	save("audio-setting-wav")
	if n := transcodes("audio-setting-wav"); n != 0 {
		t.Fatalf("wav transcode jobs = %d, want 0", n)
	}

	// 非法格式拒绝。
	if status, _ := post("ogg"); status != 400 {
		t.Fatalf("post ogg status = %d, want 400", status)
	}

	// 切回 mp3：恢复转码排队。
	if status, snap := post("mp3"); status != 200 || !snap.EffectiveMP3 {
		t.Fatalf("post mp3 = %d %+v", status, snap)
	}
	save("audio-setting-mp3")
	if n := transcodes("audio-setting-mp3"); n != 1 {
		t.Fatalf("mp3 transcode jobs = %d, want 1", n)
	}

	// 无编码器（模拟 Windows 未装 ffmpeg）：配置仍为 mp3，但回退 wav、不排队。
	service.encode = nil
	if snap := get(); snap.Format != "mp3" || snap.EffectiveMP3 || snap.EncoderAvailable {
		t.Fatalf("no-encoder snapshot = %+v", snap)
	}
	save("audio-setting-noencoder")
	if n := transcodes("audio-setting-noencoder"); n != 0 {
		t.Fatalf("no-encoder transcode jobs = %d, want 0", n)
	}
}
