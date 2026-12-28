package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	baiduUA     = "pan.baidu.com"
	baiduWebUA  = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36"
	baiduAppID  = "250528"
)

type BaiduClient struct {
	cfg  *Config
	http *http.Client
}

func NewBaiduClient(cfg *Config) *BaiduClient {
	jar, _ := cookiejar.New(nil)
	return &BaiduClient{
		cfg:  cfg,
		http: &http.Client{Timeout: 25 * time.Second, Jar: jar},
	}
}

var ErrBaiduExpired = errors.New("百度网盘登录已过期，请重新扫码")

const maxCacheBytes int64 = 500 << 20 // 500 MB LRU cap

func (b *BaiduClient) Logout() {
	b.cfg.mu.Lock()
	b.cfg.Baidu.BDUSS = ""
	b.cfg.Baidu.STOKEN = ""
	b.cfg.Baidu.AccessToken = ""
	b.cfg.Baidu.RefreshToken = ""
	b.cfg.Baidu.ExpiresAt = 0
	b.cfg.mu.Unlock()
	_ = b.cfg.Save()
}

func (b *BaiduClient) CacheStats() (count int, total int64) {
	entries, err := os.ReadDir(b.cfg.CacheDir)
	if err != nil {
		return 0, 0
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if info, err := e.Info(); err == nil {
			count++
			total += info.Size()
		}
	}
	return
}

func (b *BaiduClient) ClearCache() error {
	entries, err := os.ReadDir(b.cfg.CacheDir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if !e.IsDir() {
			_ = os.Remove(filepath.Join(b.cfg.CacheDir, e.Name()))
		}
	}
	return nil
}

func (b *BaiduClient) PruneCache() {
	type fentry struct {
		path string
		size int64
		mod  time.Time
	}
	entries, err := os.ReadDir(b.cfg.CacheDir)
	if err != nil {
		return
	}
	var files []fentry
	var total int64
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if info, err := e.Info(); err == nil {
			files = append(files, fentry{
				path: filepath.Join(b.cfg.CacheDir, e.Name()),
				size: info.Size(),
				mod:  info.ModTime(),
			})
			total += info.Size()
		}
	}
	if total <= maxCacheBytes {
		return
	}
	sort.Slice(files, func(i, j int) bool {
		return files[i].mod.Before(files[j].mod)
	})
	for _, f := range files {
		if total <= maxCacheBytes*8/10 {
			break
		}
		_ = os.Remove(f.path)
		total -= f.size
	}
}

func (b *BaiduClient) IsAuthorized() bool {
	b.cfg.mu.Lock()
	defer b.cfg.mu.Unlock()
	return strings.TrimSpace(b.cfg.Baidu.BDUSS) != "" || strings.TrimSpace(b.cfg.Baidu.AccessToken) != ""
}

func (b *BaiduClient) CookieString() string {
	b.cfg.mu.Lock()
	defer b.cfg.mu.Unlock()
	var parts []string
	if b.cfg.Baidu.BDUSS != "" {
		parts = append(parts, "BDUSS="+b.cfg.Baidu.BDUSS)
	}
	if b.cfg.Baidu.STOKEN != "" {
		parts = append(parts, "STOKEN="+b.cfg.Baidu.STOKEN)
	}
	return strings.Join(parts, "; ")
}

// ---------- Official Baidu Passport QR Code Login (No AppKey needed!) ----------

type BaiduQRSession struct {
	Sign   string
	ImgURL string
	Image  image.Image
}

func (b *BaiduClient) StartPassportQR() (*BaiduQRSession, error) {
	u := "https://passport.baidu.com/v2/api/getqrcode?lp=pc&qrloginfrom=pc&tpl=netdisk"
	req, _ := http.NewRequest("GET", u, nil)
	req.Header.Set("User-Agent", baiduWebUA)
	resp, err := b.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var res struct {
		Errno  int    `json:"errno"`
		ImgURL string `json:"imgurl"`
		Sign   string `json:"sign"`
	}
	if err := json.Unmarshal(body, &res); err != nil {
		return nil, err
	}
	if res.Errno != 0 || res.Sign == "" || res.ImgURL == "" {
		return nil, fmt.Errorf("获取二维码失败 errno=%d", res.Errno)
	}
	imgURL := res.ImgURL
	if !strings.HasPrefix(imgURL, "http") {
		imgURL = "https://" + imgURL
	}
	ireq, _ := http.NewRequest("GET", imgURL, nil)
	ireq.Header.Set("User-Agent", baiduWebUA)
	iresp, err := b.http.Do(ireq)
	if err != nil {
		return nil, err
	}
	defer iresp.Body.Close()
	img, _, err := image.Decode(iresp.Body)
	if err != nil {
		return nil, fmt.Errorf("解析二维码图片失败: %w", err)
	}
	return &BaiduQRSession{
		Sign:   res.Sign,
		ImgURL: imgURL,
		Image:  img,
	}, nil
}

