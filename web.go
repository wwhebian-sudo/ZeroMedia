package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

type WebServer struct {
	app *App
}

func StartWebServer(app *App) {
	ws := &WebServer{app: app}
	mux := http.NewServeMux()
	mux.HandleFunc("/", ws.handleIndex)
	mux.HandleFunc("/api/status", ws.handleStatus)
	mux.HandleFunc("/api/control", ws.handleControl)
	mux.HandleFunc("/api/files", ws.handleFiles)
	mux.HandleFunc("/api/upload", ws.handleUpload)
	mux.HandleFunc("/api/delete", ws.handleDelete)
	mux.HandleFunc("/api/baidu/config", ws.handleBaiduConfig)
	mux.HandleFunc("/api/baidu/device", ws.handleBaiduDevice)
	mux.HandleFunc("/api/baidu/poll", ws.handleBaiduPoll)
	mux.HandleFunc("/api/baidu/refresh", ws.handleBaiduRefresh)
	mux.HandleFunc("/api/baidu/logout", ws.handleBaiduLogout)
	mux.HandleFunc("/api/baidu/list", ws.handleBaiduList)
	mux.HandleFunc("/api/cache/clear", ws.handleCacheClear)
	mux.HandleFunc("/api/qq/search", ws.handleQQSearch)
	mux.HandleFunc("/api/qq/play", ws.handleQQPlay)
	mux.HandleFunc("/api/qq/logout", ws.handleQQLogout)
	mux.HandleFunc("/api/radios", ws.handleRadios)
	mux.HandleFunc("/api/radios/m3u", ws.handleRadiosM3U)

	addr := fmt.Sprintf(":%d", app.cfg.WebPort)
	go func() {
		_ = http.ListenAndServe(addr, mux)
	}()
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(v)
}

func (ws *WebServer) handleStatus(w http.ResponseWriter, r *http.Request) {
	pct, chg := ReadBattery()
	st := ws.app.player.Snapshot()
	ws.app.cfg.mu.Lock()
	hasBaidu := ws.app.cfg.Baidu.BDUSS != "" || ws.app.cfg.Baidu.AccessToken != ""
	loginMode := ""
	if ws.app.cfg.Baidu.BDUSS != "" {
		loginMode = "BDUSS"
	} else if ws.app.cfg.Baidu.AccessToken != "" {
		loginMode = "OAuth"
	}
	appKey := ws.app.cfg.Baidu.AppKey
	rootDir := ws.app.cfg.Baidu.RootDir
	radioCount := len(ws.app.cfg.Radios)
	ws.app.cfg.mu.Unlock()
	cnt, csz := ws.app.baidu.CacheStats()
	writeJSON(w, map[string]any{
		"player":      st,
		"battery":     pct,
		"charging":    chg,
		"ip":          LocalIP(),
		"screen_off":  ws.app.screenOff,
		"baidu_auth":  hasBaidu,
		"baidu_mode":  loginMode,
		"baidu_key":   appKey,
		"baidu_root":  rootDir,
		"radio_count": radioCount,
		"cache_count": cnt,
		"cache_size":  FormatSize(csz),
	})
}

