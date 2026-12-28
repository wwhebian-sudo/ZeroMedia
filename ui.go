package main

import (
	"fmt"
	"image/color"
	"math"
	"time"
)

var (
	colBG     = color.RGBA{0x09, 0x0C, 0x12, 0xFF}
	colBar    = color.RGBA{0x0E, 0x12, 0x1B, 0xFF}
	colCard   = color.RGBA{0x14, 0x19, 0x24, 0xFF}
	colCardHi = color.RGBA{0x1A, 0x26, 0x3A, 0xFF}
	colBorder = color.RGBA{0x23, 0x2C, 0x3E, 0xFF}
	colText   = color.RGBA{0xF1, 0xF5, 0xF9, 0xFF}
	colMuted  = color.RGBA{0x8B, 0x97, 0xAD, 0xFF}
	colDim    = color.RGBA{0x53, 0x60, 0x77, 0xFF}

	colCyan   = color.RGBA{0x38, 0xBD, 0xF8, 0xFF}
	colQQ     = color.RGBA{0x22, 0xC5, 0x5E, 0xFF}
	colViolet = color.RGBA{0xA7, 0x8B, 0xFA, 0xFF}
	colBlue   = color.RGBA{0x60, 0xA5, 0xFA, 0xFF}
	colMint   = color.RGBA{0x34, 0xD3, 0x99, 0xFF}
	colTeal   = color.RGBA{0x2D, 0xD4, 0xBF, 0xFF}
	colAmber  = color.RGBA{0xFB, 0xBF, 0x24, 0xFF}
	colRed    = color.RGBA{0xF8, 0x71, 0x71, 0xFF}
	colOSDBg  = color.RGBA{0x09, 0x0C, 0x12, 0xD8}
)

func (a *App) render() {
	a.renderMu.Lock()
	defer a.renderMu.Unlock()
	if a.screenOff || a.view == ViewVideoPlay {
		return
	}
	fb := a.fb
	fb.Clear(colBG)

	switch a.view {
	case ViewHome:
		a.renderHome()
	case ViewMusicList:
		a.renderList("本地音乐", a.musicItems, a.musicIdx, colCyan, "F/X选歌 · Enter播放 · BS返回")
	case ViewQQQR:
		a.renderQQQR()
	case ViewQQPlaylists:
		a.renderList("QQ音乐 · 歌单与榜单", a.qqPlaylistItems(), a.qqPlIdx, colQQ, "Enter打开 · R刷新 · Tab扫码 · BS首页")
	case ViewQQSongs:
		stitle := "QQ · " + a.qqPlTitle
		if a.qqFreeOnly {
			stitle += " [仅免费]"
		}
		a.renderList(fb.Truncate(stitle, 12, 210), a.qqSongItems(), a.qqSongIdx, colQQ, "Enter播放 · V仅免费 · R刷新 · BS返回")
	case ViewVideoList:
		a.renderList("本地视频", a.videoItems, a.videoIdx, colViolet, "F/X选片 · Enter播放 · BS返回")
	case ViewRadioList:
		a.renderList("网络电台", a.radioMediaItems(), a.radioIdx, colMint, "F/X选台 · Enter播放 · BS返回")
	case ViewBookList:
		a.renderList("电子书 (TXT/MD/EPUB)", a.bookItems, a.bookIdx, colTeal, "F/X选书 · Enter阅读 · BS返回")
	case ViewBookRead:
		a.renderBookRead()
	case ViewBookChapters:
		a.renderBookChapters()
	case ViewBaiduList:
		title := "百度网盘 · " + a.baiduDir
		a.renderList(fb.Truncate(title, 12, 210), a.baiduItems, a.baiduIdx, colBlue, a.baiduHint())
	case ViewBaiduQR:
		a.renderBaiduQR()
	case ViewNowPlaying:
		a.renderNowPlaying()
	case ViewSettings:
		a.renderSettings()
	}

	// Hold-Esc 2s exit progress bar at top edge
	if !a.escDownAt.IsZero() {
		held := time.Since(a.escDownAt).Seconds()
		if held > 0.15 {
			p := held / 2.0
			if p > 1 {
				p = 1
			}
			fb.FillRect(0, 0, ScreenW, 3, color.RGBA{0x1E, 0x24, 0x33, 0xFF})
			fb.FillRect(0, 0, int(float64(ScreenW)*p), 3, colAmber)
		}
	}

	// Toast notification overlay
	if a.toastMsg != "" && time.Now().Before(a.toastUntil) {
		tw := fb.MeasureText(a.toastMsg, 11) + 20
		if tw > 296 {
			tw = 296
		}
		tx := (ScreenW - tw) / 2
		fb.FillRoundRect(tx, 136, tw, 22, 7, color.RGBA{0x18, 0x22, 0x33, 0xF2})
		fb.StrokeRoundRect(tx, 136, tw, 22, 7, colCyan)
		fb.DrawTextCenter(fb.Truncate(a.toastMsg, 11, tw-12), ScreenW/2, 141, 11, colText)
	}

	fb.Present()
}

