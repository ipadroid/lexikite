package main

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
)

func normalizedMediaText(text string) string { return strings.Join(strings.Fields(text), " ") }

func sharedMediaID(text, speed, provider string) string {
	return mediaID("shared-tts-v1\n"+provider+"\n"+engineMediaText(text, provider), speed)
}
func engineMediaText(text, provider string) string {
	if provider == "go" {
		return "go-sherpa-1.13.8\n" + text
	}
	return text
}
func legacyMediaID(text, speed, provider string) string {
	return mediaID(engineMediaText(text, provider), speed)
}
func uploadMediaID(owner, text, speed string) string {
	// Uploads belong to a user and text, independently of the selected TTS engine.
	body, _ := json.Marshal([]string{"private-upload-v1", owner, normalizedMediaText(text), speed})
	hash := sha256.Sum256(body)
	return hex.EncodeToString(hash[:])
}
func (s *mediaService) canonicalID(id string) string {
	var canonical string
	if s.store.QueryRow("SELECT media_id FROM media_aliases WHERE id=?", id).Scan(&canonical) == nil {
		return canonical
	}
	return id
}

func (s *mediaService) override(owner, text, speed string) (Media, bool, error) {
	text = normalizedMediaText(text)
	var id string
	err := s.store.QueryRow("SELECT media_id FROM media_overrides WHERE user_id=? AND text=? AND speed=?", owner, text, speed).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		// Also recognize recordings claimed from the pre-account database after startup.
		err = s.store.QueryRow(`SELECT m.id FROM media m JOIN media_access a ON a.media_id=m.id
 WHERE a.user_id=? AND json_extract(m.body,'$.source')='upload' AND json_extract(m.body,'$.text')=?
 AND json_extract(m.body,'$.speed')=? ORDER BY m.rowid DESC LIMIT 1`, owner, text, speed).Scan(&id)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return Media{}, false, nil
	}
	if err != nil {
		return Media{}, false, err
	}
	var media Media
	if err := s.store.get("media", id, &media); err != nil {
		return Media{}, false, err
	}
	media.Scope = "personal"
	if _, err := os.Stat(s.filename(media)); err != nil {
		media.Status, media.Error = "failed", "上传录音文件缺失，请重新上传"
	}
	return media, true, nil
}

func (s *mediaService) saveUpload(owner, text, speed string, data []byte) (Media, error) {
	// 方案 A：上传只产生正常速条目（override 键恒 normal），不删存量 slow 上传记录。
	speed = normalizedMediaSpeed(speed)
	var previous Media
	id := uploadMediaID(owner, text, speed)
	err := s.store.get("media", id, &previous)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return Media{}, err
	}
	format := "mp3"
	if len(data) >= 4 && string(data[:4]) == "RIFF" {
		format = "wav"
	}
	media, err := s.writeRecording(Media{ID: id, Scope: "personal", Text: normalizedMediaText(text), Speed: speed, Voice: "手动录音", Source: "upload", Format: format}, data)
	if err != nil {
		return media, err
	}
	tx, err := s.store.Begin()
	if err != nil {
		return media, err
	}
	defer tx.Rollback()
	body, err := json.Marshal(media)
	if err != nil {
		return media, err
	}
	if _, err := tx.Exec("INSERT INTO media(id,body) VALUES(?,?) ON CONFLICT(id) DO UPDATE SET body=excluded.body", id, string(body)); err != nil {
		return media, err
	}
	if _, err := tx.Exec(`INSERT INTO media_overrides(user_id,text,speed,media_id) VALUES(?,?,?,?)
 ON CONFLICT(user_id,text,speed) DO UPDATE SET media_id=excluded.media_id`, owner, media.Text, speed, id); err != nil {
		return media, err
	}
	if previous.SHA256 != "" && previous.SHA256 != media.SHA256 {
		if _, err := tx.Exec("INSERT OR IGNORE INTO media_file_gc(filename) VALUES(?)", filepath.Base(s.filename(previous))); err != nil {
			return media, err
		}
	}
	if err := tx.Commit(); err != nil {
		return media, err
	}
	if err := s.cleanupRetiredAudio(); err != nil {
		log.Printf("Retired audio cleanup deferred: %v", err)
	}
	return media, nil
}