func (ws *WebServer) handleControl(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Action string `json:"action"`
		Value  int    `json:"value"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	switch body.Action {
	case "toggle":
		ws.app.player.TogglePause()
	case "next":
		ws.app.playNext(1)
	case "prev":
		ws.app.playNext(-1)
	case "stop":
		ws.app.player.Stop()
	case "vol":
		ws.app.cfg.Volume = body.Value
		ws.app.player.SetVolume(body.Value)
		_ = ws.app.cfg.Save()
	case "screen":
		ws.app.toggleScreenOff()
	}
	writeJSON(w, map[string]any{"ok": true})
}

func (ws *WebServer) handleFiles(w http.ResponseWriter, r *http.Request) {
	music := ScanMediaDir(ws.app.cfg.MusicDir, "audio")
	videos := ScanMediaDir(ws.app.cfg.VideoDir, "video")
	books := ScanMediaDir(ws.app.cfg.BookDir, "book")
	writeJSON(w, map[string]any{"music": music, "videos": videos, "books": books})
}

func (ws *WebServer) handleUpload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	_ = r.ParseMultipartForm(512 << 20)
	target := r.FormValue("target")
	dir := ws.app.cfg.MusicDir
	if target == "video" {
		dir = ws.app.cfg.VideoDir
	}
	files := r.MultipartForm.File["file"]
	saved := 0
	for _, fh := range files {
		base := filepath.Base(fh.Filename)
		if base == "" || base == "." || base == ".." {
			continue
		}
		if strings.HasSuffix(strings.ToLower(base), ".m3u") || strings.HasSuffix(strings.ToLower(base), ".m3u8") {
			f, err := fh.Open()
			if err == nil {
				data, _ := io.ReadAll(f)
				f.Close()
				parsed := ParseM3U(string(data))
				if len(parsed) > 0 {
					ws.app.cfg.mu.Lock()
					ws.app.cfg.Radios = append(ws.app.cfg.Radios, parsed...)
					ws.app.cfg.mu.Unlock()
					_ = ws.app.cfg.Save()
					saved++
				}
			}
			continue
		}
		dstDir := dir
		if IsVideoFile(base) {
			dstDir = ws.app.cfg.VideoDir
		} else if IsBookFile(base) {
			dstDir = ws.app.cfg.BookDir
		} else if IsAudioFile(base) || strings.HasSuffix(strings.ToLower(base), ".lrc") {
			dstDir = ws.app.cfg.MusicDir
		}
		src, err := fh.Open()
		if err != nil {
			continue
		}
		out, err := os.Create(filepath.Join(dstDir, base))
		if err != nil {
			src.Close()
			continue
		}
		_, _ = io.Copy(out, src)
		out.Close()
		src.Close()
		saved++
	}
	ws.app.reloadLocal()
	writeJSON(w, map[string]any{"ok": true, "saved": saved})
}

func (ws *WebServer) handleDelete(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Path string `json:"path"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	clean := filepath.Clean(body.Path)
	if !strings.HasPrefix(clean, ws.app.cfg.MusicDir) && !strings.HasPrefix(clean, ws.app.cfg.VideoDir) && !strings.HasPrefix(clean, ws.app.cfg.BookDir) {
		writeJSON(w, map[string]any{"ok": false, "error": "路径不允许"})
		return
	}
	err := os.Remove(clean)
	ws.app.reloadLocal()
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

func (ws *WebServer) handleBaiduConfig(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		ws.app.cfg.mu.Lock()
		bc := ws.app.cfg.Baidu
		ws.app.cfg.mu.Unlock()
		writeJSON(w, map[string]any{
			"app_key":    bc.AppKey,
			"has_secret": bc.SecretKey != "",
			"has_token":  bc.BDUSS != "" || bc.AccessToken != "",
			"root_dir":   bc.RootDir,
			"expires_at": bc.ExpiresAt,
		})
		return
	}
	var body struct {
		AppKey       string `json:"app_key"`
		SecretKey    string `json:"secret_key"`
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		RootDir      string `json:"root_dir"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	ws.app.cfg.mu.Lock()
	if body.AppKey != "" {
		ws.app.cfg.Baidu.AppKey = strings.TrimSpace(body.AppKey)
	}
	if body.SecretKey != "" {
		ws.app.cfg.Baidu.SecretKey = strings.TrimSpace(body.SecretKey)
	}
	if body.AccessToken != "" {
		ws.app.cfg.Baidu.AccessToken = strings.TrimSpace(body.AccessToken)
	}
	if body.RefreshToken != "" {
		ws.app.cfg.Baidu.RefreshToken = strings.TrimSpace(body.RefreshToken)
	}
	if body.RootDir != "" {
		rd := strings.TrimSpace(body.RootDir)
		if !strings.HasPrefix(rd, "/") {
			rd = "/" + rd
		}
		ws.app.cfg.Baidu.RootDir = rd
	}
	ws.app.cfg.mu.Unlock()
	_ = ws.app.cfg.Save()
	writeJSON(w, map[string]any{"ok": true})
}

func (ws *WebServer) handleBaiduDevice(w http.ResponseWriter, r *http.Request) {
	resp, err := ws.app.baidu.StartDeviceAuth()
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, map[string]any{"ok": true, "data": resp})
}

func (ws *WebServer) handleBaiduPoll(w http.ResponseWriter, r *http.Request) {
	var body struct {
		DeviceCode string `json:"device_code"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	done, err := ws.app.baidu.PollDeviceToken(body.DeviceCode)
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, map[string]any{"ok": true, "authorized": done})
}

