package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math/big"
	mathrand "math/rand/v2"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

type challenge struct {
	binding string
	digest  [sha256.Size]byte
	expires time.Time
	tries   int
	seq     uint64
}

// secureRandRead 是密码学随机源入口；测试可注入故障以验证错误处理。
var secureRandRead = rand.Read

const (
	defaultChallengeCapacity = 2048
	adminChallengeCapacity   = 256
	maxChallengesPerBinding  = 3
)

type challenges struct {
	mu            sync.Mutex
	items         map[string]challenge
	key           [32]byte
	keyErr        error
	capacity      int
	maxPerBinding int
	seq           uint64
}

func newChallenges() *challenges {
	return newChallengesWithCapacity(defaultChallengeCapacity)
}

func newChallengesWithCapacity(capacity int) *challenges {
	c := &challenges{items: make(map[string]challenge), capacity: capacity, maxPerBinding: maxChallengesPerBinding}
	if _, err := secureRandRead(c.key[:]); err != nil {
		// 随机源失败时记录错误并让签发失败关闭，绝不以零值密钥静默签发。
		c.keyErr = err
	}
	return c
}

func (c *challenges) digest(id, code string) [sha256.Size]byte {
	h := hmac.New(sha256.New, c.key[:])
	h.Write([]byte(id + ":" + code))
	var digest [sha256.Size]byte
	copy(digest[:], h.Sum(nil))
	return digest
}

func (c *challenges) issue(binding, code string, now time.Time, lifetime time.Duration, tries int) (string, bool) {
	if c.keyErr != nil {
		return "", false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for id, item := range c.items {
		if !now.Before(item.expires) {
			delete(c.items, id)
		}
	}
	// 同一绑定只保留最近 maxPerBinding 个挑战，超出时仅替换同绑定最旧的一个；
	// 不驱逐其它绑定的挑战，避免攻击者挤掉合法用户的验证码。
	if c.maxPerBinding > 0 {
		oldestID := ""
		var oldestSeq uint64
		count := 0
		for id, item := range c.items {
			if item.binding != binding {
				continue
			}
			count++
			if oldestID == "" || item.seq < oldestSeq {
				oldestID, oldestSeq = id, item.seq
			}
		}
		if count >= c.maxPerBinding && oldestID != "" {
			delete(c.items, oldestID)
		}
	}
	capacity := c.capacity
	if capacity <= 0 {
		capacity = defaultChallengeCapacity
	}
	if len(c.items) >= capacity {
		return "", false
	}
	c.seq++
	id := randomID()
	c.items[id] = challenge{binding: binding, digest: c.digest(id, code), expires: now.Add(lifetime), tries: tries, seq: c.seq}
	return id, true
}

func (c *challenges) verify(id, binding, code string, now time.Time) bool {
	if c.keyErr != nil || len(id) != 43 || len(code) > 16 {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	item, ok := c.items[id]
	if !ok || item.binding != binding {
		return false
	}
	if !now.Before(item.expires) {
		delete(c.items, id)
		return false
	}
	want := c.digest(id, strings.TrimSpace(code))
	match := hmac.Equal(want[:], item.digest[:])
	if match || item.tries == 1 {
		delete(c.items, id)
	} else {
		item.tries--
		c.items[id] = item
	}
	return match
}

func (c *challenges) remove(id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.items, id)
}

func randomDigits(digits int, limit int64) (string, error) {
	number, err := rand.Int(rand.Reader, big.NewInt(limit))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%0*d", digits, number.Int64()), nil
}

const captchaLifetime = 3 * time.Minute

type captchaInput struct {
	CaptchaID   string `json:"captchaId"`
	CaptchaCode string `json:"captchaCode"`
}

func requestPeer(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	// The loopback proxy overwrites this header with its direct client's IP.
	if os.Getenv("WORDY_TRUST_PROXY") == "loopback" && net.ParseIP(host).IsLoopback() {
		if ip := net.ParseIP(r.Header.Get("X-Wordy-Client-IP")); ip != nil {
			return ip.String()
		}
	}
	return host
}

func captchaBinding(purpose, peer string) string { return "auth:" + purpose + ":" + peer }

func (a *authService) issueCaptcha(w http.ResponseWriter, r *http.Request) {
	purpose := r.URL.Query().Get("purpose")
	if purpose != "login" && purpose != "register" && purpose != "admin_login" && purpose != "password_reset" {
		http.Error(w, "验证码用途无效", 400)
		return
	}
	peer := requestPeer(r)
	if a.captchaIssueLimited(r, purpose) {
		http.Error(w, "获取验证码过于频繁，请稍后重试", 429)
		return
	}
	code, err := randomDigits(5, 100000)
	if err != nil {
		http.Error(w, "无法生成验证码，请重试", 500)
		return
	}
	var pngImage bytes.Buffer
	if err := png.Encode(&pngImage, captchaImage(code)); err != nil {
		http.Error(w, "无法生成验证码，请重试", 500)
		return
	}
	id, ok := a.captchaPool(purpose).issue(captchaBinding(purpose, peer), code, time.Now(), captchaLifetime, 1)
	if !ok {
		http.Error(w, "验证码服务忙，请稍后重试", 429)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, map[string]string{
		"id": id, "image": "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngImage.Bytes()),
	})
}

var captchaDigits = [...]string{
	"01110 11011 11011 11011 11011 11011 01110",
	"00100 01100 00100 00100 00100 00100 01110",
	"01110 11011 00011 00110 01100 11000 11111",
	"11110 00011 00011 01110 00011 00011 11110",
	"00011 00111 01111 11011 11111 00011 00011",
	"11111 11000 11000 11110 00011 00011 11110",
	"01110 11000 11000 11110 11011 11011 01110",
	"11111 00011 00110 00110 01100 01100 01100",
	"01110 11011 11011 01110 11011 11011 01110",
	"01110 11011 11011 01111 00011 00011 01110",
}

func captchaImage(code string) image.Image {
	img := image.NewRGBA(image.Rect(0, 0, 142, 48))
	draw.Draw(img, img.Bounds(), image.NewUniform(color.RGBA{244, 241, 255, 255}), image.Point{}, draw.Src)
	for i := 0; i < 230; i++ {
		img.SetRGBA(mathrand.IntN(142), mathrand.IntN(48), color.RGBA{198, 191, 226, 255})
	}
	for i := 0; i < 5; i++ {
		top, slope := mathrand.IntN(48), mathrand.IntN(19)-9
		for x := 0; x < 142; x++ {
			img.SetRGBA(x, top+x*slope/142, color.RGBA{185, 175, 214, 255})
		}
	}
	for i, digit := range []byte(code) {
		left, top := 10+i*25+mathrand.IntN(4), 8+mathrand.IntN(8)
		shear := mathrand.IntN(5) - 2
		ink := image.NewUniform(color.RGBA{uint8(52 + mathrand.IntN(38)), 41, 113, 255})
		for y, row := range strings.Fields(captchaDigits[digit-'0']) {
			for x, bit := range row {
				if bit == '1' {
					dx := left + x*3 + (y-3)*shear/3
					dy := top + y*4
					draw.Draw(img, image.Rect(dx, dy, dx+3, dy+4), ink, image.Point{}, draw.Src)
				}
			}
		}
	}
	return img
}