func (a *App) renderTopBar(title string, accent color.RGBA) {
	fb := a.fb
	fb.FillRect(0, 0, ScreenW, 21, colBar)
	fb.FillRect(0, 20, ScreenW, 1, colBorder)
	fb.FillCircle(10, 10, 3, accent)
	fb.DrawText(fb.Truncate(title, 12, 205), 18, 3, 12, colText)

	now := time.Now().Format("15:04")
	pct, chg := ReadBattery()
	batStr := ""
	batCol := colMuted
	if pct >= 0 {
		batStr = fmt.Sprintf("%d%%", pct)
		if chg {
			batStr += "+"
			batCol = colMint
		} else if pct <= 20 {
			batCol = colRed
		}
	}
	rx := ScreenW - 8
	if batStr != "" {
		w := fb.MeasureText(batStr, 11)
		fb.DrawText(batStr, rx-w, 4, 11, batCol)
		rx -= w + 8
	}
	fb.DrawTextRight(now, rx, 4, 11, colMuted)
}

func (a *App) renderFooter(text string) {
	fb := a.fb
	fb.FillRect(0, 149, ScreenW, 21, colBar)
	fb.FillRect(0, 148, ScreenW, 1, colBorder)
	fb.DrawTextCenter(fb.Truncate(text, 11, ScreenW-12), ScreenW/2, 153, 11, colMuted)
}

func (a *App) renderHome() {
	fb := a.fb
	a.renderTopBar("ZeroMedia", colCyan)

	type card struct {
		label string
		sub   string
		kind  string
		col   color.RGBA
	}
	qqSub := "扫码登录"
	if a.qq.IsAuthorized() {
		qqSub = "已登录"
	}
	cards := []card{
		{"音乐", fmt.Sprintf("%d 首", len(a.musicItems)), "audio", colCyan},
		{"QQ音乐", qqSub, "qq", colQQ},
		{"视频", fmt.Sprintf("%d 部", len(a.videoItems)), "video", colViolet},
		{"网盘", a.baiduBadge(), "cloud", colBlue},
		{"电台", fmt.Sprintf("%d 台", len(a.cfg.Radios)), "radio", colMint},
		{"电子书", fmt.Sprintf("%d 本", len(a.bookItems)), "book", colTeal},
		{"设置", "选项", "gear", colAmber},
	}

	// Row 1: 3 wide cards (w=96, h=55, gap=8, margin=8) -> 3*96+2*8=304
	// Row 2: 4 clean cards (w=70, h=56, gap=8, margin=8) -> 4*70+3*8=304
	for i, c := range cards {
		var x, y, w, h int
		if i < 3 {
			w, h = 96, 55
			x = 8 + i*(w+8)
			y = 26
		} else {
			w, h = 70, 56
			x = 8 + (i-3)*(w+8)
			y = 87
		}
		sel := (i == a.homeIdx)
		bg := colCard
		bd := colBorder
		if sel {
			bg = colCardHi
			bd = c.col
		}
		fb.FillRoundRect(x, y, w, h, 9, bg)
		fb.StrokeRoundRect(x, y, w, h, 9, bd)

		if i < 3 {
			a.drawHomeIcon(c.kind, x+10, y+10, c.col)
			fb.DrawText(c.label, x+30, y+9, 13, colText)
			fb.DrawText(fb.Truncate(c.sub, 11, w-18), x+10, y+32, 11, colMuted)
		} else {
			a.drawHomeIcon(c.kind, x+(w-14)/2, y+9, c.col)
			fb.DrawTextCenter(c.label, x+w/2, y+26, 12, colText)
			fb.DrawTextCenter(fb.Truncate(c.sub, 11, w-8), x+w/2, y+41, 11, colDim)
		}
	}

	// Bottom bar: mini-player or console URL
	st := a.player.Snapshot()
	fb.FillRect(0, 149, ScreenW, 21, colBar)
	fb.FillRect(0, 148, ScreenW, 1, colBorder)
	if st.Active && (st.Kind == "audio" || st.Kind == "radio") {
		fb.FillCircle(11, 159, 3, colCyan)
		t := st.MediaTitle
		if t == "" {
			t = st.Title
		}
		fb.DrawText(fb.Truncate(t, 11, 210), 19, 153, 11, colText)
		fb.DrawTextRight("P 播放器", ScreenW-8, 153, 11, colCyan)
	} else {
		url := fmt.Sprintf("控制台 %s:%d", LocalIP(), a.cfg.WebPort)
		fb.DrawText(url, 10, 153, 11, colMuted)
		fb.DrawTextRight("长按Esc退出", ScreenW-8, 153, 11, colDim)
	}
}

