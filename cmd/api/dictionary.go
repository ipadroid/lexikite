package main

import (
	"context"
	"database/sql"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

type DictionaryEntry struct {
	Word       string `json:"word"`
	IPA        string `json:"ipa"`
	Meaning    string `json:"meaning"`
	Definition string `json:"definition,omitempty"`
	Found      bool   `json:"found"`
	Source     string `json:"source"`
}
type DictionaryResult struct {
	Text      string            `json:"text"`
	Entries   []DictionaryEntry `json:"entries"`
	Installed bool              `json:"installed"`
}
type dictionary struct{ *sql.DB }

var dictionaryWords = regexp.MustCompile(`[A-Za-z]+(?:['’-][A-Za-z]+)*`)

func dictionaryKey(text string) string {
	return strings.ToLower(strings.ReplaceAll(strings.TrimSpace(text), "’", "'"))
}
func openDictionary(directory string) (*dictionary, error) {
	filename := filepath.Join(directory, "ecdict.csv")
	info, err := os.Stat(filename)
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", filepath.Join(directory, "dictionary.db"))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(2)
	success := false
	defer func() {
		if !success {
			db.Close()
		}
	}()
	if _, err = db.Exec(`PRAGMA journal_mode=WAL; CREATE TABLE IF NOT EXISTS entries(word TEXT PRIMARY KEY,ipa TEXT NOT NULL,meaning TEXT NOT NULL,definition TEXT NOT NULL); CREATE TABLE IF NOT EXISTS metadata(id TEXT PRIMARY KEY,value TEXT);`); err != nil {
		return nil, err
	}
	version := fmt.Sprintf("%d:%d", info.Size(), info.ModTime().UnixNano())
	var previous string
	_ = db.QueryRow("SELECT value FROM metadata WHERE id='csv'").Scan(&previous)
	if previous != version {
		if err = importDictionary(db, filename, version); err != nil {
			return nil, err
		}
	}
	success = true
	return &dictionary{db}, nil
}
func importDictionary(db *sql.DB, filename, version string) error {
	file, err := os.Open(filename)
	if err != nil {
		return err
	}
	defer file.Close()
	reader := csv.NewReader(file)
	reader.FieldsPerRecord = -1
	headers, err := reader.Read()
	if err != nil {
		return err
	}
	columns := map[string]int{}
	for i, h := range headers {
		columns[strings.TrimPrefix(h, "\ufeff")] = i
	}
	for _, h := range []string{"word", "phonetic", "translation", "definition"} {
		if _, ok := columns[h]; !ok {
			return fmt.Errorf("missing dictionary column %s", h)
		}
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec("DELETE FROM entries"); err != nil {
		return err
	}
	insert, err := tx.Prepare("INSERT OR IGNORE INTO entries(word,ipa,meaning,definition) VALUES(?,?,?,?)")
	if err != nil {
		return err
	}
	defer insert.Close()
	count := 0
	for {
		row, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		get := func(name string) string {
			index := columns[name]
			if index >= len(row) {
				return ""
			}
			return strings.ReplaceAll(row[index], `\n`, "\n")
		}
		word := dictionaryKey(get("word"))
		if word == "" {
			continue
		}
		if _, err = insert.Exec(word, get("phonetic"), get("translation"), get("definition")); err != nil {
			return err
		}
		count++
	}
	if count == 0 {
		return errors.New("dictionary is empty")
	}
	if _, err = tx.Exec("INSERT OR REPLACE INTO metadata(id,value) VALUES('csv',?)", version); err != nil {
		return err
	}
	return tx.Commit()
}
func (d *dictionary) lookup(text string) (DictionaryResult, error) {
	result := DictionaryResult{Text: text, Entries: []DictionaryEntry{}, Installed: d != nil}
	seen := map[string]bool{}
	// A dictionary may also contain an exact phrase. Prefer it over separate words.
	words := dictionaryWords.FindAllString(text, -1)
	if d != nil && len(words) > 1 {
		var e DictionaryEntry
		e.Word = text
		err := d.QueryRow("SELECT ipa,meaning,definition FROM entries WHERE word=?", dictionaryKey(strings.Trim(text, " .!?\""))).Scan(&e.IPA, &e.Meaning, &e.Definition)
		if err == nil {
			e.Found = true
			e.Source = "ECDICT"
			result.Entries = append(result.Entries, e)
			return result, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return result, err
		}
	}
	for _, word := range words {
		key := dictionaryKey(word)
		if seen[key] {
			continue
		}
		seen[key] = true
		e := DictionaryEntry{Word: word, Source: "ECDICT"}
		if d != nil {
			err := d.QueryRow("SELECT ipa,meaning,definition FROM entries WHERE word=?", key).Scan(&e.IPA, &e.Meaning, &e.Definition)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return result, err
			}
			e.Found = err == nil
		}
		result.Entries = append(result.Entries, e)
	}
	return result, nil
}

func (d *dictionary) phonetics(ctx context.Context, keys []string) (map[string]string, error) {
	found := make(map[string]string, len(keys))
	if d == nil {
		return found, nil
	}
	for batch := range slices.Chunk(keys, 250) {
		args := make([]any, len(batch))
		for i, key := range batch {
			args[i] = key
		}
		query := "SELECT word,ipa FROM entries WHERE word IN (" + strings.Repeat("?,", len(batch)-1) + "?)"
		rows, err := d.QueryContext(ctx, query, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var word, ipa string
			if err := rows.Scan(&word, &ipa); err != nil {
				rows.Close()
				return nil, err
			}
			ipa = strings.TrimSpace(ipa)
			ipa = strings.TrimSpace(strings.TrimLeft(strings.TrimRight(ipa, "/]"), "/["))
			if ipa != "" && utf8.RuneCountInString(ipa) <= 298 {
				found[word] = "/" + ipa + "/"
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	return found, nil
}

func (d *dictionary) routes(mux *http.ServeMux, prefix string) {
	mux.HandleFunc("GET "+prefix+"/dictionary", func(w http.ResponseWriter, r *http.Request) {
		text := strings.TrimSpace(r.URL.Query().Get("text"))
		if len([]rune(text)) > 300 || len(dictionaryWords.FindAllString(text, -1)) == 0 {
			http.Error(w, "请选择不超过300字符的英文", 400)
			return
		}
		result, err := d.lookup(text)
		if err != nil {
			http.Error(w, "本地词典读取失败", 500)
			return
		}
		writeJSON(w, 200, result)
	})
}
