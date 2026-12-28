package main

import (
	"fmt"
	"image"
	"math/rand"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

type View int

const (
	ViewHome View = iota
	ViewMusicList
	ViewVideoList
	ViewRadioList
	ViewBookList
	ViewBookRead
	ViewBookChapters
	ViewBaiduList
	ViewBaiduQR
	ViewQQQR
	ViewQQPlaylists
	ViewQQSongs
	ViewNowPlaying
	ViewSettings
	ViewVideoPlay
)

type App struct {
	mu           sync.Mutex
	cfg          *Config
	fb           *FB
	player       *Player
	baidu        *BaiduClient
	qq           *QQClient
	view         View
	prevView     View
	homeIdx      int
	musicIdx     int
	videoIdx     int
	radioIdx     int
	bookIdx      int
	baiduIdx     int
	setIdx       int
	musicItems   []MediaItem
	videoItems   []MediaItem
	bookItems    []MediaItem
	bookTitle    string
	bookKey      string
	bookText     string
	bookPages    [][]string
	bookPage     int
	bookFont     int
	bookChaps    []BookChapter
	chapIdx      int
	baiduItems    []MediaItem
	baiduDir      string
	baiduDirCache map[string][]MediaItem
	baiduLoading  bool
	baiduErr      string
	marqueeTick   int
	qrImg        image.Image
	qrState      string
	qrStatus     string
	qrStop       chan struct{}
	qqQRImg      image.Image
	qqQRMode     string // "wx" or "qq"
	qqQRState    string
	qqQRStatus   string
	qqQRStop     chan struct{}
	qqPlaylists  []QQPlaylist
	qqSongs      []QQSong
	qqPlIdx      int
	qqSongIdx    int
	qqPlID       string
	qqPlTitle    string
	qqFreeOnly   bool
	queue        []MediaItem
	queueIdx     int
	lyrics       []LyricLine
	discAngle    float64
	osdUntil     time.Time
	toastMsg     string
	toastUntil   time.Time
	screenOff    bool
	savedBL      int
	escDownAt    time.Time
	sleepUntil   time.Time
	sleepIdx     int
	renderMu     sync.Mutex
	quit         bool
}

func main() {
	cfg := LoadConfig()
	fb, err := OpenFB()
	if err != nil {
		fmt.Fprintf(os.Stderr, "OpenFB failed: %v\n", err)
		os.Exit(1)
	}
	defer fb.Close()

	app := &App{
		cfg:      cfg,
		fb:       fb,
		player:   NewPlayer(cfg.Volume),
		baidu:    NewBaiduClient(cfg),
		qq:       NewQQClient(cfg),
		view:          ViewHome,
		baiduDir:      cfg.Baidu.RootDir,
		baiduDirCache: map[string][]MediaItem{},
		bookFont:      cfg.BookFont,
		savedBL:  ReadBacklight(),
	}
	if app.savedBL <= 0 {
		app.savedBL = 80
	}

	app.reloadLocal()

	app.player.videoOnOSD = func(raw []byte) {
		if app.view == ViewVideoPlay {
			app.renderVideoOSD(raw)
		}
	}
	app.player.videoDone = func(ended bool, pos float64) {
		st := app.player.Snapshot()
		if st.Path != "" {
			if ended {
				app.cfg.SetResume(st.Path, 0)
			} else {
				app.cfg.SetResume(st.Path, pos)
			}
		}
		if app.view == ViewVideoPlay {
			app.view = app.prevView
			if app.view == ViewVideoPlay {
				app.view = ViewVideoList
			}
			app.render()
		}
	}
	app.player.audioEnded = func() {
		app.playNext(1)
	}

	StartWebServer(app)

	keyCh := make(chan KeyEvent, 32)
	stopCh := make(chan struct{})
	StartInputReader(keyCh, stopCh)

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)

	app.render()

	ticker := time.NewTicker(120 * time.Millisecond)
	defer ticker.Stop()

	for !app.quit {
		select {
		case <-sigCh:
			app.quit = true
		case ev := <-keyCh:
			app.handleKey(ev)
			app.render()
		case <-ticker.C:
			if !app.escDownAt.IsZero() {
				held := time.Since(app.escDownAt)
				if held >= 2*time.Second {
					app.quit = true
					break
				}
				if held >= 250*time.Millisecond {
					app.toast(fmt.Sprintf("长按 Esc 退出 %.1fs / 2.0s", held.Seconds()))
					app.render()
				}
			}
			if !app.sleepUntil.IsZero() && time.Now().After(app.sleepUntil) {
				app.sleepUntil = time.Time{}
				app.sleepIdx = 0
				app.player.Stop()
				if !app.screenOff {
					app.toggleScreenOff()
				}
			}
			st := app.player.Snapshot()
			if st.Active && !st.Paused && (st.Kind == "audio" || st.Kind == "radio") {
				app.discAngle += 0.14
				if app.view == ViewNowPlaying {
					app.render()
				}
			} else if app.view == ViewMusicList || app.view == ViewVideoList || app.view == ViewRadioList || app.view == ViewBookList || app.view == ViewBaiduList || app.view == ViewQQPlaylists || app.view == ViewQQSongs {
				app.marqueeTick++
				if app.marqueeTick%3 == 0 {
					app.render()
				}
			} else if app.toastMsg != "" && time.Now().After(app.toastUntil) {
				app.toastMsg = ""
				app.render()
			}
		}
	}

	close(stopCh)
	if app.screenOff {
		SetBacklight(app.savedBL)
	}
	app.player.Shutdown()
}