func (a *App) drawHomeIcon(kind string, x, y int, c color.RGBA) {
	fb := a.fb
	switch kind {
	case "audio":
		fb.FillRoundRect(x+1, y+5, 3, 6, 1, c)
		fb.FillRoundRect(x+6, y+1, 3, 10, 1, c)
		fb.FillRoundRect(x+11, y+4, 3, 7, 1, c)
	case "qq":
		fb.FillCircle(x+7, y+6, 6, c)
		fb.FillRect(x+5, y+3, 2, 6, colBG)
		fb.FillRect(x+7, y+4, 2, 4, colBG)
		fb.FillRect(x+9, y+5, 2, 2, colBG)
	case "video":
		fb.FillRoundRect(x, y+1, 14, 10, 2, c)
		fb.FillRect(x+5, y+3, 1, 6, colBG)
		fb.FillRect(x+6, y+4, 2, 4, colBG)
		fb.FillRect(x+8, y+5, 1, 2, colBG)
	case "cloud":
		fb.FillCircle(x+5, y+6, 4, c)
		fb.FillCircle(x+10, y+5, 4, c)
		fb.FillRoundRect(x+2, y+6, 11, 5, 2, c)
	case "radio":
		fb.DrawRing(x+7, y+6, 5, 1, color.RGBA{c.R, c.G, c.B, 140})
		fb.DrawRing(x+7, y+6, 3, 1, c)
		fb.FillCircle(x+7, y+6, 1, colText)
	case "book":
		fb.FillRoundRect(x+1, y, 12, 11, 2, c)
		fb.FillRect(x+3, y+3, 8, 1, colBG)
		fb.FillRect(x+3, y+6, 8, 1, colBG)
		fb.FillRect(x+3, y+9, 5, 1, colBG)
	case "gear":
		fb.DrawRing(x+7, y+6, 5, 2, c)
		fb.FillCircle(x+7, y+6, 2, colBG)
		fb.FillRect(x+6, y, 2, 2, c)
		fb.FillRect(x+6, y+10, 2, 2, c)
		fb.FillRect(x+1, y+5, 2, 2, c)
		fb.FillRect(x+11, y+5, 2, 2, c)
	}
}

func (a *App) baiduBadge() string {
	if a.baidu.IsAuthorized() {
		return "已登录"
	}
	return "扫码登录"
}

func (a *App) baiduHint() string {
	if a.baiduLoading {
		return "正在加载目录…"
	}
	if a.baiduErr != "" {
		return a.baiduErr
	}
	return "R 刷新 · H 根目录 · BS 上级 · Esc 首页"
}

