package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"io"
	"math/rand"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const qqUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36"

type QQClient struct {
	cfg  *Config
	http *http.Client
}

type QQPlaylist struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Count int    `json:"count"`
}

type QQSong struct {
	Mid    string `json:"mid"`
	Title  string `json:"title"`
	Singer string `json:"singer"`
	Album  string `json:"album"`
	VIP    bool   `json:"vip"`
}

type QQQRSession struct {
	Mode  string // "wx" or "qq"
	QRSig string // qrsig (qq) or uuid (wx)
	Image image.Image
}

func NewQQClient(cfg *Config) *QQClient {
	return &QQClient{
		cfg:  cfg,
		http: &http.Client{Timeout: 20 * time.Second},
	}
}

func (q *QQClient) IsAuthorized() bool {
	q.cfg.mu.Lock()
	defer q.cfg.mu.Unlock()
	return strings.TrimSpace(q.cfg.QQ.Cookie) != "" || strings.TrimSpace(q.cfg.QQ.UIN) != ""
}

func (q *QQClient) Logout() {
	q.cfg.mu.Lock()
	q.cfg.QQ = QQConfig{}
	q.cfg.mu.Unlock()
	_ = q.cfg.Save()
}

func (q *QQClient) cookieHeader() string {
	q.cfg.mu.Lock()
	defer q.cfg.mu.Unlock()
	return q.cfg.QQ.Cookie
}

func qqPtqrToken(qrsig string) int {
	var e int32
	for i := 0; i < len(qrsig); i++ {
		e += (e << 5) + int32(qrsig[i])
	}
	return int(e & 0x7fffffff)
}

const qqWXAppID = "wx48db31d50e334801"

var (
	reWXUUID = regexp.MustCompile(`/connect/qrcode/([A-Za-z0-9_-]+)`)
	reWXErr  = regexp.MustCompile(`window\.wx_errcode=(\d+)`)
	reWXCode = regexp.MustCompile(`window\.wx_code='([^']*)'`)
)

func (q *QQClient) StartWXQRLogin() (*QQQRSession, error) {
	u := "https://open.weixin.qq.com/connect/qrconnect?appid=" + qqWXAppID + "&redirect_uri=https%3A%2F%2Fy.qq.com%2Fportal%2Fwx_redirect.html&response_type=code&scope=snsapi_login&state=STATE"
	req, _ := http.NewRequest("GET", u, nil)
	req.Header.Set("User-Agent", qqUA)
	resp, err := q.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	m := reWXUUID.FindStringSubmatch(string(body))
	if len(m) < 2 {
		return nil, fmt.Errorf("未获取到微信登录 uuid")
	}
	uuid := m[1]
	qurl := "https://open.weixin.qq.com/connect/qrcode/" + uuid
	ireq, _ := http.NewRequest("GET", qurl, nil)
	ireq.Header.Set("User-Agent", qqUA)
	iresp, err := q.http.Do(ireq)
	if err != nil {
		return nil, err
	}
	defer iresp.Body.Close()
	img, _, err := image.Decode(iresp.Body)
	if err != nil {
		return nil, fmt.Errorf("解析微信二维码失败: %w", err)
	}
	return &QQQRSession{Mode: "wx", QRSig: uuid, Image: img}, nil
}