// The list contains only the caller's grants, with a personal upload taking priority.
func (s *mediaService) effectiveMedia(items []json.RawMessage) []Media {
	result := []Media{}
	positions := map[string]int{}
	rank := func(m Media) int {
		if m.Source == "upload" {
			return 3
		}
		if m.Scope == "shared" && m.Source == "kokoro-"+s.provider {
			return 2
		}
		return 1
	}
	for _, raw := range items {
		var media Media
		if json.Unmarshal(raw, &media) != nil {
			continue
		}
		key := media.Speed + ":" + normalizedMediaText(media.Text)
		if i, exists := positions[key]; exists {
			if rank(media) >= rank(result[i]) {
				result[i] = media
			}
		} else {
			positions[key] = len(result)
			result = append(result, media)
		}
	}
	return result
}

// Startup migration is resumable: create the verified replacement before committing
// aliases and grants, then remove retired TTS files through a persistent cleanup queue.
func (s *mediaService) migrateSharedAudio() error {
	records, err := s.store.list("media")
	if err != nil {
		return err
	}
	access := map[string][]string{}
	rows, err := s.store.Query("SELECT user_id,media_id FROM media_access ORDER BY user_id")
	if err != nil {
		return err
	}
	for rows.Next() {
		var owner, id string
		if err := rows.Scan(&owner, &id); err != nil {
			rows.Close()
			return err
		}
		access[id] = append(access[id], owner)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	all := map[string]Media{}
	groups := map[string][]Media{}
	uploads := []Media{}
	for _, raw := range records {
		var m Media
		if err := json.Unmarshal(raw, &m); err != nil {
			return err
		}
		all[m.ID] = m
		if m.Source == "upload" {
			if len(access[m.ID]) > 0 {
				uploads = append(uploads, m)
			}
			continue
		}
		provider := ""
		switch m.Source {
		case "kokoro-go":
			provider = "go"
		case "kokoro-python", "kokoro":
			provider = "python"
		default:
			continue
		}
		canonical := sharedMediaID(m.Text, m.Speed, provider)
		if m.ID == canonical {
			continue
		}
		// Only reuse a known engine/configuration. Unknown historical versions stay intact.
		known := m.ID == legacyMediaID(m.Text, m.Speed, provider)
		for _, owner := range access[m.ID] {
			known = known || m.ID == legacyMediaID("account:"+owner+"\n"+m.Text, m.Speed, provider)
		}
		if known {
			m.Source = "kokoro-" + provider
			groups[canonical] = append(groups[canonical], m)
		}
	}
	tx, err := s.store.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	put := func(m Media) error {
		body, err := json.Marshal(m)
		if err != nil {
			return err
		}
		_, err = tx.Exec("INSERT INTO media(id,body) VALUES(?,?) ON CONFLICT(id) DO UPDATE SET body=excluded.body", m.ID, string(body))
		return err
	}
	for _, uploaded := range uploads {
		uploaded.Scope = "personal"
		if err := put(uploaded); err != nil {
			return err
		}
		for _, owner := range access[uploaded.ID] {
			if _, err := tx.Exec(`INSERT INTO media_overrides(user_id,text,speed,media_id) VALUES(?,?,?,?)
 ON CONFLICT(user_id,text,speed) DO UPDATE SET media_id=excluded.media_id`, owner, normalizedMediaText(uploaded.Text), uploaded.Speed, uploaded.ID); err != nil {
				return err
			}
		}
	}
	merged := 0
	for id, legacy := range groups {
		chosen, exists := all[id]
		valid := exists && s.verifiedRecording(chosen)
		if !valid {
			for _, candidate := range legacy {
				if s.verifiedRecording(candidate) {
					chosen, valid = candidate, true
					break
				}
			}
		}
		if !valid {
			chosen = legacy[0]
			chosen.Status, chosen.Error = "failed", "录音需要重新准备"
			chosen.SHA256, chosen.URL, chosen.Bytes = "", "", 0
		}
		oldFilename := s.filename(chosen)
		chosen.ID, chosen.Scope = id, "shared"
		if valid {
			chosen.URL = "/api/media/" + id + "/file?rev=" + chosen.SHA256
			if oldFilename != s.filename(chosen) {
				if err := os.Link(oldFilename, s.filename(chosen)); err != nil {
					// A previous interrupted migration may already have created this file.
					if !s.verifiedRecording(chosen) {
						data, err := os.ReadFile(oldFilename)
						if err != nil {
							return err
						}
						if err := os.WriteFile(s.filename(chosen)+".part", data, 0600); err != nil {
							return err
						}
						if err := os.Rename(s.filename(chosen)+".part", s.filename(chosen)); err != nil {
							return err
						}
					}
				}
			}
		}
		if err := put(chosen); err != nil {
			return err
		}
		for _, old := range legacy {
			if _, err := tx.Exec("INSERT OR IGNORE INTO media_access(user_id,media_id) SELECT user_id,? FROM media_access WHERE media_id=?", id, old.ID); err != nil {
				return err
			}
			if _, err := tx.Exec("INSERT INTO media_aliases(id,media_id) VALUES(?,?) ON CONFLICT(id) DO UPDATE SET media_id=excluded.media_id", old.ID, id); err != nil {
				return err
			}
			if _, err := tx.Exec("UPDATE media_aliases SET media_id=? WHERE media_id=?", id, old.ID); err != nil {
				return err
			}
			if _, err := tx.Exec("DELETE FROM media_access WHERE media_id=?", old.ID); err != nil {
				return err
			}
			if _, err := tx.Exec("DELETE FROM media WHERE id=?", old.ID); err != nil {
				return err
			}
			if old.SHA256 != "" {
				if _, err := tx.Exec("INSERT OR IGNORE INTO media_file_gc(filename) VALUES(?)", filepath.Base(s.filename(old))); err != nil {
					return err
				}
			}
			merged++
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if merged > 0 {
		log.Printf("Audio sharing migration: merged %d legacy resources into %d shared resources", merged, len(groups))
	}
	return s.cleanupRetiredAudio()
}

func (s *mediaService) verifiedRecording(m Media) bool {
	if m.Status != "ready" || m.SHA256 == "" || m.Bytes <= 0 || m.Bytes > audioFileLimit {
		return false
	}
	info, err := os.Stat(s.filename(m))
	if err != nil || info.Size() != int64(m.Bytes) {
		return false
	}
	data, err := os.ReadFile(s.filename(m))
	if err != nil || !validRecording(m.fileFormat(), data) {
		return false
	}
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:]) == m.SHA256
}

func (s *mediaService) cleanupRetiredAudio() error {
	rows, err := s.store.Query("SELECT filename FROM media_file_gc")
	if err != nil {
		return err
	}
	files := []string{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			return err
		}
		files = append(files, name)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, name := range files {
		if name != filepath.Base(name) || (filepath.Ext(name) != ".wav" && filepath.Ext(name) != ".mp3") {
			return fmt.Errorf("invalid retired recording filename")
		}
		var references int
		if err := s.store.QueryRow(`SELECT count(*) FROM media WHERE id || '-' || json_extract(body,'$.sha256') ||
CASE json_extract(body,'$.format') WHEN 'mp3' THEN '.mp3' ELSE '.wav' END=?`, name).Scan(&references); err != nil {
			return err
		}
		if references == 0 {
			if err := os.Remove(filepath.Join(s.directory, "audio", name)); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		if _, err := s.store.Exec("DELETE FROM media_file_gc WHERE filename=?", name); err != nil {
			return err
		}
	}
	return nil
}