func (a *App) renderList(title string, items []MediaItem, sel int, accent color.RGBA, hint string) {
	fb := a.fb
	a.renderTopBar(title, accent)

	if len(items) == 0 {
		msg := "暂无内容"
		if a.view == ViewBaiduList && a.baiduLoading {
			msg = "正在连接百度网盘…"
		} else if a.view == ViewBaiduList && a.baiduErr != "" {
			msg = a.baiduErr
		} else if a.view == ViewQQPlaylists || a.view == ViewQQSongs {
			msg = "正在加载 QQ 音乐…"
		} else if a.view == ViewMusicList || a.view == ViewVideoList || a.view == ViewBookList {
			msg = fmt.Sprintf("空 · 浏览器打开 http://%s:%d 上传", LocalIP(), a.cfg.WebPort)
		}
		fb.DrawTextCenter(fb.Truncate(msg, 12, 290), ScreenW/2, 74, 12, colMuted)
		a.renderFooter(hint)
		return
	}

	const rowH = 23
	const startY = 26
	const visible = 5

	scroll := 0
	if sel >= visible {
		scroll = sel - visible + 1
	}
	end := scroll + visible
	if end > len(items) {
		end = len(items)
	}

	for i := scroll; i < end; i++ {
		it := items[i]
		y := startY + (i-scroll)*rowH
		isSel := (i == sel)
		if isSel {
			fb.FillRoundRect(7, y, ScreenW-16, rowH-2, 6, colCardHi)
			fb.StrokeRoundRect(7, y, ScreenW-16, rowH-2, 6, accent)
		}
		a.drawListIcon(it, 14, y+5, isSel)

		rightInfo := ""
		if it.Kind == "dir" {
			rightInfo = "目录"
		} else if it.Size > 0 {
			rightInfo = FormatSize(it.Size)
		} else if it.Sub != "" && (it.Source == "radio" || it.Source == "qq") {
			rightInfo = it.Sub
		}
		maxW := ScreenW - 54
		if rightInfo != "" {
			if fb.MeasureText(rightInfo, 11) > 72 {
				rightInfo = fb.Truncate(rightInfo, 11, 72)
			}
			rw := fb.MeasureText(rightInfo, 11)
			rcol := colDim
			if it.Source == "qq" && len(rightInfo) >= 3 && rightInfo[:3] == "VIP" {
				rcol = colAmber
			}
			fb.DrawTextRight(rightInfo, ScreenW-16, y+5, 11, rcol)
			maxW -= rw + 8
		}
		nameCol := colText
		dispName := it.Name
		if !isSel {
			nameCol = color.RGBA{0xCB, 0xD5, 0xE1, 0xFF}
			dispName = fb.Truncate(dispName, 12, maxW)
		} else if fb.MeasureText(dispName, 12) > maxW {
			rs := []rune(dispName)
			padded := append(rs, ' ', ' ', ' ', ' ')
			off := (a.marqueeTick / 3) % len(padded)
			rotated := append(padded[off:], padded[:off]...)
			dispName = fb.Truncate(string(rotated), 12, maxW)
		}
		fb.DrawText(dispName, 35, y+4, 12, nameCol)
	}

	if len(items) > visible {
		barH := visible * rowH
		thumbH := barH * visible / len(items)
		if thumbH < 12 {
			thumbH = 12
		}
		thumbY := startY + (barH-thumbH)*scroll/(len(items)-visible)
		fb.FillRoundRect(ScreenW-5, thumbY, 2, thumbH, 1, accent)
	}

	a.renderFooter(hint)
}

