package main

import (
	"bufio"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
)

// DecodeTextAuto decodes UTF-8 (stripping BOM) or falls back to GB18030 for legacy Chinese TXT/LRC files.
func DecodeTextAuto(data []byte) string {
	if len(data) >= 3 && data[0] == 0xEF && data[1] == 0xBB && data[2] == 0xBF {
		data = data[3:]
	}
	if utf8.Valid(data) {
		return string(data)
	}
	if dec, err := simplifiedchinese.GB18030.NewDecoder().Bytes(data); err == nil {
		return string(dec)
	}
	return string(data)
}

type MediaItem struct {
	Name   string
	Path   string // Local path, stream URL, or Baidu remote path
	Size   int64
	Source string // "local", "radio", "baidu"
	Kind   string // "audio", "video", "dir"
	FsID   uint64 // Baidu fs_id
	Sub    string // optional subtitle / group
}

type LyricLine struct {
	Time float64
	Text string
}

var (
	audioExts = map[string]bool{
		".mp3": true, ".flac": true, ".wav": true, ".ogg": true,
		".m4a": true, ".aac": true, ".opus": true, ".wma": true,
	}
	videoExts = map[string]bool{
		".mp4": true, ".mkv": true, ".avi": true, ".webm": true,
		".mov": true, ".flv": true, ".ts": true, ".m4v": true,
	}
	lrcRe = regexp.MustCompile(`\[(\d+):(\d+)(?:\.(\d+))?\]`)
)

func IsAudioFile(name string) bool {
	return audioExts[strings.ToLower(filepath.Ext(name))]
}

func IsVideoFile(name string) bool {
	return videoExts[strings.ToLower(filepath.Ext(name))]
}

func ScanMediaDir(dir, kind string) []MediaItem {
	var out []MediaItem
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		name := d.Name()
		if strings.HasPrefix(name, ".") {
			return nil
		}
		ok := (kind == "audio" && IsAudioFile(name)) || (kind == "video" && IsVideoFile(name)) || (kind == "book" && IsBookFile(name))
		if !ok {
			return nil
		}
		var sz int64
		if info, err := d.Info(); err == nil {
			sz = info.Size()
		}
	display := strings.TrimSuffix(name, filepath.Ext(name))
	sub := ""
	if kind == "audio" {
		if parts := strings.SplitN(display, " - ", 2); len(parts) == 2 {
			sub = strings.TrimSpace(parts[0])
			display = strings.TrimSpace(parts[1])
		}
	}
	out = append(out, MediaItem{
		Name:   display,
		Path:   p,
		Size:   sz,
		Source: "local",
		Kind:   kind,
		Sub:    sub,
	})
		return nil
	})
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out
}

func LoadLRCFor(audioPath string) []LyricLine {
	lrcPath := strings.TrimSuffix(audioPath, filepath.Ext(audioPath)) + ".lrc"
	data, err := os.ReadFile(lrcPath)
	if err != nil {
		return nil
	}
	var lines []LyricLine
	for _, raw := range strings.Split(DecodeTextAuto(data), "\n") {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		matches := lrcRe.FindAllStringSubmatch(raw, -1)
		if len(matches) == 0 {
			continue
		}
		text := strings.TrimSpace(lrcRe.ReplaceAllString(raw, ""))
		if text == "" {
			continue
		}
		for _, m := range matches {
			min, _ := strconv.Atoi(m[1])
			sec, _ := strconv.Atoi(m[2])
			frac := 0.0
			if m[3] != "" {
				div := 1.0
				for i := 0; i < len(m[3]); i++ {
					div *= 10
				}
				v, _ := strconv.Atoi(m[3])
				frac = float64(v) / div
			}
			lines = append(lines, LyricLine{
				Time: float64(min*60+sec) + frac,
				Text: text,
			})
		}
	}
	sort.Slice(lines, func(i, j int) bool {
		return lines[i].Time < lines[j].Time
	})
	return lines
}

func CurrentLyricIndex(lines []LyricLine, pos float64) int {
	if len(lines) == 0 {
		return -1
	}
	idx := -1
	for i, l := range lines {
		if l.Time <= pos+0.1 {
			idx = i
		} else {
			break
		}
	}
	return idx
}

func ParseM3U(content string) []RadioStation {
	var stations []RadioStation
	sc := bufio.NewScanner(strings.NewReader(content))
	pendingName := ""
	pendingGroup := ""
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#EXTM3U") {
			continue
		}
		if strings.HasPrefix(line, "#EXTINF:") {
			if idx := strings.Index(line, "group-title=\""); idx >= 0 {
				rest := line[idx+len("group-title=\""):]
				if end := strings.Index(rest, "\""); end >= 0 {
					pendingGroup = rest[:end]
				}
			}
			if idx := strings.LastIndex(line, ","); idx >= 0 {
				pendingName = strings.TrimSpace(line[idx+1:])
			}
			continue
		}
		if strings.HasPrefix(line, "#") {
			continue
		}
		name := pendingName
		if name == "" {
			name = line
			if len(name) > 28 {
				name = name[len(name)-28:]
			}
		}
		stations = append(stations, RadioStation{
			Name:  name,
			URL:   line,
			Group: pendingGroup,
		})
		pendingName = ""
		pendingGroup = ""
	}
	return stations
}