func (ws *WebServer) handleBaiduRefresh(w http.ResponseWriter, r *http.Request) {
	if err := ws.app.baidu.RefreshToken(); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

func (ws *WebServer) handleBaiduLogout(w http.ResponseWriter, r *http.Request) {
	ws.app.baidu.Logout()
	writeJSON(w, map[string]any{"ok": true})
}

func (ws *WebServer) handleBaiduList(w http.ResponseWriter, r *http.Request) {
	dir := r.URL.Query().Get("dir")
	if dir == "" {
		dir = "/"
	}
	items, err := ws.app.baidu.List(dir)
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, map[string]any{"ok": true, "count": len(items), "items": items})
}

func (ws *WebServer) handleCacheClear(w http.ResponseWriter, r *http.Request) {
	_ = ws.app.baidu.ClearCache()
	writeJSON(w, map[string]any{"ok": true})
}

func (ws *WebServer) handleQQSearch(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query().Get("q")
	songs, err := ws.app.qq.Search(q)
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, map[string]any{"ok": true, "songs": songs})
}

func (ws *WebServer) handleQQPlay(w http.ResponseWriter, r *http.Request) {
	var s QQSong
	_ = json.NewDecoder(r.Body).Decode(&s)
	if s.Mid == "" {
		writeJSON(w, map[string]any{"ok": false, "error": "缺少 songmid"})
		return
	}
	it := MediaItem{Name: s.Title, Path: s.Mid, Sub: s.Singer, Kind: "audio", Source: "qq"}
	ws.app.playQueueItem([]MediaItem{it}, 0, ViewQQPlaylists)
	ws.app.render()
	writeJSON(w, map[string]any{"ok": true})
}

func (ws *WebServer) handleQQLogout(w http.ResponseWriter, r *http.Request) {
	ws.app.qq.Logout()
	writeJSON(w, map[string]any{"ok": true})
}

