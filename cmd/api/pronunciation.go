package main

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"
	"time"
)

// AudioAsset describes one pronunciation independently of its provider. This
// lets curated files, uploaded recordings, and generated TTS share one contract.
type AudioAsset struct {
	Word        string `json:"word"`
	IPA         string `json:"ipa"`
	Accent      string `json:"accent"`
	AudioURL    string `json:"audioUrl"`
	Provider    string `json:"provider"`
	Speaker     string `json:"speaker,omitempty"`
	License     string `json:"license,omitempty"`
	Attribution string `json:"attribution,omitempty"`
	SourceURL   string `json:"sourceUrl,omitempty"`
}

type pronunciationProvider interface {
	Resolve(context.Context, string, string) (AudioAsset, error)
}

type wiktionaryProvider struct{ client *http.Client }

var audioTemplate = regexp.MustCompile(`(?i)\{\{audio\|en\|([^|}\n]+)(?:\|a=([^|}\n]+))?`)
var ipaTemplate = regexp.MustCompile(`\{\{IPA\|en\|([^|}\n]+)`)
var htmlTag = regexp.MustCompile(`<[^>]*>`)

func (p wiktionaryProvider) Resolve(ctx context.Context, word, accent string) (AudioAsset, error) {
	apiURL := "https://en.wiktionary.org/w/api.php?action=parse&prop=wikitext&format=json&page=" + url.QueryEscape(word)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return AudioAsset{}, err
	}
	req.Header.Set("User-Agent", "WordyLocal/0.1 (offline English flashcards)")
	resp, err := p.client.Do(req)
	if err != nil {
		return AudioAsset{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return AudioAsset{}, fmt.Errorf("wiktionary returned %s", resp.Status)
	}
	var payload struct {
		Parse struct {
			Title    string `json:"title"`
			Wikitext struct {
				Text string `json:"*"`
			} `json:"wikitext"`
		} `json:"parse"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&payload); err != nil {
		return AudioAsset{}, err
	}
	wikitext := payload.Parse.Wikitext.Text
	assets := audioTemplate.FindAllStringSubmatch(wikitext, -1)
	if len(assets) == 0 {
		return AudioAsset{}, fmt.Errorf("no English audio found")
	}
	wanted := "GA"
	wantedFilePrefix := "en-us-"
	if strings.EqualFold(accent, "uk") || strings.EqualFold(accent, "gb") {
		wanted = "SSB"
		wantedFilePrefix = "en-uk-"
	}
	var chosen []string
	for _, candidate := range assets {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(candidate[1])), wantedFilePrefix) {
			chosen = candidate
			break
		}
	}
	if chosen == nil {
		for _, candidate := range assets {
			if strings.EqualFold(candidate[2], wanted) {
				chosen = candidate
				break
			}
		}
	}
	if chosen == nil {
		return AudioAsset{}, fmt.Errorf("no %s English audio found", strings.ToLower(strings.TrimSuffix(wantedFilePrefix, "-")))
	}
	ipa := ""
	if matches := ipaTemplate.FindAllStringSubmatch(wikitext, -1); len(matches) > 0 {
		ipa = strings.Trim(matches[0][1], "/[] ")
	}
	filename := strings.TrimSpace(chosen[1])
	license, artist, speaker := p.commonsAttribution(ctx, filename)
	return AudioAsset{Word: payload.Parse.Title, IPA: ipa, Accent: wanted, AudioURL: "/api/audio?file=" + url.QueryEscape(filename), Provider: "wiktionary", Speaker: speaker, License: license, Attribution: artist, SourceURL: "https://commons.wikimedia.org/wiki/File:" + url.PathEscape(filename)}, nil
}

func (p wiktionaryProvider) commonsAttribution(ctx context.Context, filename string) (string, string, string) {
	apiURL := "https://commons.wikimedia.org/w/api.php?action=query&titles=" + url.QueryEscape("File:"+filename) + "&prop=imageinfo&iiprop=extmetadata&format=json"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return "See Wikimedia Commons file page", "Wikimedia Commons contributor", ""
	}
	req.Header.Set("User-Agent", "WordyLocal/0.1 (offline English flashcards)")
	resp, err := p.client.Do(req)
	if err != nil {
		return "See Wikimedia Commons file page", "Wikimedia Commons contributor", ""
	}
	defer resp.Body.Close()
	var payload struct {
		Query struct {
			Pages map[string]struct {
				ImageInfo []struct {
					ExtMetadata map[string]json.RawMessage `json:"extmetadata"`
				} `json:"imageinfo"`
			} `json:"pages"`
		} `json:"query"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&payload) != nil {
		return "See Wikimedia Commons file page", "Wikimedia Commons contributor", ""
	}
	for _, page := range payload.Query.Pages {
		if len(page.ImageInfo) == 0 {
			continue
		}
		metadata := page.ImageInfo[0].ExtMetadata
		license, artist := "See Wikimedia Commons file page", "Wikimedia Commons contributor"
		if item, ok := metadata["LicenseShortName"]; ok {
			license = metadataValue(item, license)
		}
		speaker := ""
		if item, ok := metadata["Artist"]; ok {
			artist = strings.TrimSpace(html.UnescapeString(htmlTag.ReplaceAllString(metadataValue(item, artist), "")))
			for _, line := range strings.Split(artist, "\n") {
				line = strings.TrimSpace(line)
				if strings.HasPrefix(strings.ToLower(line), "speaker:") {
					speaker = strings.TrimSpace(strings.TrimPrefix(line, "Speaker:"))
					if speaker == line {
						speaker = strings.TrimSpace(strings.TrimPrefix(line, "speaker:"))
					}
					break
				}
			}
			if speaker == "" {
				speaker = artist
			}
		}
		return license, artist, speaker
	}
	return "See Wikimedia Commons file page", "Wikimedia Commons contributor", ""
}