// PollPassportQR checks unicast channel once. Returns (state, tempV, err)
// state: "waiting", "scanned", "confirmed", "expired"
func (b *BaiduClient) PollPassportQR(sign string) (string, string, error) {
	u := fmt.Sprintf("https://passport.baidu.com/channel/unicast?channel_id=%s&tpl=netdisk&apiver=v3&tt=%d&callback=",
		url.QueryEscape(sign), time.Now().UnixMilli())
	client := &http.Client{Timeout: 35 * time.Second}
	req, _ := http.NewRequest("GET", u, nil)
	req.Header.Set("User-Agent", baiduWebUA)
	resp, err := client.Do(req)
	if err != nil {
		// Timeout during long-poll is normal, keep waiting
		if strings.Contains(strings.ToLower(err.Error()), "timeout") {
			return "waiting", "", nil
		}
		return "waiting", "", nil
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	raw := strings.TrimSpace(string(body))
	// Strip optional JSONP wrapper
	if idx := strings.Index(raw, "{"); idx > 0 {
		raw = raw[idx:]
	}
	if idx := strings.LastIndex(raw, "}"); idx >= 0 && idx < len(raw)-1 {
		raw = raw[:idx+1]
	}
	var outer struct {
		Errno    int    `json:"errno"`
		ChannelV string `json:"channel_v"`
	}
	if err := json.Unmarshal([]byte(raw), &outer); err != nil {
		return "waiting", "", nil
	}
	if outer.Errno == 1 {
		return "waiting", "", nil
	}
	if outer.Errno != 0 {
		return "expired", "", nil
	}
	if outer.ChannelV == "" {
		return "waiting", "", nil
	}
	var inner struct {
		Status int    `json:"status"`
		V      string `json:"v"`
	}
	if err := json.Unmarshal([]byte(outer.ChannelV), &inner); err != nil {
		return "waiting", "", nil
	}
	if inner.Status == 1 {
		return "scanned", "", nil
	}
	if inner.Status == 0 && inner.V != "" {
		return "confirmed", inner.V, nil
	}
	return "waiting", "", nil
}

func (b *BaiduClient) FinishPassportQR(tempV string) error {
	u := fmt.Sprintf("https://passport.baidu.com/v3/login/main/qrbdusslogin?v=%d&bduss=%s&u=https://pan.baidu.com/&loginVersion=v4&qrcode=1&tpl=netdisk&apiver=v3&tt=%d",
		time.Now().UnixMilli(), url.QueryEscape(tempV), time.Now().UnixMilli())
	jar, _ := cookiejar.New(nil)
	client := &http.Client{
		Timeout: 20 * time.Second,
		Jar:     jar,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	req, _ := http.NewRequest("GET", u, nil)
	req.Header.Set("User-Agent", baiduWebUA)
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	bduss := ""
	stoken := ""
	extract := func(cookies []*http.Cookie) {
		for _, ck := range cookies {
			switch ck.Name {
			case "BDUSS":
				if ck.Value != "" {
					bduss = ck.Value
				}
			case "STOKEN":
				if ck.Value != "" {
					stoken = ck.Value
				}
			}
		}
	}
	extract(resp.Cookies())

	// Also parse raw Set-Cookie headers in case domain differs
	for _, h := range resp.Header.Values("Set-Cookie") {
		for _, part := range strings.Split(h, ";") {
			part = strings.TrimSpace(part)
			if strings.HasPrefix(part, "BDUSS=") && bduss == "" {
				bduss = strings.TrimPrefix(part, "BDUSS=")
			}
			if strings.HasPrefix(part, "STOKEN=") && stoken == "" {
				stoken = strings.TrimPrefix(part, "STOKEN=")
			}
		}
	}
	if bduss == "" {
		return fmt.Errorf("未获取到 BDUSS，请重试")
	}

	// Hit pan.baidu.com once with BDUSS to obtain netdisk STOKEN if missing
	if stoken == "" {
		pReq, _ := http.NewRequest("GET", "https://pan.baidu.com/disk/home", nil)
		pReq.Header.Set("User-Agent", baiduWebUA)
		pReq.Header.Set("Cookie", "BDUSS="+bduss)
		if pResp, err := client.Do(pReq); err == nil {
			extract(pResp.Cookies())
			pResp.Body.Close()
		}
	}

	b.cfg.mu.Lock()
	b.cfg.Baidu.BDUSS = bduss
	if stoken != "" {
		b.cfg.Baidu.STOKEN = stoken
	}
	b.cfg.mu.Unlock()
	return b.cfg.Save()
}

// ---------- Open Platform OAuth Device Code (kept for Web Portal optional use) ----------

type BaiduDeviceCodeResp struct {
	DeviceCode      string `json:"device_code"`
	UserCode        string `json:"user_code"`
	VerificationURL string `json:"verification_url"`
	QRCodeURL       string `json:"qrcode_url"`
	ExpiresIn       int    `json:"expires_in"`
	Interval        int    `json:"interval"`
	Error           string `json:"error"`
	ErrorDesc       string `json:"error_description"`
}

func (b *BaiduClient) StartDeviceAuth() (*BaiduDeviceCodeResp, error) {
	b.cfg.mu.Lock()
	appKey := strings.TrimSpace(b.cfg.Baidu.AppKey)
	b.cfg.mu.Unlock()
	if appKey == "" {
		return nil, fmt.Errorf("请先填写百度网盘 AppKey")
	}
	u := fmt.Sprintf("https://openapi.baidu.com/oauth/2.0/device/code?response_type=device_code&client_id=%s&scope=basic,netdisk",
		url.QueryEscape(appKey))
	resp, err := b.http.Get(u)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var out BaiduDeviceCodeResp
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, err
	}
	if out.Error != "" {
		return nil, fmt.Errorf("%s: %s", out.Error, out.ErrorDesc)
	}
	return &out, nil
}

type baiduTokenResp struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int64  `json:"expires_in"`
	Error        string `json:"error"`
	ErrorDesc    string `json:"error_description"`
}

