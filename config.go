package main

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

const (
	PlaySeq    = 0
	PlayRepeat = 1
	PlayShuf   = 2
)

type RadioStation struct {
	Name  string `json:"name"`
	URL   string `json:"url"`
	Group string `json:"group,omitempty"`
}

type BaiduConfig struct {
	AppKey       string `json:"app_key"`
	SecretKey    string `json:"secret_key"`
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresAt    int64  `json:"expires_at"`
	BDUSS        string `json:"bduss"`
	STOKEN       string `json:"stoken"`
	RootDir      string `json:"root_dir"`
}

type QQConfig struct {
	UIN    string `json:"uin"`
	Nick   string `json:"nick"`
	Cookie string `json:"cookie"`
}

type Config struct {
	mu              sync.Mutex
	MusicDir        string             `json:"music_dir"`
	VideoDir        string             `json:"video_dir"`
	BookDir         string             `json:"book_dir"`
	CacheDir        string             `json:"cache_dir"`
	WebPort         int                `json:"web_port"`
	Volume          int                `json:"volume"`
	PlayMode        int                `json:"play_mode"`
	BookFont        int                `json:"book_font"`
	AutoCacheAudio  bool               `json:"auto_cache_audio"`
	ResumePositions map[string]float64 `json:"resume_positions"`
	Baidu           BaiduConfig        `json:"baidu"`
	QQ              QQConfig           `json:"qq"`
	Radios          []RadioStation     `json:"radios"`
	configPath      string
}

func defaultConfig() *Config {
	home, _ := os.UserHomeDir()
	if home == "" {
		home = "/home/hebian"
	}
	return &Config{
		MusicDir:        filepath.Join(home, "Music"),
		VideoDir:        filepath.Join(home, "Videos"),
		BookDir:         filepath.Join(home, "Books"),
		CacheDir:        filepath.Join(home, ".cache", "zeromedia"),
		WebPort:         8088,
		Volume:          80,
		PlayMode:        PlaySeq,
		BookFont:        12,
		AutoCacheAudio:  true,
		ResumePositions: map[string]float64{},
		Baidu: BaiduConfig{
			RootDir: "/",
		},
		Radios:     defaultRadios(),
		configPath: filepath.Join(home, ".config", "zeromedia", "config.json"),
	}
}

func LoadConfig() *Config {
	cfg := defaultConfig()
	data, err := os.ReadFile(cfg.configPath)
	if err == nil {
		_ = json.Unmarshal(data, cfg)
	}
	if cfg.ResumePositions == nil {
		cfg.ResumePositions = map[string]float64{}
	}
	if cfg.WebPort <= 0 {
		cfg.WebPort = 8088
	}
	if cfg.Volume < 0 || cfg.Volume > 100 {
		cfg.Volume = 80
	}
	if cfg.BookFont != 12 && cfg.BookFont != 14 {
		cfg.BookFont = 12
	}
	if cfg.Baidu.RootDir == "" {
		cfg.Baidu.RootDir = "/"
	}
	_ = os.MkdirAll(cfg.MusicDir, 0o755)
	_ = os.MkdirAll(cfg.VideoDir, 0o755)
	_ = os.MkdirAll(cfg.BookDir, 0o755)
	_ = os.MkdirAll(cfg.CacheDir, 0o755)
	_ = os.MkdirAll(filepath.Dir(cfg.configPath), 0o755)
	return cfg
}

func (c *Config) Save() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	_ = os.MkdirAll(filepath.Dir(c.configPath), 0o755)
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(c.configPath, data, 0o600)
}

func (c *Config) SetResume(key string, sec float64) {
	c.mu.Lock()
	if sec < 3 {
		delete(c.ResumePositions, key)
	} else {
		c.ResumePositions[key] = sec
	}
	c.mu.Unlock()
	_ = c.Save()
}

func (c *Config) GetResume(key string) float64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ResumePositions[key]
}

func ReadBattery() (pct int, charging bool) {
	pct = -1
	base := "/sys/class/power_supply/bq27220-0"
	if b, err := os.ReadFile(filepath.Join(base, "capacity")); err == nil {
		if v, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil {
			pct = v
		}
	}
	if b, err := os.ReadFile(filepath.Join(base, "status")); err == nil {
		s := strings.ToLower(strings.TrimSpace(string(b)))
		charging = strings.Contains(s, "charg") && !strings.Contains(s, "not")
	}
	return
}

func ReadBacklight() int {
	b, err := os.ReadFile("/sys/class/backlight/backlight/brightness")
	if err != nil {
		return 80
	}
	v, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		return 80
	}
	return v
}

func SetBacklight(val int) {
	if val < 0 {
		val = 0
	}
	if val > 100 {
		val = 100
	}
	_ = os.WriteFile("/sys/class/backlight/backlight/brightness", []byte(strconv.Itoa(val)), 0o644)
}

func LocalIP() string {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return "127.0.0.1"
	}
	for _, a := range addrs {
		ipnet, ok := a.(*net.IPNet)
		if !ok || ipnet.IP.IsLoopback() {
			continue
		}
		if ip4 := ipnet.IP.To4(); ip4 != nil {
			return ip4.String()
		}
	}
	return "127.0.0.1"
}