func metadataValue(raw json.RawMessage, fallback string) string {
	var item struct {
		Value string `json:"value"`
	}
	if json.Unmarshal(raw, &item) != nil || item.Value == "" {
		return fallback
	}
	return item.Value
}

func pronunciationHandler(provider pronunciationProvider) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		word := strings.TrimSpace(r.URL.Query().Get("word"))
		accent := strings.TrimSpace(r.URL.Query().Get("accent"))
		if word == "" || len(word) > 80 {
			http.Error(w, "word is required", http.StatusBadRequest)
			return
		}
		asset, err := provider.Resolve(r.Context(), word, accent)
		if err != nil {
			http.Error(w, "pronunciation not found", http.StatusNotFound)
			return
		}
		w.Header().Set("Cache-Control", "private, no-store")
		writeJSON(w, http.StatusOK, asset)
	}
}

func audioHandler(client *http.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		filename := path.Base(strings.TrimSpace(r.URL.Query().Get("file")))
		if filename == "." || filename == "/" || len(filename) > 255 || strings.Contains(filename, "..") {
			http.Error(w, "invalid file", http.StatusBadRequest)
			return
		}
		contentType := map[string]string{".ogg": "audio/ogg", ".wav": "audio/wav", ".mp3": "audio/mpeg"}[strings.ToLower(path.Ext(filename))]
		if contentType == "" {
			http.Error(w, "only audio files are allowed", 400)
			return
		}
		target := "https://commons.wikimedia.org/wiki/Special:Redirect/file/" + url.PathEscape(filename)
		req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, target, nil)
		if err != nil {
			http.Error(w, "invalid file", http.StatusBadRequest)
			return
		}
		req.Header.Set("User-Agent", "WordyLocal/0.1 (offline English flashcards)")
		resp, err := client.Do(req)
		if err != nil {
			http.Error(w, "audio source unavailable", http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			http.Error(w, "audio source unavailable", http.StatusBadGateway)
			return
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, (10<<20)+1))
		if err != nil || len(data) > 10<<20 {
			http.Error(w, "audio source exceeds size limit", 502)
			return
		}
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "private, no-store")
		w.Header().Set("X-Audio-Source", "Wiktionary / Wikimedia Commons")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(data)
	}
}

func newAudioHTTPClient() *http.Client {
	return &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 || !trustedAudioURL(req.URL) {
			return fmt.Errorf("untrusted audio redirect")
		}
		return nil
	}}
}
func trustedAudioURL(u *url.URL) bool {
	return u.Scheme == "https" && u.User == nil && (u.Port() == "" || u.Port() == "443") && (u.Hostname() == "upload.wikimedia.org" || u.Hostname() == "commons.wikimedia.org" || u.Hostname() == "en.wiktionary.org")
}