func (a *App) drawListIcon(it MediaItem, x, y int, sel bool) {
	fb := a.fb
	if it.Kind == "dir" {
		cMain := colAmber
		cTab := color.RGBA{0xD9, 0x9B, 0x18, 0xFF}
		if it.Source == "qq" {
			cMain = colQQ
			cTab = color.RGBA{0x16, 0xA3, 0x4A, 0xFF}
		}
		if !sel {
			cMain.A = 205
			cTab.A = 205
		}
		fb.FillRoundRect(x, y, 6, 4, 1, cTab)
		fb.FillRoundRect(x, y+2, 14, 9, 2, cMain)
		return
	}
	if it.Kind == "video" {
		bg := colViolet
		if !sel {
			bg.A = 200
		}
		fb.FillRoundRect(x, y+1, 14, 10, 2, bg)
		fb.FillRect(x+5, y+3, 1, 6, colBG)
		fb.FillRect(x+6, y+4, 2, 4, colBG)
		fb.FillRect(x+8, y+5, 1, 2, colBG)
		return
	}
	if it.Kind == "book" {
		teal := colTeal
		if !sel {
			teal.A = 205
		}
		fb.FillRoundRect(x+1, y, 11, 11, 2, teal)
		fb.FillRect(x+3, y+2, 7, 1, colBG)
		fb.FillRect(x+3, y+5, 7, 1, colBG)
		fb.FillRect(x+3, y+8, 5, 1, colBG)
		return
	}
	if it.Source == "radio" {
		cx, cy := x+7, y+6
		fb.DrawRing(cx, cy, 5, 1, color.RGBA{0x34, 0xD3, 0x99, 130})
		fb.DrawRing(cx, cy, 3, 1, colMint)
		fb.FillCircle(cx, cy, 1, colText)
		return
	}
	c := colCyan
	if it.Source == "baidu" {
		c = colBlue
	} else if it.Source == "qq" {
		c = colQQ
	}
	if !sel {
		c.A = 205
	}
	fb.FillRoundRect(x+1, y+5, 3, 6, 1, c)
	fb.FillRoundRect(x+6, y+1, 3, 10, 1, c)
	fb.FillRoundRect(x+11, y+4, 3, 7, 1, c)
}

func (a *App) renderBookRead() {
	fb := a.fb
	a.renderTopBar(fb.Truncate(a.bookTitle, 12, 195), colTeal)
	if len(a.bookPages) == 0 {
		fb.DrawTextCenter("正在加载电子书…", ScreenW/2, 74, 12, colMuted)
		a.renderFooter("BS 返回")
		return
	}
	if a.bookPage >= len(a.bookPages) {
		a.bookPage = len(a.bookPages) - 1
	}
	if a.bookPage < 0 {
		a.bookPage = 0
	}
	lineH := 16
	if a.bookFont >= 14 {
		lineH = 19
	}
	y := 27
	textCol := color.RGBA{0xD6, 0xDC, 0xE6, 0xFF}
	for _, line := range a.bookPages[a.bookPage] {
		if line != "" {
			fb.DrawText(line, 12, y, a.bookFont, textCol)
		}
		y += lineH
	}
	pct := 100
	if len(a.bookPages) > 1 {
		pct = (a.bookPage + 1) * 100 / len(a.bookPages)
	}
	a.renderFooter(fmt.Sprintf("%d/%d(%d%%) F/Z上 X/C下 [/]10页 G目录 M%dpx", a.bookPage+1, len(a.bookPages), pct, a.bookFont))
}

func (a *App) renderBookChapters() {
	fb := a.fb
	a.renderTopBar("章节目录", colTeal)
	if len(a.bookChaps) == 0 {
		fb.DrawTextCenter("未识别到章节标题", ScreenW/2, 74, 12, colMuted)
		a.renderFooter("BS 返回阅读")
		return
	}
	const rowH = 23
	const startY = 26
	const visible = 5
	scroll := 0
	if a.chapIdx >= visible {
		scroll = a.chapIdx - visible + 1
	}
	end := scroll + visible
	if end > len(a.bookChaps) {
		end = len(a.bookChaps)
	}
	for i := scroll; i < end; i++ {
		ch := a.bookChaps[i]
		y := startY + (i-scroll)*rowH
		if i == a.chapIdx {
			fb.FillRoundRect(7, y, ScreenW-16, rowH-2, 6, colCardHi)
			fb.StrokeRoundRect(7, y, ScreenW-16, rowH-2, 6, colTeal)
		}
		pStr := fmt.Sprintf("P%d", ch.Page+1)
		rw := fb.MeasureText(pStr, 11)
		fb.DrawTextRight(pStr, ScreenW-16, y+5, 11, colDim)
		fb.DrawText(fb.Truncate(ch.Title, 12, ScreenW-rw-34), 14, y+4, 12, colText)
	}
	a.renderFooter("F/X选章 · Enter跳转 · BS返回")
}