func (a *App) reloadLocal() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.musicItems = ScanMediaDir(a.cfg.MusicDir, "audio")
	a.videoItems = ScanMediaDir(a.cfg.VideoDir, "video")
	a.bookItems = ScanMediaDir(a.cfg.BookDir, "book")
	if a.musicIdx >= len(a.musicItems) {
		a.musicIdx = 0
	}
	if a.videoIdx >= len(a.videoItems) {
		a.videoIdx = 0
	}
	if a.bookIdx >= len(a.bookItems) {
		a.bookIdx = 0
	}
}

func (a *App) radioMediaItems() []MediaItem {
	a.cfg.mu.Lock()
	defer a.cfg.mu.Unlock()
	out := make([]MediaItem, 0, len(a.cfg.Radios))
	for _, r := range a.cfg.Radios {
		out = append(out, MediaItem{
			Name:   r.Name,
			Path:   r.URL,
			Source: "radio",
			Kind:   "audio",
			Sub:    r.Group,
		})
	}
	return out
}

func (a *App) toast(msg string) {
	a.toastMsg = msg
	a.toastUntil = time.Now().Add(2200 * time.Millisecond)
}

func (a *App) toggleScreenOff() {
	if a.screenOff {
		a.screenOff = false
		SetBacklight(a.savedBL)
		a.render()
	} else {
		bl := ReadBacklight()
		if bl > 0 {
			a.savedBL = bl
		}
		a.screenOff = true
		SetBacklight(0)
	}
}

func (a *App) loadBaiduDir(dir string) {
	a.loadBaiduDirOpt(dir, false)
}

func (a *App) loadBaiduDirOpt(dir string, force bool) {
	if dir == "" {
		dir = "/"
	}
	a.baiduDir = dir
	a.cfg.mu.Lock()
	a.cfg.Baidu.RootDir = dir
	a.cfg.mu.Unlock()
	_ = a.cfg.Save()
	a.baiduIdx = 0
	a.baiduErr = ""
	if !force {
		a.mu.Lock()
		cached, ok := a.baiduDirCache[dir]
		a.mu.Unlock()
		if ok {
			a.baiduItems = cached
			a.baiduLoading = false
			a.render()
			return
		}
	}
	a.baiduLoading = true
	a.render()
	go func() {
		items, err := a.baidu.List(dir)
		a.mu.Lock()
		a.baiduLoading = false
		if err != nil {
			if err == ErrBaiduExpired {
				a.toast("登录已过期，请重新扫码")
				a.baiduItems = nil
				a.baiduLoading = false
				a.mu.Unlock()
				a.openBaiduQR()
				return
			}
			a.baiduErr = err.Error()
			a.baiduItems = nil
		} else {
			a.baiduItems = items
			a.baiduDirCache[dir] = items
			a.baiduErr = ""
		}
		a.mu.Unlock()
		a.render()
	}()
}