func (b *BaiduClient) PollDeviceToken(deviceCode string) (bool, error) {
	b.cfg.mu.Lock()
	appKey := strings.TrimSpace(b.cfg.Baidu.AppKey)
	secret := strings.TrimSpace(b.cfg.Baidu.SecretKey)
	b.cfg.mu.Unlock()
	if appKey == "" || secret == "" {
		return false, fmt.Errorf("缺少 AppKey 或 SecretKey")
	}
	u := fmt.Sprintf("https://openapi.baidu.com/oauth/2.0/token?grant_type=device_token&code=%s&client_id=%s&client_secret=%s",
		url.QueryEscape(deviceCode), url.QueryEscape(appKey), url.QueryEscape(secret))
	resp, err := b.http.Get(u)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var tok baiduTokenResp
	if err := json.Unmarshal(body, &tok); err != nil {
		return false, err
	}
	if tok.Error == "authorization_pending" {
		return false, nil
	}
	if tok.Error != "" {
		return false, fmt.Errorf("%s: %s", tok.Error, tok.ErrorDesc)
	}
	if tok.AccessToken == "" {
		return false, nil
	}
	b.cfg.mu.Lock()
	b.cfg.Baidu.AccessToken = tok.AccessToken
	b.cfg.Baidu.RefreshToken = tok.RefreshToken
	b.cfg.Baidu.ExpiresAt = time.Now().Unix() + tok.ExpiresIn
	b.cfg.mu.Unlock()
	_ = b.cfg.Save()
	return true, nil
}

func (b *BaiduClient) RefreshToken() error {
	b.cfg.mu.Lock()
	appKey := strings.TrimSpace(b.cfg.Baidu.AppKey)
	secret := strings.TrimSpace(b.cfg.Baidu.SecretKey)
	rt := strings.TrimSpace(b.cfg.Baidu.RefreshToken)
	b.cfg.mu.Unlock()
	if appKey == "" || secret == "" || rt == "" {
		return fmt.Errorf("缺少 refresh_token / app_key / secret_key")
	}
	u := fmt.Sprintf("https://openapi.baidu.com/oauth/2.0/token?grant_type=refresh_token&refresh_token=%s&client_id=%s&client_secret=%s",
		url.QueryEscape(rt), url.QueryEscape(appKey), url.QueryEscape(secret))
	resp, err := b.http.Get(u)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var tok baiduTokenResp
	if err := json.Unmarshal(body, &tok); err != nil {
		return err
	}
	if tok.Error != "" {
		return fmt.Errorf("%s: %s", tok.Error, tok.ErrorDesc)
	}
	b.cfg.mu.Lock()
	b.cfg.Baidu.AccessToken = tok.AccessToken
	if tok.RefreshToken != "" {
		b.cfg.Baidu.RefreshToken = tok.RefreshToken
	}
	b.cfg.Baidu.ExpiresAt = time.Now().Unix() + tok.ExpiresIn
	b.cfg.mu.Unlock()
	return b.cfg.Save()
}