func (a *App) renderBaiduQR() {
	fb := a.fb
	a.renderTopBar("百度网盘 · 官方扫码登录", colBlue)
	if a.qrImg != nil {
		fb.DrawImageCrisp(a.qrImg, 12, 26, 116)
	} else {
		fb.FillRoundRect(12, 26, 116, 116, 6, colCard)
		fb.StrokeRoundRect(12, 26, 116, 116, 6, colBorder)
		fb.DrawTextCenter("加载中…", 70, 78, 12, colMuted)
	}
	rx := 140
	rw := ScreenW - rx - 10
	fb.DrawText("百度网盘 App 扫码", rx, 34, 13, colText)
	fb.DrawText("无需 AppKey，直接登录", rx, 56, 11, colMuted)
	status := a.qrStatus
	if status == "" {
		status = "等待扫码…"
	}
	sc := colCyan
	if a.qrState == "scanned" {
		sc = colMint
	} else if a.qrState == "expired" || a.qrState == "error" {
		sc = colRed
	}
	fb.DrawText(fb.Truncate(status, 12, rw), rx, 84, 12, sc)
	fb.DrawText("手机点确认后自动进入", rx, 108, 11, colDim)
	a.renderFooter("R 刷新二维码 · BS 返回首页")
}

func (a *App) renderQQQR() {
	fb := a.fb
	title := "QQ音乐 · 微信扫码登录"
	tip := "请用【微信】扫一扫"
	if a.qqQRMode == "qq" {
		title = "QQ音乐 · 手机QQ扫码"
		tip = "请用【手机QQ】扫一扫"
	}
	a.renderTopBar(title, colQQ)
	if a.qqQRImg != nil {
		fb.DrawImageCrisp(a.qqQRImg, 12, 26, 116)
	} else {
		fb.FillRoundRect(12, 26, 116, 116, 6, colCard)
		fb.StrokeRoundRect(12, 26, 116, 116, 6, colBorder)
		fb.DrawTextCenter("加载中…", 70, 78, 12, colMuted)
	}
	rx := 140
	rw := ScreenW - rx - 10
	fb.DrawText(tip, rx, 32, 13, colText)
	fb.DrawText("(非QQ音乐App扫码)", rx, 54, 11, colAmber)
	st := a.qqQRStatus
	if st == "" {
		st = "等待扫码…"
	}
	sc := colQQ
	if a.qqQRState == "expired" || a.qqQRState == "error" {
		sc = colRed
	}
	fb.DrawText(fb.Truncate(st, 12, rw), rx, 82, 12, sc)
	fb.DrawText("Tab 切换微信/QQ扫码", rx, 108, 11, colDim)
	a.renderFooter("Tab切微信/QQ · R刷码 · Enter热歌榜 · BS返回")
}