func (a *App) playQueueItem(queue []MediaItem, idx int, fromView View) {
	if idx < 0 || idx >= len(queue) {
		return
	}
	it := queue[idx]
	a.queue = queue
	a.queueIdx = idx
	a.lyrics = nil

	if it.Kind == "video" {
		a.prevView = fromView
		a.view = ViewVideoPlay
		a.osdUntil = time.Now().Add(3 * time.Second)
		go func() {
			playURL := it.Path
			ua := ""
			cookie := ""
			if it.Source == "baidu" {
				dl, bua, ck, err := a.baidu.GetStreamURL(it)
				if err != nil {
					a.toast("获取视频直链失败")
					a.view = fromView
					a.render()
					return
				}
				playURL = dl
				ua = bua
				cookie = ck
			}
			resume := a.cfg.GetResume(it.Path)
			if err := a.player.PlayVideo(playURL, it.Name, it.Source, ua, cookie, resume); err != nil {
				a.toast("视频启动失败: " + err.Error())
				a.view = fromView
				a.render()
			}
		}()
		return
	}

	// Audio or Radio
	a.prevView = fromView
	a.view = ViewNowPlaying
	go func() {
		playURL := it.Path
		ua := ""
		cookie := ""
		kind := "audio"
		if it.Source == "radio" {
			kind = "radio"
		} else if it.Source == "local" {
			a.lyrics = LoadLRCFor(it.Path)
		} else if it.Source == "qq" {
			dl, err := a.qq.GetPlayURL(it.Path)
			if err != nil {
				a.toast(err.Error())
				return
			}
			playURL = dl
			a.lyrics = a.qq.GetLyrics(it.Path)
		} else if it.Source == "baidu" {
			cached := a.baidu.CachedPath(it)
			if st, err := os.Stat(cached); err == nil && st.Size() > 1024 {
				playURL = cached
			} else {
				dl, bua, ck, err := a.baidu.GetStreamURL(it)
				if err != nil {
					a.toast("网盘获取直链失败")
					return
				}
				playURL = dl
				ua = bua
				cookie = ck
				if a.cfg.AutoCacheAudio {
					a.baidu.CacheInBackground(it, dl, ck)
				}
			}
		}
		if err := a.player.PlayAudio(playURL, it.Name, it.Sub, it.Source, kind, ua, cookie, 0); err != nil {
			a.toast("播放失败: " + err.Error())
		}
		a.render()
	}()
}

func (a *App) playNext(dir int) {
	if len(a.queue) == 0 {
		return
	}
	next := a.queueIdx
	switch a.cfg.PlayMode {
	case PlayRepeat:
		// stay on current
	case PlayShuf:
		if len(a.queue) > 1 {
			next = rand.Intn(len(a.queue))
		}
	default:
		next = (a.queueIdx + dir + len(a.queue)) % len(a.queue)
	}
	// Skip directories in baidu queue
	for i := 0; i < len(a.queue); i++ {
		if a.queue[next].Kind != "dir" {
			break
		}
		next = (next + dir + len(a.queue)) % len(a.queue)
	}
	a.playQueueItem(a.queue, next, a.prevView)
}

func (a *App) adjustVol(delta int) {
	a.cfg.Volume += delta
	if a.cfg.Volume < 0 {
		a.cfg.Volume = 0
	}
	if a.cfg.Volume > 100 {
		a.cfg.Volume = 100
	}
	a.player.SetVolume(a.cfg.Volume)
	_ = a.cfg.Save()
	a.toast(fmt.Sprintf("音量 %d%%", a.cfg.Volume))
}

func (a *App) handleKey(ev KeyEvent) {
	// Any key wakes screen from sleep mode
	if a.screenOff {
		a.toggleScreenOff()
		return
	}
	// Handle Esc press/release for 2-second hold-to-quit (short press = Back)
	if ev.Name == "esc_down" {
		if a.escDownAt.IsZero() {
			a.escDownAt = time.Now()
		}
		return
	}
	if ev.Name == "esc_up" {
		if !a.escDownAt.IsZero() && time.Since(a.escDownAt) < 2*time.Second {
			a.escDownAt = time.Time{}
			a.toastMsg = ""
			a.handleKey(KeyEvent{Name: "esc"})
			return
		}
		a.escDownAt = time.Time{}
		return
	}

	// Global volume / brightness / media keys (Cardputer Zero Fn layer)
	switch ev.Name {
	case "volup":
		a.adjustVol(5)
		a.osdUntil = time.Now().Add(2500 * time.Millisecond)
		return
	case "voldown":
		a.adjustVol(-5)
		a.osdUntil = time.Now().Add(2500 * time.Millisecond)
		return
	case "mute":
		if a.cfg.Volume > 0 {
			a.cfg.Volume = 0
			a.player.SetVolume(0)
			a.toast("已静音")
		} else {
			a.cfg.Volume = 70
			a.player.SetVolume(70)
			a.toast("取消静音 70%")
		}
		return
	case "prev":
		a.playNext(-1)
		return
	case "next":
		a.playNext(1)
		return
	case "brup":
		bl := ReadBacklight() + 10
		if bl > 100 {
			bl = 100
		}
		SetBacklight(bl)
		a.savedBL = bl
		a.toast(fmt.Sprintf("亮度 %d%%", bl))
		return
	case "brdown":
		bl := ReadBacklight() - 10
		if bl < 10 {
			bl = 10
		}
		SetBacklight(bl)
		a.savedBL = bl
		a.toast(fmt.Sprintf("亮度 %d%%", bl))
		return
	}
	if ev.Name == "char" && (ev.Ch == '=' || ev.Ch == '+') {
		a.adjustVol(5)
		a.osdUntil = time.Now().Add(2500 * time.Millisecond)
		return
	}
	if ev.Name == "char" && ev.Ch == '-' {
		a.adjustVol(-5)
		a.osdUntil = time.Now().Add(2500 * time.Millisecond)
		return
	}

	// Global P key jumps back to Now Playing when audio/radio is active
	if ev.Name == "char" && ev.Ch == 'p' && a.view != ViewNowPlaying && a.view != ViewVideoPlay && a.player.Snapshot().Active {
		a.prevView = a.view
		a.view = ViewNowPlaying
		return
	}

	switch a.view {
	case ViewHome:
		a.keyHome(ev)
	case ViewMusicList:
		a.keyList(ev, a.musicItems, &a.musicIdx, ViewMusicList)
	case ViewVideoList:
		a.keyList(ev, a.videoItems, &a.videoIdx, ViewVideoList)
	case ViewRadioList:
		a.keyList(ev, a.radioMediaItems(), &a.radioIdx, ViewRadioList)
	case ViewBookList:
		a.keyBookList(ev)
	case ViewBookRead:
		a.keyBookRead(ev)
	case ViewBookChapters:
		a.keyBookChapters(ev)
	case ViewBaiduList:
		a.keyBaidu(ev)
	case ViewBaiduQR:
		a.keyBaiduQR(ev)
	case ViewQQQR:
		a.keyQQQR(ev)
	case ViewQQPlaylists:
		a.keyQQPlaylists(ev)
	case ViewQQSongs:
		a.keyQQSongs(ev)
	case ViewNowPlaying:
		a.keyNowPlaying(ev)
	case ViewVideoPlay:
		a.keyVideoPlay(ev)
	case ViewSettings:
		a.keySettings(ev)
	}
}