func (b *BaiduClient) ensureFreshToken() string {
	b.cfg.mu.Lock()
	tok := b.cfg.Baidu.AccessToken
	exp := b.cfg.Baidu.ExpiresAt
	rt := b.cfg.Baidu.RefreshToken
	b.cfg.mu.Unlock()
	if exp > 0 && time.Now().Unix() > exp-300 && rt != "" {
		if err := b.RefreshToken(); err == nil {
			b.cfg.mu.Lock()
			tok = b.cfg.Baidu.AccessToken
			b.cfg.mu.Unlock()
		}
	}
	return tok
}

// ---------- File List & Direct Stream URL ----------

func (b *BaiduClient) List(dir string) ([]MediaItem, error) {
	if dir == "" {
		dir = "/"
	}
	b.cfg.mu.Lock()
	bduss := b.cfg.Baidu.BDUSS
	b.cfg.mu.Unlock()

	var u string
	var req *http.Request
	if bduss != "" {
		u = fmt.Sprintf("https://pan.baidu.com/api/list?dir=%s&order=name&desc=0&num=200&page=1&channel=chunlei&web=1&app_id=%s&clienttype=0",
			url.QueryEscape(dir), baiduAppID)
		req, _ = http.NewRequest("GET", u, nil)
		req.Header.Set("User-Agent", baiduWebUA)
		req.Header.Set("Cookie", b.CookieString())
		req.Header.Set("Referer", "https://pan.baidu.com/disk/home")
	} else {
		tok := b.ensureFreshToken()
		if tok == "" {
			return nil, fmt.Errorf("请先扫码登录百度网盘")
		}
		u = fmt.Sprintf("https://pan.baidu.com/rest/2.0/xpan/file?method=list&dir=%s&order=name&start=0&limit=200&access_token=%s",
			url.QueryEscape(dir), url.QueryEscape(tok))
		req, _ = http.NewRequest("GET", u, nil)
		req.Header.Set("User-Agent", baiduUA)
	}

	resp, err := b.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var res struct {
		Errno int `json:"errno"`
		List  []struct {
			FsID           uint64 `json:"fs_id"`
			Path           string `json:"path"`
			ServerFilename string `json:"server_filename"`
			Size           int64  `json:"size"`
			IsDir          int    `json:"isdir"`
		} `json:"list"`
	}
	if err := json.Unmarshal(body, &res); err != nil {
		return nil, err
	}
	if res.Errno == -6 {
		b.Logout()
		return nil, ErrBaiduExpired
	}
	if res.Errno != 0 {
		return nil, fmt.Errorf("百度网盘接口错误 errno=%d", res.Errno)
	}
	var items []MediaItem
	for _, f := range res.List {
		if f.IsDir == 1 {
			items = append(items, MediaItem{
				Name:   f.ServerFilename,
				Path:   f.Path,
				Source: "baidu",
				Kind:   "dir",
				FsID:   f.FsID,
			})
		} else if IsAudioFile(f.ServerFilename) {
			items = append(items, MediaItem{
				Name:   strings.TrimSuffix(f.ServerFilename, filepath.Ext(f.ServerFilename)),
				Path:   f.Path,
				Size:   f.Size,
				Source: "baidu",
				Kind:   "audio",
				FsID:   f.FsID,
				Sub:    f.ServerFilename,
			})
		} else if IsVideoFile(f.ServerFilename) {
			items = append(items, MediaItem{
				Name:   strings.TrimSuffix(f.ServerFilename, filepath.Ext(f.ServerFilename)),
				Path:   f.Path,
				Size:   f.Size,
				Source: "baidu",
				Kind:   "video",
				FsID:   f.FsID,
				Sub:    f.ServerFilename,
			})
		} else if IsBookFile(f.ServerFilename) {
			items = append(items, MediaItem{
				Name:   strings.TrimSuffix(f.ServerFilename, filepath.Ext(f.ServerFilename)),
				Path:   f.Path,
				Size:   f.Size,
				Source: "baidu",
				Kind:   "book",
				FsID:   f.FsID,
				Sub:    f.ServerFilename,
			})
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Kind == "dir" && items[j].Kind != "dir" {
			return true
		}
		if items[i].Kind != "dir" && items[j].Kind == "dir" {
			return false
		}
		return strings.ToLower(items[i].Name) < strings.ToLower(items[j].Name)
	})
	return items, nil
}