func ExportM3U(stations []RadioStation) string {
	var b strings.Builder
	b.WriteString("#EXTM3U\n")
	for _, s := range stations {
		if s.Group != "" {
			fmt.Fprintf(&b, "#EXTINF:-1 group-title=\"%s\",%s\n%s\n", s.Group, s.Name, s.URL)
		} else {
			fmt.Fprintf(&b, "#EXTINF:-1,%s\n%s\n", s.Name, s.URL)
		}
	}
	return b.String()
}

func defaultRadios() []RadioStation {
	return []RadioStation{
		// 中国央广 CNR（已实测 200 OK）
		{Name: "CNR 中国之声", URL: "http://ngcdn001.cnr.cn/live/zgzs/index.m3u8", Group: "央广"},
		{Name: "CNR 音乐之声", URL: "http://ngcdn001.cnr.cn/live/yyzs/index.m3u8", Group: "央广"},
		{Name: "CNR 经典音乐广播", URL: "http://ngcdn001.cnr.cn/live/dszs/index.m3u8", Group: "央广"},
		{Name: "CNR 文艺之声", URL: "http://ngcdn001.cnr.cn/live/wyzs/index.m3u8", Group: "央广"},
		{Name: "CNR 经济之声", URL: "http://ngcdn002.cnr.cn/live/jjzs/index.m3u8", Group: "央广"},
		{Name: "CNR 中国交通广播", URL: "http://ngcdn001.cnr.cn/live/gsgljtgb/index.m3u8", Group: "央广"},
		{Name: "CNR 大湾区之声", URL: "http://ngcdn001.cnr.cn/live/hxzs/index.m3u8", Group: "央广"},
		{Name: "CNR 香港之声", URL: "http://ngcdn001.cnr.cn/live/xgzs/index.m3u8", Group: "央广"},
		{Name: "CNR 台海之声", URL: "http://ngcdn001.cnr.cn/live/zhzs/index.m3u8", Group: "央广"},
		{Name: "CNR 神州之声", URL: "http://ngcdn001.cnr.cn/live/szzs/index.m3u8", Group: "央广"},
		{Name: "CNR 老年之声", URL: "http://ngcdn001.cnr.cn/live/lnzs/index.m3u8", Group: "央广"},
		{Name: "CNR 民族之声", URL: "http://ngcdn001.cnr.cn/live/mzzs/index.m3u8", Group: "央广"},
		{Name: "CNR 中国乡村之声", URL: "http://ngcdn001.cnr.cn/live/xczs/index.m3u8", Group: "央广"},
		// 香港电台（已实测 200 OK）
		{Name: "RTHK 香港电台第一台", URL: "https://rthkaudio1-lh.akamaihd.net/i/radio1_1@355864/master.m3u8", Group: "香港"},
		{Name: "RTHK 香港电台第二台", URL: "https://rthkaudio2-lh.akamaihd.net/i/radio2_1@355865/master.m3u8", Group: "香港"},
		// 国际精选（已实测可用）
		{Name: "SomaFM Groove Salad", URL: "https://ice2.somafm.com/groovesalad-128-mp3", Group: "Chill"},
		{Name: "SomaFM Drone Zone", URL: "https://ice2.somafm.com/dronezone-128-mp3", Group: "Ambient"},
		{Name: "SomaFM Lush", URL: "https://ice2.somafm.com/lush-128-mp3", Group: "Chill"},
		{Name: "SomaFM Beat Blender", URL: "https://ice2.somafm.com/beatblender-128-mp3", Group: "Electronic"},
		{Name: "SomaFM Indie Pop Rocks!", URL: "https://ice1.somafm.com/indiepop-128-mp3", Group: "Indie"},
		{Name: "SomaFM DEF CON Radio", URL: "https://ice1.somafm.com/defcon-128-mp3", Group: "Geek"},
		{Name: "Radio Swiss Jazz", URL: "https://stream.srg-ssr.ch/m/rsj/mp3_128", Group: "Jazz"},
		{Name: "Radio Swiss Classic", URL: "https://stream.srg-ssr.ch/m/rsc_de/mp3_128", Group: "Classic"},
		{Name: "Lofi Girl / Chillhop", URL: "https://streams.fluxfm.de/Chillhop/mp3-128/streams.fluxfm.de/", Group: "Lo-Fi"},
	}
}

func FormatDuration(sec float64) string {
	if sec < 0 || sec != sec {
		return "00:00"
	}
	s := int(sec)
	h := s / 3600
	m := (s % 3600) / 60
	ss := s % 60
	if h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, m, ss)
	}
	return fmt.Sprintf("%02d:%02d", m, ss)
}

func FormatSize(b int64) string {
	switch {
	case b >= 1<<30:
		return fmt.Sprintf("%.1fG", float64(b)/(1<<30))
	case b >= 1<<20:
		return fmt.Sprintf("%.1fM", float64(b)/(1<<20))
	case b >= 1<<10:
		return fmt.Sprintf("%.0fK", float64(b)/(1<<10))
	default:
		return fmt.Sprintf("%dB", b)
	}
}