func (a *App) keyHome(ev KeyEvent) {
	switch ev.Name {
	case "left":
		if a.homeIdx > 0 {
			a.homeIdx--
		}
	case "right":
		if a.homeIdx < 6 {
			a.homeIdx++
		}
	case "up":
		if a.homeIdx >= 3 {
			a.homeIdx = a.homeIdx - 3
			if a.homeIdx > 2 {
				a.homeIdx = 2
			}
		}
	case "down":
		if a.homeIdx < 3 {
			a.homeIdx += 3
		}
	case "enter":
		switch a.homeIdx {
		case 0:
			a.reloadLocal()
			a.view = ViewMusicList
		case 1:
			a.openQQPlaylistsOrQR()
		case 2:
			a.reloadLocal()
			a.view = ViewVideoList
		case 3:
			if a.baidu.IsAuthorized() {
				a.view = ViewBaiduList
				a.loadBaiduDir(a.baiduDir)
			} else {
				a.openBaiduQR()
			}
		case 4:
			a.view = ViewRadioList
		case 5:
			a.reloadLocal()
			a.view = ViewBookList
		case 6:
			a.view = ViewSettings
		}
	case "space":
		a.player.TogglePause()
	case "char":
		switch ev.Ch {
		case 'p':
			if a.player.Snapshot().Active {
				a.view = ViewNowPlaying
			}
		case 'b':
			a.toggleScreenOff()
		case 'q':
			a.quit = true
		}
	}
}

func (a *App) keyList(ev KeyEvent, items []MediaItem, idx *int, self View) {
	switch ev.Name {
	case "up":
		if *idx > 0 {
			*idx--
		}
	case "down":
		if *idx < len(items)-1 {
			*idx++
		}
	case "enter":
		if len(items) > 0 {
			a.playQueueItem(items, *idx, self)
		}
	case "space":
		a.player.TogglePause()
	case "tab":
		if self == ViewMusicList {
			a.openQQPlaylistsOrQR()
		}
	case "esc", "bs":
		a.view = ViewHome
	}
}

func (a *App) stopQRPoll() {
	a.mu.Lock()
	if a.qrStop != nil {
		close(a.qrStop)
		a.qrStop = nil
	}
	a.mu.Unlock()
}