func (a *App) renderNowPlaying() {
	fb := a.fb
	st := a.player.Snapshot()

	accent := colCyan
	srcTag := "LOCAL"
	switch {
	case st.Kind == "radio":
		accent = colMint
		srcTag = "RADIO"
	case st.Source == "baidu":
		accent = colBlue
		srcTag = "BAIDU"
	case st.Source == "qq":
		accent = colQQ
		srcTag = "QQ MUSIC"
	}
	a.renderTopBar(srcTag+" · 正在播放", accent)

	// Left minimalist disc widget
	cx, cy := 52, 76
	fb.FillCircle(cx, cy, 34, colCard)
	fb.DrawRing(cx, cy, 34, 2, colBorder)
	fb.DrawRing(cx, cy, 26, 1, color.RGBA{0x1F, 0x29, 0x3A, 0xFF})
	fb.DrawRing(cx, cy, 18, 1, color.RGBA{0x1F, 0x29, 0x3A, 0xFF})
	ang := a.discAngle
	if st.Duration > 0 {
		ang = -math.Pi/2 + 2*math.Pi*(st.Position/st.Duration)
	}
	dx := cx + int(math.Round(34*math.Cos(ang)))
	dy := cy + int(math.Round(34*math.Sin(ang)))
	fb.FillCircle(dx, dy, 3, accent)
	fb.FillCircle(cx, cy, 10, accent)
	if st.Paused {
		fb.FillRect(cx-3, cy-4, 2, 8, colBG)
		fb.FillRect(cx+1, cy-4, 2, 8, colBG)
	} else {
		fb.FillRect(cx-2, cy-4, 2, 8, colBG)
		fb.FillRect(cx, cy-3, 2, 6, colBG)
		fb.FillRect(cx+2, cy-1, 2, 2, colBG)
	}

	rx := 98
	rw := ScreenW - rx - 10
	title := st.Title
	if title == "" {
		title = "未选择曲目"
	}
	fb.DrawText(fb.Truncate(title, 14, rw), rx, 32, 14, colText)

	sub := st.MediaTitle
	if sub == "" || sub == title {
		sub = st.Sub
	}
	if sub == "" {
		if st.Kind == "radio" {
			sub = "在线直播流"
		} else {
			sub = "无歌词"
		}
	}
	if len(a.lyrics) > 0 && st.Kind == "audio" {
		li := CurrentLyricIndex(a.lyrics, st.Position)
		if li >= 0 {
			fb.DrawText(fb.Truncate(a.lyrics[li].Text, 12, rw), rx, 54, 12, accent)
			if li+1 < len(a.lyrics) {
				fb.DrawText(fb.Truncate(a.lyrics[li+1].Text, 11, rw), rx, 71, 11, colDim)
			}
		} else {
			fb.DrawText(fb.Truncate(a.lyrics[0].Text, 11, rw), rx, 56, 11, colMuted)
		}
	} else {
		fb.DrawText(fb.Truncate(sub, 11, rw), rx, 55, 11, colMuted)
	}

	// 16-bar real-time FFT spectrum visualizer
	bars := a.player.SpectrumBars(16)
	barBaseY := 112
	maxBarH := 28
	barW := 8
	gap := 4
	for i, v := range bars {
		bh := int(math.Round(v * float64(maxBarH)))
		if bh < 3 {
			bh = 3
		}
		bx := rx + i*(barW+gap)
		fb.FillRoundRect(bx, barBaseY-bh, barW, bh, 2, accent)
	}

	px, py, pw := 12, 124, ScreenW-24
	fb.FillRoundRect(px, py, pw, 4, 2, colCard)
	if st.Duration > 0 {
		fw := int(float64(pw) * st.Position / st.Duration)
		if fw > pw {
			fw = pw
		}
		if fw > 0 {
			fb.FillRoundRect(px, py, fw, 4, 2, accent)
		}
	} else if st.Kind == "radio" && st.Active {
		fb.FillRoundRect(px, py, pw, 4, 2, color.RGBA{0x1D, 0x4D, 0x3E, 0xFF})
	}

	leftTime := FormatDuration(st.Position)
	if st.Duration > 0 {
		leftTime += " / " + FormatDuration(st.Duration)
	} else if st.Kind == "radio" {
		leftTime = "LIVE · " + leftTime
	}
	fb.DrawText(leftTime, 12, 134, 11, colMuted)

	modeTxt := modeName(a.cfg.PlayMode)
	rightMeta := fmt.Sprintf("%s  VOL %d%%  T定时  B息屏", modeTxt, st.Volume)
	if !a.sleepUntil.IsZero() {
		rem := int(time.Until(a.sleepUntil).Minutes()) + 1
		rightMeta = fmt.Sprintf("⏱%dm  %s  VOL %d%%", rem, modeTxt, st.Volume)
	}
	fb.DrawTextRight(rightMeta, ScreenW-12, 134, 11, colDim)

	if st.Error != "" {
		a.renderFooter(st.Error)
	} else {
		a.renderFooter("Space暂停  Z/C快进  F/X切歌  M模式  BS返回")
	}
}