func (q *QQClient) PollWXQRLogin(uuid string) (string, string, error) {
	u := fmt.Sprintf("https://lp.open.weixin.qq.com/connect/l/qrconnect?uuid=%s&_=%d", url.QueryEscape(uuid), time.Now().UnixMilli())
	client := &http.Client{Timeout: 30 * time.Second}
	req, _ := http.NewRequest("GET", u, nil)
	req.Header.Set("User-Agent", qqUA)
	resp, err := client.Do(req)
	if err != nil {
		return "waiting", "", nil
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	raw := string(body)
	em := reWXErr.FindStringSubmatch(raw)
	if len(em) < 2 {
		return "waiting", "", nil
	}
	switch em[1] {
	case "405":
		cm := reWXCode.FindStringSubmatch(raw)
		if len(cm) >= 2 && cm[1] != "" {
			return "confirmed", cm[1], nil
		}
		return "waiting", "", nil
	case "404":
		return "scanned", "", nil
	case "402", "500":
		return "expired", "", nil
	default:
		return "waiting", "", nil
	}
}

func (q *QQClient) FinishWXQRLogin(wxCode string) error {
	payload := map[string]any{
		"comm": map[string]any{
			"tmeLoginType": "1",
		},
		"music.login.LoginServer.Login": map[string]any{
			"module": "music.login.LoginServer",
			"method": "Login",
			"param": map[string]any{
				"code":     wxCode,
				"strAppid": qqWXAppID,
			},
		},
	}
	raw, _ := json.Marshal(payload)
	req, _ := http.NewRequest("POST", "https://u.y.qq.com/cgi-bin/musicu.fcg", bytes.NewReader(raw))
	req.Header.Set("User-Agent", qqUA)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Referer", "https://y.qq.com/")
	resp, err := q.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var res struct {
		Login struct {
			Code int `json:"code"`
			Data struct {
				MusicID  uint64 `json:"musicid"`
				MusicKey string `json:"musickey"`
				Nick     string `json:"nick"`
				OpenID   string `json:"openid"`
				UnionID  string `json:"unionid"`
			} `json:"data"`
		} `json:"music.login.LoginServer.Login"`
	}
	if err := json.Unmarshal(body, &res); err != nil {
		return err
	}
	if res.Login.Code != 0 || res.Login.Data.MusicKey == "" {
		return fmt.Errorf("微信换取 QQ音乐凭证失败 code=%d", res.Login.Code)
	}
	d := res.Login.Data
	uin := strconv.FormatUint(d.MusicID, 10)
	ck := fmt.Sprintf("uin=%s; qm_keyst=%s; qqmusic_key=%s; tmeLoginType=1; wxopenid=%s; wxunionid=%s",
		uin, d.MusicKey, d.MusicKey, d.OpenID, d.UnionID)
	q.cfg.mu.Lock()
	q.cfg.QQ.UIN = uin
	q.cfg.QQ.Nick = d.Nick
	q.cfg.QQ.Cookie = ck
	q.cfg.mu.Unlock()
	return q.cfg.Save()
}

func (q *QQClient) StartQRLogin() (*QQQRSession, error) {
	u := fmt.Sprintf("https://ssl.ptlogin2.qq.com/ptqrshow?appid=716027609&e=2&l=M&s=3&d=72&v=4&t=%.16f&daid=383&pt_3rd_aid=100497308", rand.Float64())
	req, _ := http.NewRequest("GET", u, nil)
	req.Header.Set("User-Agent", qqUA)
	resp, err := q.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	qrsig := ""
	for _, ck := range resp.Cookies() {
		if ck.Name == "qrsig" {
			qrsig = ck.Value
			break
		}
	}
	if qrsig == "" {
		return nil, fmt.Errorf("未获取到 qrsig")
	}
	img, _, err := image.Decode(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("解析 QQ 二维码失败: %w", err)
	}
	return &QQQRSession{Mode: "qq", QRSig: qrsig, Image: img}, nil
}

var rePtuiCB = regexp.MustCompile(`ptuiCB\('([^']*)','([^']*)','([^']*)','([^']*)','([^']*)','([^']*)'\)`)

// PollQRLogin returns (state, redirectURL, nick, err)
// state: "waiting", "scanned", "confirmed", "expired"
func (q *QQClient) PollQRLogin(qrsig string) (string, string, string, error) {
	tok := qqPtqrToken(qrsig)
	u := fmt.Sprintf("https://ssl.ptlogin2.qq.com/ptqrlogin?u1=https%%3A%%2F%%2Fgraph.qq.com%%2Foauth2.0%%2Flogin_jump&ptqrtoken=%d&ptredirect=0&h=1&t=1&g=1&from_ui=1&ptlang=2052&action=0-0-%d&js_ver=20102616&js_type=1&login_sig=&pt_uistyle=40&aid=716027609&daid=383&pt_3rd_aid=100497308&has_onekey=1",
		tok, time.Now().UnixMilli())
	req, _ := http.NewRequest("GET", u, nil)
	req.Header.Set("User-Agent", qqUA)
	req.Header.Set("Cookie", "qrsig="+qrsig)
	req.Header.Set("Referer", "https://xui.ptlogin2.qq.com/")
	resp, err := q.http.Do(req)
	if err != nil {
		return "waiting", "", "", nil
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	m := rePtuiCB.FindStringSubmatch(string(body))
	if len(m) < 7 {
		return "waiting", "", "", nil
	}
	code, redirect, nick := m[1], m[3], m[6]
	switch code {
	case "0":
		return "confirmed", redirect, nick, nil
	case "67":
		return "scanned", "", "", nil
	case "65":
		return "expired", "", "", nil
	default:
		return "waiting", "", "", nil
	}
}

func (q *QQClient) FinishQRLogin(redirectURL, nick string) error {
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Timeout: 20 * time.Second, Jar: jar}
	req, _ := http.NewRequest("GET", redirectURL, nil)
	req.Header.Set("User-Agent", qqUA)
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()

	// Collect cookies from graph.qq.com & qq.com
	var parts []string
	seen := map[string]bool{}
	uin := ""
	addFrom := func(rawURL string) {
		if pu, err := url.Parse(rawURL); err == nil {
			for _, ck := range jar.Cookies(pu) {
				if ck.Value == "" || seen[ck.Name] {
					continue
				}
				seen[ck.Name] = true
				parts = append(parts, ck.Name+"="+ck.Value)
				if ck.Name == "uin" || ck.Name == "p_uin" {
					u := strings.TrimPrefix(strings.TrimPrefix(ck.Value, "o"), "0")
					if u != "" {
						uin = u
					}
				}
			}
		}
	}
	addFrom("https://graph.qq.com/")
	addFrom("https://ssl.ptlogin2.qq.com/")
	addFrom("https://y.qq.com/")
	addFrom(redirectURL)

	cookieStr := strings.Join(parts, "; ")
	if cookieStr == "" && uin == "" {
		return fmt.Errorf("未获取到 QQ 登录凭证")
	}
	q.cfg.mu.Lock()
	q.cfg.QQ.UIN = uin
	q.cfg.QQ.Nick = nick
	q.cfg.QQ.Cookie = cookieStr
	q.cfg.mu.Unlock()
	return q.cfg.Save()
}

func (q *QQClient) Search(keyword string) ([]QQSong, error) {
	keyword = strings.TrimSpace(keyword)
	if keyword == "" {
		return nil, nil
	}
	payload := map[string]any{
		"req_1": map[string]any{
			"method": "DoSearchForQQMusicDesktop",
			"module": "music.search.SearchCgiService",
			"param": map[string]any{
				"num_per_page": 30,
				"page_num":     1,
				"query":        keyword,
				"search_type":  0,
			},
		},
	}
	raw, _ := json.Marshal(payload)
	req, _ := http.NewRequest("POST", "https://u.y.qq.com/cgi-bin/musicu.fcg", bytes.NewReader(raw))
	req.Header.Set("User-Agent", qqUA)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Referer", "https://y.qq.com/")
	if ck := q.cookieHeader(); ck != "" {
		req.Header.Set("Cookie", ck)
	}
	resp, err := q.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var res struct {
		Req1 struct {
			Data struct {
				Body struct {
					Song struct {
						List []struct {
							Mid    string `json:"mid"`
							Title  string `json:"title"`
							Name   string `json:"name"`
							Singer []struct {
								Name string `json:"name"`
							} `json:"singer"`
							Album struct {
								Name string `json:"name"`
							} `json:"album"`
							Pay struct {
								PayPlay  int `json:"payplay"`
								PayPlayU int `json:"pay_play"`
							} `json:"pay"`
						} `json:"list"`
					} `json:"song"`
				} `json:"body"`
			} `json:"data"`
		} `json:"req_1"`
	}
	if err := json.Unmarshal(body, &res); err != nil {
		return nil, err
	}
	var out []QQSong
	for _, s := range res.Req1.Data.Body.Song.List {
		title := s.Title
		if title == "" {
			title = s.Name
		}
		var singers []string
		for _, sg := range s.Singer {
			singers = append(singers, sg.Name)
		}
		out = append(out, QQSong{
			Mid:    s.Mid,
			Title:  title,
			Singer: strings.Join(singers, "/"),
			Album:  s.Album.Name,
			VIP:    s.Pay.PayPlay == 1 || s.Pay.PayPlayU == 1,
		})
	}
	return out, nil
}

func (q *QQClient) GetPlaylists() ([]QQPlaylist, error) {
	q.cfg.mu.Lock()
	uin := q.cfg.QQ.UIN
	q.cfg.mu.Unlock()
	if uin == "" {
		return []QQPlaylist{
			{ID: "top_26", Name: "热歌榜 (免登推荐)", Count: 30},
			{ID: "top_27", Name: "新歌榜 (免登推荐)", Count: 30},
			{ID: "top_4", Name: "流行指数榜", Count: 30},
		}, nil
	}
	u := fmt.Sprintf("https://c.y.qq.com/rsc/fcgi-bin/fcg_get_profile_homepage.fcg?cid=205360838&userid=%s&reqfrom=1&format=json", url.QueryEscape(uin))
	req, _ := http.NewRequest("GET", u, nil)
	req.Header.Set("User-Agent", qqUA)
	req.Header.Set("Referer", "https://y.qq.com/")
	if ck := q.cookieHeader(); ck != "" {
		req.Header.Set("Cookie", ck)
	}
	resp, err := q.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var res struct {
		Data struct {
			MyMusic []struct {
				ID    string `json:"id"`
				Title string `json:"title"`
				Num0  int    `json:"num0"`
			} `json:"mymusic"`
			MyDiss struct {
				List []struct {
					DissID   uint64 `json:"dissid"`
					Title    string `json:"title"`
					Subtitle string `json:"subtitle"`
				} `json:"list"`
			} `json:"mydiss"`
		} `json:"data"`
	}
	_ = json.Unmarshal(body, &res)

	var pls []QQPlaylist
	for _, m := range res.Data.MyMusic {
		if m.ID != "" && m.ID != "0" {
			pls = append(pls, QQPlaylist{ID: m.ID, Name: m.Title, Count: m.Num0})
		}
	}
	for _, d := range res.Data.MyDiss.List {
		if d.DissID > 0 {
			pls = append(pls, QQPlaylist{ID: strconv.FormatUint(d.DissID, 10), Name: d.Title})
		}
	}
	// Always append public charts so user always has instant playable songs
	pls = append(pls,
		QQPlaylist{ID: "top_26", Name: "热歌榜", Count: 30},
		QQPlaylist{ID: "top_27", Name: "新歌榜", Count: 30},
		QQPlaylist{ID: "top_4", Name: "流行指数榜", Count: 30},
	)
	return pls, nil
}

func (q *QQClient) GetPlaylistSongs(id string) ([]QQSong, error) {
	if strings.HasPrefix(id, "top_") {
		topID, _ := strconv.Atoi(strings.TrimPrefix(id, "top_"))
		return q.getToplistSongs(topID)
	}
	u := fmt.Sprintf("https://c.y.qq.com/qzone/fcg-bin/fcg_ucc_getcdinfo_byids_cp.fcg?type=1&json=1&utf8=1&onlysong=0&disstid=%s&format=json", url.QueryEscape(id))
	req, _ := http.NewRequest("GET", u, nil)
	req.Header.Set("User-Agent", qqUA)
	req.Header.Set("Referer", "https://y.qq.com/")
	if ck := q.cookieHeader(); ck != "" {
		req.Header.Set("Cookie", ck)
	}
	resp, err := q.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var res struct {
		CDList []struct {
			SongList []struct {
				SongMid  string `json:"songmid"`
				SongName string `json:"songname"`
				Singer   []struct {
					Name string `json:"name"`
				} `json:"singer"`
				Pay struct {
					PayPlay  int `json:"payplay"`
					PayPlayU int `json:"pay_play"`
				} `json:"pay"`
			} `json:"songlist"`
		} `json:"cdlist"`
	}
	if err := json.Unmarshal(body, &res); err != nil {
		return nil, err
	}
	var out []QQSong
	if len(res.CDList) > 0 {
		for _, s := range res.CDList[0].SongList {
			var sg []string
			for _, x := range s.Singer {
				sg = append(sg, x.Name)
			}
			out = append(out, QQSong{
				Mid:    s.SongMid,
				Title:  s.SongName,
				Singer: strings.Join(sg, "/"),
				VIP:    s.Pay.PayPlay == 1 || s.Pay.PayPlayU == 1,
			})
		}
	}
	return out, nil
}

func (q *QQClient) getToplistSongs(topID int) ([]QQSong, error) {
	payload := map[string]any{
		"detail": map[string]any{
			"module": "musicToplist.ToplistInfoServer",
			"method": "GetDetail",
			"param":  map[string]any{"topId": topID, "offset": 0, "num": 30},
		},
	}
	raw, _ := json.Marshal(payload)
	req, _ := http.NewRequest("POST", "https://u.y.qq.com/cgi-bin/musicu.fcg", bytes.NewReader(raw))
	req.Header.Set("User-Agent", qqUA)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Referer", "https://y.qq.com/")
	resp, err := q.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var res struct {
		Detail struct {
			Data struct {
				SongInfoList []struct {
					Mid    string `json:"mid"`
					Title  string `json:"title"`
					Singer []struct {
						Name string `json:"name"`
					} `json:"singer"`
					Pay struct {
						PayPlay  int `json:"payplay"`
						PayPlayU int `json:"pay_play"`
					} `json:"pay"`
				} `json:"songInfoList"`
			} `json:"data"`
		} `json:"detail"`
	}
	if err := json.Unmarshal(body, &res); err != nil {
		return nil, err
	}
	var out []QQSong
	for _, s := range res.Detail.Data.SongInfoList {
		var sg []string
		for _, x := range s.Singer {
			sg = append(sg, x.Name)
		}
		out = append(out, QQSong{
			Mid:    s.Mid,
			Title:  s.Title,
			Singer: strings.Join(sg, "/"),
			VIP:    s.Pay.PayPlay == 1 || s.Pay.PayPlayU == 1,
		})
	}
	return out, nil
}

func (q *QQClient) GetPlayURL(songMid string) (string, error) {
	q.cfg.mu.Lock()
	uin := q.cfg.QQ.UIN
	q.cfg.mu.Unlock()
	if uin == "" {
		uin = "0"
	}
	payload := map[string]any{
		"req_0": map[string]any{
			"module": "vkey.GetVkeyServer",
			"method": "CgiGetVkey",
			"param": map[string]any{
				"guid":      fmt.Sprintf("%d", 1000000000+rand.Intn(999999999)),
				"songmid":   []string{songMid},
				"songtype":  []int{0},
				"uin":       uin,
				"loginflag": 1,
				"platform":  "20",
			},
		},
	}
	raw, _ := json.Marshal(payload)
	req, _ := http.NewRequest("POST", "https://u.y.qq.com/cgi-bin/musicu.fcg", bytes.NewReader(raw))
	req.Header.Set("User-Agent", qqUA)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Referer", "https://y.qq.com/")
	if ck := q.cookieHeader(); ck != "" {
		req.Header.Set("Cookie", ck)
	}
	resp, err := q.http.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var res struct {
		Req0 struct {
			Data struct {
				SIP         []string `json:"sip"`
				MidURLInfo []struct {
					PURL string `json:"purl"`
				} `json:"midurlinfo"`
			} `json:"data"`
		} `json:"req_0"`
	}
	if err := json.Unmarshal(body, &res); err != nil {
		return "", err
	}
	if len(res.Req0.Data.MidURLInfo) == 0 || res.Req0.Data.MidURLInfo[0].PURL == "" {
		return "", fmt.Errorf("此歌曲受版权/VIP限制，无法获取直链")
	}
	base := "https://isure.stream.qqmusic.qq.com/"
	if len(res.Req0.Data.SIP) > 0 && res.Req0.Data.SIP[0] != "" {
		base = res.Req0.Data.SIP[0]
	}
	return base + res.Req0.Data.MidURLInfo[0].PURL, nil
}

func (q *QQClient) GetLyrics(songMid string) []LyricLine {
	u := fmt.Sprintf("https://c.y.qq.com/lyric/fcgi-bin/fcg_query_lyric_new.fcg?songmid=%s&format=json&nobase64=1", url.QueryEscape(songMid))
	req, _ := http.NewRequest("GET", u, nil)
	req.Header.Set("User-Agent", qqUA)
	req.Header.Set("Referer", "https://y.qq.com/")
	resp, err := q.http.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var res struct {
		Lyric string `json:"lyric"`
	}
	if json.Unmarshal(body, &res) != nil || res.Lyric == "" {
		return nil
	}
	var lines []LyricLine
	for _, raw := range strings.Split(res.Lyric, "\n") {
		raw = strings.TrimSpace(raw)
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
			lines = append(lines, LyricLine{Time: float64(min*60+sec) + frac, Text: text})
		}
	}
	sort.Slice(lines, func(i, j int) bool { return lines[i].Time < lines[j].Time })
	return lines
}