func (a *App) openBaiduQR() {
	a.stopQRPoll()
	a.view = ViewBaiduQR
	a.qrImg = nil
	a.qrState = "loading"
	a.qrStatus = "正在获取百度二维码…"
	a.render()
	go func() {
		sess, err := a.baidu.StartPassportQR()
		if err != nil {
			a.mu.Lock()
			a.qrState = "error"
			a.qrStatus = err.Error()
			a.mu.Unlock()
			a.render()
			return
		}
		stopCh := make(chan struct{})
		a.mu.Lock()
		a.qrImg = sess.Image
		a.qrState = "waiting"
		a.qrStatus = "等待手机扫码…"
		a.qrStop = stopCh
		a.mu.Unlock()
		a.render()

		for {
			select {
			case <-stopCh:
				return
			default:
			}
			state, tempV, _ := a.baidu.PollPassportQR(sess.Sign)
			select {
			case <-stopCh:
				return
			default:
			}
			switch state {
			case "scanned":
				a.mu.Lock()
				a.qrState = "scanned"
				a.qrStatus = "已扫码，请在手机确认"
				a.mu.Unlock()
				a.render()
			case "confirmed":
				a.mu.Lock()
				a.qrStatus = "正在登录获取凭证…"
				a.mu.Unlock()
				a.render()
				if err := a.baidu.FinishPassportQR(tempV); err != nil {
					a.mu.Lock()
					a.qrState = "error"
					a.qrStatus = err.Error()
					a.mu.Unlock()
					a.render()
					return
				}
				a.stopQRPoll()
				a.toast("百度网盘登录成功！")
				a.view = ViewBaiduList
				a.loadBaiduDir(a.baiduDir)
				return
			case "expired":
				a.mu.Lock()
				a.qrState = "expired"
				a.qrStatus = "二维码已过期，按 R 刷新"
				a.mu.Unlock()
				a.render()
				return
			}
			time.Sleep(1500 * time.Millisecond)
		}
	}()
}

func (a *App) stopQQQRPoll() {
	a.mu.Lock()
	if a.qqQRStop != nil {
		close(a.qqQRStop)
		a.qqQRStop = nil
	}
	a.mu.Unlock()
}

func (a *App) openQQPlaylistsOrQR() {
	if a.qq.IsAuthorized() {
		a.openQQPlaylists()
	} else {
		a.openQQQR()
	}
}

func (a *App) openQQQR() {
	a.stopQQQRPoll()
	if a.qqQRMode == "" {
		a.qqQRMode = "wx"
	}
	mode := a.qqQRMode
	a.view = ViewQQQR
	a.qqQRImg = nil
	a.qqQRState = "loading"
	if mode == "wx" {
		a.qqQRStatus = "正在获取微信二维码…"
	} else {
		a.qqQRStatus = "正在获取 QQ 二维码…"
	}
	a.render()
	go func() {
		var sess *QQQRSession
		var err error
		if mode == "wx" {
			sess, err = a.qq.StartWXQRLogin()
		} else {
			sess, err = a.qq.StartQRLogin()
		}
		if err != nil {
			a.mu.Lock()
			a.qqQRState = "error"
			a.qqQRStatus = err.Error()
			a.mu.Unlock()
			a.render()
			return
		}
		stopCh := make(chan struct{})
		a.mu.Lock()
		a.qqQRImg = sess.Image
		a.qqQRState = "waiting"
		if mode == "wx" {
			a.qqQRStatus = "请打开微信扫一扫"
		} else {
			a.qqQRStatus = "请打开手机QQ扫一扫"
		}
		a.qqQRStop = stopCh
		a.mu.Unlock()
		a.render()

		for {
			select {
			case <-stopCh:
				return
			default:
			}
			var state, token, nick string
			if mode == "wx" {
				state, token, _ = a.qq.PollWXQRLogin(sess.QRSig)
			} else {
				state, token, nick, _ = a.qq.PollQRLogin(sess.QRSig)
			}
			select {
			case <-stopCh:
				return
			default:
			}
			switch state {
			case "scanned":
				a.mu.Lock()
				a.qqQRState = "scanned"
				a.qqQRStatus = "已扫码，请在手机确认"
				a.mu.Unlock()
				a.render()
			case "confirmed":
				a.mu.Lock()
				a.qqQRStatus = "登录成功，正在保存…"
				a.mu.Unlock()
				a.render()
				var ferr error
				if mode == "wx" {
					ferr = a.qq.FinishWXQRLogin(token)
				} else {
					ferr = a.qq.FinishQRLogin(token, nick)
				}
				if ferr != nil {
					a.mu.Lock()
					a.qqQRState = "error"
					a.qqQRStatus = ferr.Error()
					a.mu.Unlock()
					a.render()
					return
				}
				a.stopQQQRPoll()
				a.toast("QQ音乐登录成功！")
				a.openQQPlaylists()
				return
			case "expired":
				a.mu.Lock()
				a.qqQRState = "expired"
				a.qqQRStatus = "二维码过期，按 R 刷新"
				a.mu.Unlock()
				a.render()
				return
			}
			time.Sleep(1500 * time.Millisecond)
		}
	}()
}

func (a *App) openQQPlaylists() {
	a.view = ViewQQPlaylists
	a.qqPlIdx = 0
	a.render()
	go func() {
		pls, err := a.qq.GetPlaylists()
		if err != nil {
			a.toast("获取歌单失败: " + err.Error())
			return
		}
		a.mu.Lock()
		a.qqPlaylists = pls
		a.mu.Unlock()
		a.render()
	}()
}