func (ws *WebServer) handleRadios(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		ws.app.cfg.mu.Lock()
		list := append([]RadioStation{}, ws.app.cfg.Radios...)
		ws.app.cfg.mu.Unlock()
		writeJSON(w, map[string]any{"radios": list})
		return
	}
	var body struct {
		Action string       `json:"action"`
		Index  int          `json:"index"`
		Item   RadioStation `json:"item"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	ws.app.cfg.mu.Lock()
	switch body.Action {
	case "add":
		if body.Item.URL != "" {
			if body.Item.Name == "" {
				body.Item.Name = body.Item.URL
			}
			ws.app.cfg.Radios = append(ws.app.cfg.Radios, body.Item)
		}
	case "delete":
		if body.Index >= 0 && body.Index < len(ws.app.cfg.Radios) {
			ws.app.cfg.Radios = append(ws.app.cfg.Radios[:body.Index], ws.app.cfg.Radios[body.Index+1:]...)
		}
	case "reset":
		ws.app.cfg.Radios = defaultRadios()
	}
	ws.app.cfg.mu.Unlock()
	_ = ws.app.cfg.Save()
	writeJSON(w, map[string]any{"ok": true})
}

func (ws *WebServer) handleRadiosM3U(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		ws.app.cfg.mu.Lock()
		txt := ExportM3U(ws.app.cfg.Radios)
		ws.app.cfg.mu.Unlock()
		w.Header().Set("Content-Type", "audio/x-mpegurl; charset=utf-8")
		w.Header().Set("Content-Disposition", "attachment; filename=zeromedia_radios.m3u")
		_, _ = w.Write([]byte(txt))
		return
	}
	data, _ := io.ReadAll(r.Body)
	stations := ParseM3U(string(data))
	if len(stations) == 0 {
		writeJSON(w, map[string]any{"ok": false, "error": "未解析到有效电台"})
		return
	}
	ws.app.cfg.mu.Lock()
	ws.app.cfg.Radios = stations
	ws.app.cfg.mu.Unlock()
	_ = ws.app.cfg.Save()
	writeJSON(w, map[string]any{"ok": true, "count": len(stations)})
}

func (ws *WebServer) handleIndex(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(webIndexHTML))
}

const webIndexHTML = `<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>ZeroMedia 控制台</title>
<style>
:root{--bg:#0b0d12;--card:#141821;--line:#232938;--text:#eef2f7;--sub:#8b95a7;--acc:#38bdf8;--ok:#34d399;--err:#f87171}
*{box-sizing:border-box}body{margin:0;background:var(--bg);color:var(--text);font-family:-apple-system,BlinkMacSystemFont,"Segoe UI","Noto Sans CJK SC",sans-serif;padding:18px}
.wrap{max-width:760px;margin:0 auto}
header{display:flex;justify-content:space-between;align-items:center;margin-bottom:16px}
h1{font-size:20px;margin:0;letter-spacing:.5px}h1 span{color:var(--acc)}
.pill{font-size:12px;color:var(--sub);background:var(--card);border:1px solid var(--line);padding:4px 10px;border-radius:99px}
.tabs{display:flex;gap:8px;margin-bottom:14px;flex-wrap:wrap}
.tab{background:var(--card);border:1px solid var(--line);color:var(--sub);padding:8px 14px;border-radius:10px;cursor:pointer;font-size:13px}
.tab.active{color:#04121c;background:var(--acc);border-color:var(--acc);font-weight:600}
.card{background:var(--card);border:1px solid var(--line);border-radius:14px;padding:16px;margin-bottom:14px}
.row{display:flex;gap:8px;align-items:center;flex-wrap:wrap}
button{background:#1d2433;color:var(--text);border:1px solid var(--line);padding:8px 13px;border-radius:9px;cursor:pointer;font-size:13px}
button.pri{background:var(--acc);color:#04121c;border-color:var(--acc);font-weight:600}
button.danger{color:var(--err)}
input,textarea,select{width:100%;background:#0e1118;color:var(--text);border:1px solid var(--line);border-radius:9px;padding:9px 11px;font-size:13px;margin:5px 0 10px}
.list-item{display:flex;justify-content:space-between;align-items:center;padding:8px 0;border-bottom:1px solid #1c2230;font-size:13px;gap:8px}
.list-item:last-child{border-bottom:0}.muted{color:var(--sub);font-size:12px}
.hide{display:none}.drop{border:1px dashed var(--acc);border-radius:12px;padding:22px;text-align:center;color:var(--sub);cursor:pointer;margin-bottom:10px}
#toast{position:fixed;bottom:18px;right:18px;background:#1d2433;border:1px solid var(--acc);padding:9px 14px;border-radius:10px;font-size:13px;display:none}
</style>
</head>
<body>
<div class="wrap">
  <header>
    <h1>Zero<span>Media</span></h1>
    <div class="pill" id="sysInfo">连接中...</div>
  </header>
  <div class="tabs">
    <div class="tab active" onclick="showTab('ctl',this)">遥控</div>
    <div class="tab" onclick="showTab('files',this)">传文件</div>
    <div class="tab" onclick="showTab('baidu',this)">百度网盘</div>
    <div class="tab" onclick="showTab('radio',this)">电台 / M3U</div>
    <div class="tab" onclick="showTab('qq',this)">QQ音乐</div>
  </div>

  <div id="tab-ctl" class="card">
    <div id="nowTitle" style="font-size:16px;font-weight:600;margin-bottom:4px">当前空闲</div>
    <div id="nowMeta" class="muted" style="margin-bottom:12px">--:-- / --:--</div>
    <div class="row" style="margin-bottom:12px">
      <button onclick="ctl('prev')">上一首</button>
      <button class="pri" onclick="ctl('toggle')">播放 / 暂停</button>
      <button onclick="ctl('next')">下一首</button>
      <button onclick="ctl('stop')">停止</button>
      <button onclick="ctl('screen')">息屏切换</button>
    </div>
    <div class="row">
      <span class="muted">音量</span>
      <input type="range" id="volRange" min="0" max="100" value="80" style="flex:1;margin:0" onchange="ctl('vol',+this.value)">
      <span id="volVal" class="muted" style="width:36px">80%</span>
      <button onclick="clearCache()">清理缓存 <span id="cacheInfo" class="muted"></span></button>
    </div>
  </div>

  <div id="tab-files" class="hide">
    <div class="card">
      <div class="drop" onclick="document.getElementById('fileIn').click()">点击或拖拽上传音乐 / 视频 / LRC 歌词 / M3U 歌单</div>
      <input id="fileIn" type="file" multiple class="hide" onchange="uploadFiles(this.files)">
      <div class="muted" id="upStatus">自动按后缀分类保存到 ~/Music 或 ~/Videos</div>
    </div>
    <div class="card"><div style="font-weight:600;margin-bottom:8px">音乐</div><div id="musicList"></div></div>
    <div class="card"><div style="font-weight:600;margin-bottom:8px">视频</div><div id="videoList"></div></div>
    <div class="card"><div style="font-weight:600;margin-bottom:8px">电子书</div><div id="bookList"></div></div>
  </div>

  <div id="tab-baidu" class="hide">
    <div class="card">
      <div style="font-weight:600;margin-bottom:6px">百度网盘开放平台直连 (xpan)</div>
      <div class="muted" id="baiduStatus" style="margin-bottom:10px">状态：未授权</div>
      <label class="muted">AppKey</label><input id="bdKey" placeholder="你的百度开放平台 AppKey">
      <label class="muted">SecretKey</label><input id="bdSec" type="password" placeholder="SecretKey（留空保持不变）">
      <label class="muted">默认目录</label><input id="bdRoot" placeholder="/" value="/">
      <div class="row" style="margin-bottom:10px">
        <button class="pri" onclick="saveBaidu()">保存配置</button>
        <button onclick="startDeviceAuth()">生成设备授权码</button>
        <button onclick="refreshBaidu()">刷新 Token</button>
        <button class="danger" onclick="logoutBaidu()">退出登录</button>
      </div>
      <div id="deviceBox" class="hide" style="background:#0e1118;border:1px solid var(--acc);border-radius:10px;padding:12px;margin-top:8px">
        <div class="muted">请打开 <a id="devUrl" href="#" target="_blank" style="color:var(--acc)"></a> 输入授权码：</div>
        <div id="devCode" style="font-size:22px;font-weight:700;letter-spacing:3px;color:var(--acc);margin:6px 0"></div>
        <button class="pri" onclick="pollDevice()">我已授权，获取 Token</button>
      </div>
      <hr style="border:0;border-top:1px solid var(--line);margin:14px 0">
      <label class="muted">也可以直接粘贴 AccessToken</label>
      <input id="bdTok" placeholder="access_token（可选）">
      <button onclick="saveBaiduToken()">保存 Token</button>
    </div>
  </div>

  <div id="tab-radio" class="hide">
    <div class="card">
      <div style="font-weight:600;margin-bottom:8px">添加电台</div>
      <input id="rName" placeholder="电台名称">
      <input id="rURL" placeholder="流地址 (http/https mp3/aac/m3u8)">
      <div class="row"><button class="pri" onclick="addRadio()">添加</button><button onclick="location.href='/api/radios/m3u'">导出 M3U</button></div>
    </div>
    <div class="card">
      <div style="font-weight:600;margin-bottom:6px">导入 M3U 文本</div>
      <textarea id="m3uText" rows="4" placeholder="#EXTM3U&#10;#EXTINF:-1,示例电台&#10;https://..."></textarea>
      <button onclick="importM3U()">覆盖导入 M3U</button>
    </div>
    <div class="card"><div style="font-weight:600;margin-bottom:8px">电台列表</div><div id="radioList"></div></div>
  </div>

  <div id="tab-qq" class="hide">
    <div class="card">
      <div style="font-weight:600;margin-bottom:8px">QQ音乐搜索点歌（在 Zero 播放）</div>
      <div class="row" style="margin-bottom:8px">
        <input id="qqQuery" placeholder="输入歌名或歌手，如 周杰伦" style="flex:1;margin:0">
        <button class="pri" onclick="qqSearch()">搜索</button>
        <button class="danger" onclick="qqLogout()">退出QQ</button>
      </div>
      <div id="qqList"><div class="muted">搜索后点击即可直接在 Cardputer Zero 播放</div></div>
    </div>
  </div>
</div>
<div id="toast"></div>
<script>
let deviceCode = '';
function toast(m){const t=document.getElementById('toast');t.textContent=m;t.style.display='block';setTimeout(()=>t.style.display='none',2200)}
function showTab(id,el){
  document.querySelectorAll('[id^="tab-"]').forEach(d=>d.classList.add('hide'));
  document.getElementById('tab-'+id).classList.remove('hide');
  document.querySelectorAll('.tab').forEach(t=>t.classList.remove('active'));
  el.classList.add('active');
  if(id==='files') loadFiles();
  if(id==='baidu') loadBaidu();
  if(id==='radio') loadRadios();
}
function fmt(s){s=Math.max(0,Math.floor(s||0));const m=Math.floor(s/60),ss=s%60;return String(m).padStart(2,'0')+':'+String(ss).padStart(2,'0')}
async function pollStatus(){
  try{
    const d=await (await fetch('/api/status')).json();
    document.getElementById('sysInfo').textContent=d.ip+' · 电量 '+d.battery+'%'+(d.charging?'⚡':'');
    const p=d.player||{};
    document.getElementById('nowTitle').textContent=p.active?(p.media_title||p.title):'当前空闲';
    document.getElementById('nowMeta').textContent=p.active?(p.kind.toUpperCase()+' · '+fmt(p.position)+' / '+(p.duration?fmt(p.duration):'LIVE')+(p.paused?' · 已暂停':'')):'等待播放';
    document.getElementById('volRange').value=p.volume??80;
    document.getElementById('volVal').textContent=(p.volume??80)+'%';
    document.getElementById('cacheInfo').textContent=d.cache_size?'('+d.cache_size+')':'';
  }catch(e){}
}
async function ctl(action,value){await fetch('/api/control',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({action,value:value||0})});setTimeout(pollStatus,200)}
async function loadFiles(){
  const d=await (await fetch('/api/files')).json();
  const render=(arr,el)=>{
    el.innerHTML=(arr||[]).map(f=>'<div class="list-item"><span style="overflow:hidden;text-overflow:ellipsis;white-space:nowrap">'+f.Name+'</span><button class="danger" onclick="delFile('+JSON.stringify(f.Path).replace(/"/g,'&quot;')+')">删除</button></div>').join('')||'<div class="muted">暂无文件</div>';
  };
  render(d.music,document.getElementById('musicList'));
  render(d.videos,document.getElementById('videoList'));
  render(d.books,document.getElementById('bookList'));
}
async function uploadFiles(files){
  if(!files||!files.length) return;
  const fd=new FormData();
  for(const f of files) fd.append('file',f);
  document.getElementById('upStatus').textContent='上传中...';
  const res=await (await fetch('/api/upload',{method:'POST',body:fd})).json();
  document.getElementById('upStatus').textContent='已保存 '+res.saved+' 个文件';
  toast('上传完成');
  loadFiles();
}
async function delFile(path){
  if(!confirm('确认删除？'))return;
  await fetch('/api/delete',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({path})});
  loadFiles();
}
async function loadBaidu(){
  const d=await (await fetch('/api/baidu/config')).json();
  document.getElementById('bdKey').value=d.app_key||'';
  document.getElementById('bdRoot').value=d.root_dir||'/';
  document.getElementById('baiduStatus').textContent='状态：'+(d.has_token?'已授权 ✅':'未授权');
}
async function saveBaidu(){
  await fetch('/api/baidu/config',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({app_key:bdKey.value,secret_key:bdSec.value,root_dir:bdRoot.value})});
  toast('已保存');loadBaidu();
}
async function saveBaiduToken(){
  await fetch('/api/baidu/config',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({access_token:bdTok.value})});
  toast('Token 已保存');loadBaidu();
}
async function startDeviceAuth(){
  await saveBaidu();
  const r=await (await fetch('/api/baidu/device',{method:'POST'})).json();
  if(!r.ok){toast(r.error);return;}
  deviceCode=r.data.device_code;
  devUrl.href=r.data.verification_url;devUrl.textContent=r.data.verification_url;
  devCode.textContent=r.data.user_code;
  deviceBox.classList.remove('hide');
}
async function pollDevice(){
  const r=await (await fetch('/api/baidu/poll',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({device_code:deviceCode})})).json();
  if(!r.ok){toast(r.error);return;}
  if(r.authorized){toast('百度网盘授权成功！');deviceBox.classList.add('hide');loadBaidu();}
  else toast('尚未确认授权，请先在百度页面输入授权码');
}
async function refreshBaidu(){
  const r=await (await fetch('/api/baidu/refresh',{method:'POST'})).json();
  toast(r.ok?'刷新成功':r.error);loadBaidu();
}
async function logoutBaidu(){
  if(!confirm('确认退出百度网盘登录？'))return;
  await fetch('/api/baidu/logout',{method:'POST'});
  toast('已退出');loadBaidu();
}
async function clearCache(){
  await fetch('/api/cache/clear',{method:'POST'});
  toast('缓存已清理');pollStatus();
}
async function qqSearch(){
  const q=document.getElementById('qqQuery').value.trim();
  if(!q)return;
  const r=await (await fetch('/api/qq/search?q='+encodeURIComponent(q))).json();
  if(!r.ok){toast(r.error);return;}
  qqList.innerHTML=(r.songs||[]).map(s=>'<div class="list-item"><div style="min-width:0"><div style="font-weight:500">'+s.title+(s.vip?' <span style="color:#fbbf24;font-size:11px;border:1px solid #fbbf24;border-radius:4px;padding:0 4px">VIP</span>':'')+'</div><div class="muted">'+s.singer+'</div></div><button class="pri" onclick=\'qqPlay('+JSON.stringify(s)+')\'>播放</button></div>').join('')||'<div class="muted">无结果</div>';
}
async function qqPlay(s){
  await fetch('/api/qq/play',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify(s)});
  toast('已在 Zero 播放：'+s.title);
}
async function qqLogout(){
  await fetch('/api/qq/logout',{method:'POST'});
  toast('已退出 QQ音乐');
}
async function loadRadios(){
  const d=await (await fetch('/api/radios')).json();
  radioList.innerHTML=(d.radios||[]).map((s,i)=>'<div class="list-item"><div style="min-width:0"><div style="font-weight:500">'+s.name+'</div><div class="muted" style="overflow:hidden;text-overflow:ellipsis;white-space:nowrap">'+s.url+'</div></div><button class="danger" onclick="delRadio('+i+')">删除</button></div>').join('');
}
async function addRadio(){
  await fetch('/api/radios',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({action:'add',item:{name:rName.value,url:rURL.value}})});
  rName.value='';rURL.value='';toast('已添加');loadRadios();
}
async function delRadio(i){
  await fetch('/api/radios',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({action:'delete',index:i})});
  loadRadios();
}
async function importM3U(){
  const r=await (await fetch('/api/radios/m3u',{method:'POST',body:m3uText.value})).json();
  toast(r.ok?'已导入 '+r.count+' 个电台':r.error);loadRadios();
}
setInterval(pollStatus,2000);pollStatus();
</script>
</body></html>`