func (a *App) renderVideoOSD(raw []byte) {
	a.renderMu.Lock()
	defer a.renderMu.Unlock()
	fb := a.fb
	showOSD := time.Now().Before(a.osdUntil)
	st := a.player.Snapshot()
	if !showOSD && !st.Paused {
		fb.PresentRaw565(raw)
		return
	}
	fb.BlitRaw565IntoCanvas(raw)
	fb.FillRect(0, ScreenH-38, ScreenW, 38, colOSDBg)
	fb.FillRect(0, ScreenH-38, ScreenW, 1, color.RGBA{0x38, 0xBD, 0xF8, 0x55})
	status := "▶"
	if st.Paused {
		status = "⏸"
	}
	fb.DrawText(status+" "+fb.Truncate(st.Title, 11, 210), 10, ScreenH-34, 11, colText)
	fb.DrawTextRight(fmt.Sprintf("VOL %d%%", st.Volume), ScreenW-10, ScreenH-34, 11, colCyan)

	px, py, pw := 10, ScreenH-17, ScreenW-20
	fb.FillRoundRect(px, py, pw, 3, 1, color.RGBA{0x2A, 0x32, 0x45, 0xFF})
	if st.Duration > 0 {
		fw := int(float64(pw) * st.Position / st.Duration)
		if fw > pw {
			fw = pw
		}
		if fw > 0 {
			fb.FillRoundRect(px, py, fw, 3, 1, colViolet)
		}
	}
	fb.DrawText(FormatDuration(st.Position)+" / "+FormatDuration(st.Duration), 10, ScreenH-12, 11, colMuted)
	fb.DrawTextRight("Z/C 10s  F/X音量  M静音  BS退出", ScreenW-10, ScreenH-12, 11, colDim)
	fb.Present()
}

func (a *App) renderSettings() {
	fb := a.fb
	a.renderTopBar("设置", colAmber)

	cnt, sz := a.baidu.CacheStats()
	cacheInfo := fmt.Sprintf("%d个 / %s (清理)", cnt, FormatSize(sz))

	sleepStr := "关闭"
	if !a.sleepUntil.IsZero() {
		rem := int(time.Until(a.sleepUntil).Minutes()) + 1
		sleepStr = fmt.Sprintf("剩余 %d 分钟", rem)
	}
	qqBadge := "未登录 (扫码)"
	if a.qq.IsAuthorized() {
		qqBadge = "已登录 (退出)"
	}
	bdBadge := "未登录 (扫码)"
	if a.baidu.IsAuthorized() {
		bdBadge = "已登录 (退出)"
	}

	rows := []struct {
		k string
		v string
	}{
		{"网页控制台", fmt.Sprintf("http://%s:%d", LocalIP(), a.cfg.WebPort)},
		{"音量", fmt.Sprintf("%d%%", a.cfg.Volume)},
		{"播放模式", modeName(a.cfg.PlayMode)},
		{"百度网盘", bdBadge},
		{"QQ音乐", qqBadge},
		{"网盘缓存", cacheInfo},
		{"睡眠定时", sleepStr},
		{"屏幕息屏", "息屏听歌"},
		{"退出 ZeroMedia", "返回桌面"},
	}

	// Clean scrollable 23px rows (5 visible — zero overlap!)
	const rowH = 23
	const startY = 26
	const visible = 5

	scroll := 0
	if a.setIdx >= visible {
		scroll = a.setIdx - visible + 1
	}
	end := scroll + visible
	if end > len(rows) {
		end = len(rows)
	}

	for i := scroll; i < end; i++ {
		r := rows[i]
		y := startY + (i-scroll)*rowH
		isSel := (i == a.setIdx)
		if isSel {
			fb.FillRoundRect(7, y, ScreenW-16, rowH-2, 6, colCardHi)
			fb.StrokeRoundRect(7, y, ScreenW-16, rowH-2, 6, colAmber)
		}
		fb.DrawText(r.k, 16, y+4, 12, colText)
		fb.DrawTextRight(fb.Truncate(r.v, 11, 160), ScreenW-16, y+5, 11, colCyan)
	}

	if len(rows) > visible {
		barH := visible * rowH
		thumbH := barH * visible / len(rows)
		if thumbH < 12 {
			thumbH = 12
		}
		thumbY := startY + (barH-thumbH)*scroll/(len(rows)-visible)
		fb.FillRoundRect(ScreenW-5, thumbY, 2, thumbH, 1, colAmber)
	}

	a.renderFooter("F/X选择 · Z/C或Enter修改 · BS返回")
}

func modeName(m int) string {
	switch m {
	case PlayRepeat:
		return "单曲循环"
	case PlayShuf:
		return "随机播放"
	default:
		return "顺序播放"
	}
}