func (a *App) qqPlaylistItems() []MediaItem {
	out := make([]MediaItem, 0, len(a.qqPlaylists))
	for _, p := range a.qqPlaylists {
		out = append(out, MediaItem{Name: p.Name, Path: p.ID, Kind: "dir", Source: "qq"})
	}
	return out
}

func (a *App) qqSongItems() []MediaItem {
	out := make([]MediaItem, 0, len(a.qqSongs))
	for _, s := range a.qqSongs {
		if a.qqFreeOnly && s.VIP {
			continue
		}
		sub := s.Singer
		if s.VIP {
			if sub != "" {
				sub = "VIP·" + sub
			} else {
				sub = "VIP"
			}
		}
		out = append(out, MediaItem{Name: s.Title, Path: s.Mid, Sub: sub, Kind: "audio", Source: "qq"})
	}
	return out
}

func (a *App) keyQQQR(ev KeyEvent) {
	switch ev.Name {
	case "esc", "bs":
		a.stopQQQRPoll()
		a.view = ViewHome
	case "tab":
		if a.qqQRMode == "wx" {
			a.qqQRMode = "qq"
		} else {
			a.qqQRMode = "wx"
		}
		a.openQQQR()
	case "enter":
		a.stopQQQRPoll()
		a.openQQPlaylists()
	case "char":
		if ev.Ch == 'r' {
			a.openQQQR()
		}
	}
}

func (a *App) keyQQPlaylists(ev KeyEvent) {
	switch ev.Name {
	case "up":
		if a.qqPlIdx > 0 {
			a.qqPlIdx--
		}
	case "down":
		if a.qqPlIdx < len(a.qqPlaylists)-1 {
			a.qqPlIdx++
		}
	case "tab":
		a.openQQQR()
	case "char":
		if ev.Ch == 'r' {
			a.openQQPlaylists()
		}
	case "enter":
		if a.qqPlIdx >= 0 && a.qqPlIdx < len(a.qqPlaylists) {
			pl := a.qqPlaylists[a.qqPlIdx]
			a.qqPlID = pl.ID
			a.qqPlTitle = pl.Name
			a.loadQQSongs(pl.ID)
		}
	case "esc", "bs":
		a.view = ViewHome
	}
}

func (a *App) loadQQSongs(id string) {
	a.qqSongs = nil
	a.qqSongIdx = 0
	a.view = ViewQQSongs
	a.render()
	go func() {
		songs, err := a.qq.GetPlaylistSongs(id)
		if err != nil {
			a.toast("加载歌曲失败，按 R 重试")
			return
		}
		a.mu.Lock()
		a.qqSongs = songs
		a.mu.Unlock()
		a.render()
	}()
}

func (a *App) keyQQSongs(ev KeyEvent) {
	items := a.qqSongItems()
	switch ev.Name {
	case "up":
		if a.qqSongIdx > 0 {
			a.qqSongIdx--
		}
	case "down":
		if a.qqSongIdx < len(items)-1 {
			a.qqSongIdx++
		}
	case "enter":
		if a.qqSongIdx >= 0 && a.qqSongIdx < len(items) {
			a.playQueueItem(items, a.qqSongIdx, ViewQQSongs)
		}
	case "char":
		if ev.Ch == 'v' {
			a.qqFreeOnly = !a.qqFreeOnly
			a.qqSongIdx = 0
			if a.qqFreeOnly {
				a.toast("筛选：仅显示免费歌曲")
			} else {
				a.toast("筛选：显示全部歌曲")
			}
		} else if ev.Ch == 'r' && a.qqPlID != "" {
			a.loadQQSongs(a.qqPlID)
		}
	case "esc", "bs":
		a.view = ViewQQPlaylists
	}
}

func (a *App) keyBaiduQR(ev KeyEvent) {
	switch ev.Name {
	case "esc", "bs":
		a.stopQRPoll()
		a.view = ViewHome
	case "char":
		if ev.Ch == 'r' {
			a.openBaiduQR()
		}
	case "enter":
		a.openBaiduQR()
	}
}

func (a *App) openBook(it MediaItem, fromView View) {
	a.prevView = fromView
	a.bookTitle = it.Name
	a.bookKey = "book:" + it.Path
	a.bookPages = nil
	a.view = ViewBookRead
	a.render()
	go func() {
		p := it.Path
		if it.Source == "baidu" {
			cached, err := a.baidu.DownloadToCache(it)
			if err != nil {
				a.toast("下载电子书失败")
				a.view = fromView
				a.render()
				return
			}
			p = cached
		}
		txt, err := LoadBookText(p)
		if err != nil {
			a.toast("打开失败: " + err.Error())
			a.view = fromView
			a.render()
			return
		}
		a.mu.Lock()
		a.bookText = txt
		a.repaginateBook()
		saved := int(a.cfg.GetResume(a.bookKey))
		if saved >= 0 && saved < len(a.bookPages) {
			a.bookPage = saved
		} else {
			a.bookPage = 0
		}
		a.mu.Unlock()
		a.render()
	}()
}