// GetStreamURL returns (url, userAgent, cookie, err).
func (b *BaiduClient) GetStreamURL(item MediaItem) (string, string, string, error) {
	b.cfg.mu.Lock()
	bduss := b.cfg.Baidu.BDUSS
	b.cfg.mu.Unlock()
	if bduss != "" {
		u := fmt.Sprintf("https://d.pcs.baidu.com/rest/2.0/pcs/file?method=download&app_id=%s&path=%s",
			baiduAppID, url.QueryEscape(item.Path))
		return u, baiduUA, b.CookieString(), nil
	}
	tok := b.ensureFreshToken()
	if tok == "" {
		return "", "", "", fmt.Errorf("百度网盘未登录")
	}
	u := fmt.Sprintf("https://pan.baidu.com/rest/2.0/xpan/multimedia?method=filemetas&fsids=[%d]&dlink=1&access_token=%s",
		item.FsID, url.QueryEscape(tok))
	req, _ := http.NewRequest("GET", u, nil)
	req.Header.Set("User-Agent", baiduUA)
	resp, err := b.http.Do(req)
	if err != nil {
		return "", "", "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var res struct {
		Errno int `json:"errno"`
		List  []struct {
			DLink string `json:"dlink"`
		} `json:"list"`
	}
	if err := json.Unmarshal(body, &res); err != nil {
		return "", "", "", err
	}
	if res.Errno != 0 || len(res.List) == 0 || res.List[0].DLink == "" {
		return "", "", "", fmt.Errorf("获取直链失败 errno=%d", res.Errno)
	}
	dlink := res.List[0].DLink
	sep := "?"
	if strings.Contains(dlink, "?") {
		sep = "&"
	}
	return dlink + sep + "access_token=" + url.QueryEscape(tok), baiduUA, "", nil
}

func (b *BaiduClient) CachedPath(item MediaItem) string {
	ext := filepath.Ext(item.Sub)
	if ext == "" {
		ext = filepath.Ext(item.Path)
	}
	if ext == "" {
		ext = ".mp3"
	}
	return filepath.Join(b.cfg.CacheDir, fmt.Sprintf("baidu_%d%s", item.FsID, ext))
}

func (b *BaiduClient) DownloadToCache(item MediaItem) (string, error) {
	dst := b.CachedPath(item)
	if st, err := os.Stat(dst); err == nil && st.Size() > 0 {
		return dst, nil
	}
	dlink, ua, ck, err := b.GetStreamURL(item)
	if err != nil {
		return "", err
	}
	client := &http.Client{Timeout: 60 * time.Second}
	req, err := http.NewRequest("GET", dlink, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", ua)
	if ck != "" {
		req.Header.Set("Cookie", ck)
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	tmp := dst + ".part"
	f, err := os.Create(tmp)
	if err != nil {
		return "", err
	}
	if _, err := io.Copy(f, resp.Body); err != nil {
		f.Close()
		_ = os.Remove(tmp)
		return "", err
	}
	f.Close()
	if err := os.Rename(tmp, dst); err != nil {
		return "", err
	}
	go b.PruneCache()
	return dst, nil
}

func (b *BaiduClient) CacheInBackground(item MediaItem, dlink, cookie string) {
	if item.Kind != "audio" || item.FsID == 0 {
		return
	}
	dst := b.CachedPath(item)
	if st, err := os.Stat(dst); err == nil && st.Size() > 1024 {
		return
	}
	go func() {
		client := &http.Client{Timeout: 5 * time.Minute}
		req, err := http.NewRequest("GET", dlink, nil)
		if err != nil {
			return
		}
		req.Header.Set("User-Agent", baiduUA)
		if cookie != "" {
			req.Header.Set("Cookie", cookie)
		}
		resp, err := client.Do(req)
		if err != nil || resp.StatusCode != 200 {
			if resp != nil {
				resp.Body.Close()
			}
			return
		}
		defer resp.Body.Close()
		tmp := dst + ".part"
		f, err := os.Create(tmp)
		if err != nil {
			return
		}
		if _, err := io.Copy(f, resp.Body); err != nil {
			f.Close()
			_ = os.Remove(tmp)
			return
		}
		f.Close()
		_ = os.Rename(tmp, dst)
		b.PruneCache()
	}()
}