func (a *App) repaginateBook() {
	linesPerPage := 7
	if a.bookFont >= 14 {
		linesPerPage = 6
	}
	a.bookPages = WrapBookPages(a.fb, a.bookText, a.bookFont, ScreenW-24, linesPerPage)
	a.bookChaps = FindBookChapters(a.bookPages)
}

func (a *App) keyBookList(ev KeyEvent) {
	switch ev.Name {
	case "up":
		if a.bookIdx > 0 {
			a.bookIdx--
		}
	case "down":
		if a.bookIdx < len(a.bookItems)-1 {
			a.bookIdx++
		}
	case "enter":
		if a.bookIdx >= 0 && a.bookIdx < len(a.bookItems) {
			a.openBook(a.bookItems[a.bookIdx], ViewBookList)
		}
	case "esc", "bs":
		a.view = ViewHome
	}
}

func (a *App) keyBookRead(ev KeyEvent) {
	switch ev.Name {
	case "down", "right", "space", "enter":
		if a.bookPage < len(a.bookPages)-1 {
			a.bookPage++
			a.cfg.SetResume(a.bookKey, float64(a.bookPage))
		}
	case "up", "left":
		if a.bookPage > 0 {
			a.bookPage--
			a.cfg.SetResume(a.bookKey, float64(a.bookPage))
		}
	case "char":
		switch ev.Ch {
		case '[':
			a.bookPage -= 10
			if a.bookPage < 0 {
				a.bookPage = 0
			}
			a.cfg.SetResume(a.bookKey, float64(a.bookPage))
		case ']':
			a.bookPage += 10
			if a.bookPage >= len(a.bookPages) {
				a.bookPage = len(a.bookPages) - 1
			}
			a.cfg.SetResume(a.bookKey, float64(a.bookPage))
		case 'g':
			a.chapIdx = 0
			for i, ch := range a.bookChaps {
				if ch.Page <= a.bookPage {
					a.chapIdx = i
				}
			}
			a.view = ViewBookChapters
		case 'm':
			ratio := 0.0
			if len(a.bookPages) > 0 {
				ratio = float64(a.bookPage) / float64(len(a.bookPages))
			}
			if a.bookFont == 12 {
				a.bookFont = 14
			} else {
				a.bookFont = 12
			}
			a.cfg.BookFont = a.bookFont
			_ = a.cfg.Save()
			a.repaginateBook()
			a.bookPage = int(ratio * float64(len(a.bookPages)))
			if a.bookPage >= len(a.bookPages) {
				a.bookPage = len(a.bookPages) - 1
			}
			a.toast(fmt.Sprintf("字号 %dpx", a.bookFont))
		}
	case "esc", "bs":
		a.cfg.SetResume(a.bookKey, float64(a.bookPage))
		a.view = a.prevView
		if a.view == ViewBookRead || a.view == ViewBookChapters {
			a.view = ViewBookList
		}
	}
}

func (a *App) keyBookChapters(ev KeyEvent) {
	switch ev.Name {
	case "up":
		if a.chapIdx > 0 {
			a.chapIdx--
		}
	case "down":
		if a.chapIdx < len(a.bookChaps)-1 {
			a.chapIdx++
		}
	case "enter":
		if a.chapIdx >= 0 && a.chapIdx < len(a.bookChaps) {
			a.bookPage = a.bookChaps[a.chapIdx].Page
			a.cfg.SetResume(a.bookKey, float64(a.bookPage))
		}
		a.view = ViewBookRead
	case "esc", "bs":
		a.view = ViewBookRead
	}
}

func (a *App) keyBaidu(ev KeyEvent) {
	switch ev.Name {
	case "up":
		if a.baiduIdx > 0 {
			a.baiduIdx--
		}
	case "down":
		if a.baiduIdx < len(a.baiduItems)-1 {
			a.baiduIdx++
		}
	case "enter":
		if a.baiduIdx >= 0 && a.baiduIdx < len(a.baiduItems) {
			it := a.baiduItems[a.baiduIdx]
			if it.Kind == "dir" {
				a.loadBaiduDir(it.Path)
			} else if it.Kind == "book" {
				a.openBook(it, ViewBaiduList)
			} else {
				a.playQueueItem(a.baiduItems, a.baiduIdx, ViewBaiduList)
			}
		}
	case "bs":
		parent := filepath.ToSlash(filepath.Dir(strings.TrimSuffix(a.baiduDir, "/")))
		if parent == "." || parent == "" {
			parent = "/"
		}
		a.loadBaiduDir(parent)
	case "esc":
		a.view = ViewHome
	case "char":
		if ev.Ch == 'r' {
			a.loadBaiduDirOpt(a.baiduDir, true)
		} else if ev.Ch == 'h' {
			a.loadBaiduDir("/")
		}
	}
}

func (a *App) keyNowPlaying(ev KeyEvent) {
	switch ev.Name {
	case "space", "enter":
		a.player.TogglePause()
	case "left":
		a.player.Seek(-5)
	case "right":
		a.player.Seek(5)
	case "up":
		a.playNext(-1)
	case "down":
		a.playNext(1)
	case "esc", "bs":
		a.view = a.prevView
		if a.view == ViewNowPlaying || a.view == ViewVideoPlay {
			a.view = ViewHome
		}
	case "char":
		switch ev.Ch {
		case 'm':
			a.cfg.PlayMode = (a.cfg.PlayMode + 1) % 3
			_ = a.cfg.Save()
			a.toast("模式：" + modeName(a.cfg.PlayMode))
		case 'b':
			a.toggleScreenOff()
		case 't':
			a.cycleSleepTimer()
		case 's':
			a.player.Stop()
		case '[':
			a.playNext(-1)
		case ']':
			a.playNext(1)
		}
	}
}

func (a *App) keyVideoPlay(ev KeyEvent) {
	a.osdUntil = time.Now().Add(3 * time.Second)
	switch ev.Name {
	case "space", "enter":
		a.player.TogglePause()
	case "left":
		a.player.Seek(-10)
	case "right":
		a.player.Seek(10)
	case "up":
		a.adjustVol(5)
	case "down":
		a.adjustVol(-5)
	case "char":
		if ev.Ch == 'm' {
			if a.cfg.Volume > 0 {
				a.cfg.Volume = 0
				a.player.SetVolume(0)
				a.toast("已静音")
			} else {
				a.cfg.Volume = 70
				a.player.SetVolume(70)
				a.toast("取消静音 70%")
			}
		}
	case "esc", "bs":
		st := a.player.Snapshot()
		if st.Path != "" {
			a.cfg.SetResume(st.Path, st.Position)
		}
		a.player.Stop()
		a.view = a.prevView
		if a.view == ViewVideoPlay {
			a.view = ViewVideoList
		}
	}
}

func (a *App) cycleSleepTimer() {
	opts := []int{0, 15, 30, 60}
	a.sleepIdx = (a.sleepIdx + 1) % len(opts)
	mins := opts[a.sleepIdx]
	if mins == 0 {
		a.sleepUntil = time.Time{}
		a.toast("睡眠定时：关闭")
	} else {
		a.sleepUntil = time.Now().Add(time.Duration(mins) * time.Minute)
		a.toast(fmt.Sprintf("睡眠定时：%d 分钟后关屏停止", mins))
	}
}

func (a *App) keySettings(ev KeyEvent) {
	switch ev.Name {
	case "up":
		if a.setIdx > 0 {
			a.setIdx--
		}
	case "down":
		if a.setIdx < 8 {
			a.setIdx++
		}
	case "left":
		if a.setIdx == 1 {
			a.adjustVol(-5)
		} else if a.setIdx == 2 {
			a.cfg.PlayMode = (a.cfg.PlayMode + 2) % 3
			_ = a.cfg.Save()
		}
	case "right":
		if a.setIdx == 1 {
			a.adjustVol(5)
		} else if a.setIdx == 2 {
			a.cfg.PlayMode = (a.cfg.PlayMode + 1) % 3
			_ = a.cfg.Save()
		}
	case "enter":
		switch a.setIdx {
		case 0:
			a.toast(fmt.Sprintf("浏览器打开 http://%s:%d", LocalIP(), a.cfg.WebPort))
		case 2:
			a.cfg.PlayMode = (a.cfg.PlayMode + 1) % 3
			_ = a.cfg.Save()
		case 3:
			if a.baidu.IsAuthorized() {
				a.baidu.Logout()
				a.toast("已退出百度网盘登录")
			} else {
				a.openBaiduQR()
			}
		case 4:
			if a.qq.IsAuthorized() {
				a.qq.Logout()
				a.toast("已退出 QQ音乐")
			} else {
				a.openQQQR()
			}
		case 5:
			_ = a.baidu.ClearCache()
			a.toast("网盘缓存已清空")
		case 6:
			a.cycleSleepTimer()
		case 7:
			a.toggleScreenOff()
		case 8:
			a.quit = true
		}
	case "esc", "bs":
		a.view = ViewHome
	}
}
