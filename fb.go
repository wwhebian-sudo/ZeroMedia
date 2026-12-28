package main

import (
	"fmt"
	"image"
	"image/color"
	"image/draw"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"os"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"

	qrcode "github.com/skip2/go-qrcode"
)

const (
	ScreenW = 320
	ScreenH = 170
)

type FB struct {
	mu     sync.Mutex
	file   *os.File
	width  int
	height int
	stride int
	bpp    int
	canvas *image.RGBA
	buf565 []byte

	face11 font.Face
	face12 font.Face
	face14 font.Face
	face18 font.Face
}

func OpenFB() (*FB, error) {
	path := "/dev/fb0"
	if _, err := os.Stat(path); err != nil {
		path = "/dev/fb_lcd"
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	fb := &FB{
		file:   f,
		width:  ScreenW,
		height: ScreenH,
		stride: ScreenW * 2,
		bpp:    16,
	}
	if b, err := os.ReadFile("/sys/class/graphics/fb0/virtual_size"); err == nil {
		parts := strings.Split(strings.TrimSpace(string(b)), ",")
		if len(parts) == 2 {
			if w, err := strconv.Atoi(parts[0]); err == nil && w > 0 {
				fb.width = w
			}
			if h, err := strconv.Atoi(parts[1]); err == nil && h > 0 {
				fb.height = h
			}
		}
	}
	if b, err := os.ReadFile("/sys/class/graphics/fb0/stride"); err == nil {
		if s, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && s > 0 {
			fb.stride = s
		}
	}
	if b, err := os.ReadFile("/sys/class/graphics/fb0/bits_per_pixel"); err == nil {
		if bpp, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && bpp > 0 {
			fb.bpp = bpp
		}
	}
	fb.canvas = image.NewRGBA(image.Rect(0, 0, fb.width, fb.height))
	fb.buf565 = make([]byte, fb.stride*fb.height)
	fb.loadFonts()
	return fb, nil
}

func (fb *FB) loadFonts() {
	candidates := []string{
		"/usr/share/fonts/opentype/noto/NotoSansCJK-Regular.ttc",
		"/usr/share/fonts/truetype/droid/DroidSansFallbackFull.ttf",
		"/usr/share/fonts/truetype/dejavu/DejaVuSans.ttf",
	}
	var sf *sfnt.Font
	for _, p := range candidates {
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		if strings.HasSuffix(strings.ToLower(p), ".ttc") {
			col, err := sfnt.ParseCollection(data)
			if err != nil {
				continue
			}
			var buf sfnt.Buffer
			picked := 0
			for i := 0; i < col.NumFonts(); i++ {
				f, err := col.Font(i)
				if err != nil {
					continue
				}
				name, err := f.Name(&buf, sfnt.NameIDFull)
				if err == nil && strings.Contains(name, "SC") {
					picked = i
					break
				}
			}
			if f, err := col.Font(picked); err == nil {
				sf = f
				break
			}
		} else {
			if f, err := sfnt.Parse(data); err == nil {
				sf = f
				break
			}
		}
	}
	if sf == nil {
		return
	}
	makeFace := func(sz float64) font.Face {
		face, _ := opentype.NewFace(sf, &opentype.FaceOptions{
			Size:    sz,
			DPI:     72,
			Hinting: font.HintingFull,
		})
		return face
	}
	fb.face11 = makeFace(11)
	fb.face12 = makeFace(12)
	fb.face14 = makeFace(14)
	fb.face18 = makeFace(18)
}

func (fb *FB) Close() {
	fb.mu.Lock()
	defer fb.mu.Unlock()
	if fb.file != nil {
		_ = fb.file.Close()
		fb.file = nil
	}
}

func (fb *FB) Clear(c color.RGBA) {
	draw.Draw(fb.canvas, fb.canvas.Bounds(), &image.Uniform{C: c}, image.Point{}, draw.Src)
}

func (fb *FB) FillRect(x, y, w, h int, c color.RGBA) {
	if w <= 0 || h <= 0 {
		return
	}
	r := image.Rect(x, y, x+w, y+h).Intersect(fb.canvas.Bounds())
	if r.Empty() {
		return
	}
	if c.A == 255 {
		draw.Draw(fb.canvas, r, &image.Uniform{C: c}, image.Point{}, draw.Src)
	} else {
		draw.Draw(fb.canvas, r, &image.Uniform{C: c}, image.Point{}, draw.Over)
	}
}

func (fb *FB) FillRoundRect(x, y, w, h, rad int, c color.RGBA) {
	if w <= 0 || h <= 0 {
		return
	}
	if rad*2 > w {
		rad = w / 2
	}
	if rad*2 > h {
		rad = h / 2
	}
	if rad <= 0 {
		fb.FillRect(x, y, w, h, c)
		return
	}
	for dy := 0; dy < h; dy++ {
		py := y + dy
		if py < 0 || py >= fb.height {
			continue
		}
		inset := 0
		if dy < rad {
			cy := float64(rad - dy - 1)
			dx := math.Sqrt(float64(rad*rad) - cy*cy)
			inset = rad - int(math.Round(dx))
		} else if dy >= h-rad {
			cy := float64(dy - (h - rad))
			dx := math.Sqrt(float64(rad*rad) - cy*cy)
			inset = rad - int(math.Round(dx))
		}
		fb.FillRect(x+inset, py, w-inset*2, 1, c)
	}
}

func (fb *FB) StrokeRoundRect(x, y, w, h, rad int, c color.RGBA) {
	if w <= 2 || h <= 2 {
		return
	}
	// Top and bottom
	fb.FillRect(x+rad, y, w-rad*2, 1, c)
	fb.FillRect(x+rad, y+h-1, w-rad*2, 1, c)
	// Left and right
	fb.FillRect(x, y+rad, 1, h-rad*2, c)
	fb.FillRect(x+w-1, y+rad, 1, h-rad*2, c)
	// Corner arcs
	r2 := float64(rad * rad)
	for dy := 0; dy <= rad; dy++ {
		dx := int(math.Round(math.Sqrt(r2 - float64(dy*dy))))
		fb.blendPx(x+rad-dx, y+rad-dy, c)
		fb.blendPx(x+w-1-rad+dx, y+rad-dy, c)
		fb.blendPx(x+rad-dx, y+h-1-rad+dy, c)
		fb.blendPx(x+w-1-rad+dx, y+h-1-rad+dy, c)
	}
}

func (fb *FB) FillCircle(cx, cy, r int, c color.RGBA) {
	r2 := r * r
	for dy := -r; dy <= r; dy++ {
		py := cy + dy
		if py < 0 || py >= fb.height {
			continue
		}
		dx := int(math.Sqrt(float64(r2 - dy*dy)))
		fb.FillRect(cx-dx, py, dx*2+1, 1, c)
	}
}

func (fb *FB) DrawRing(cx, cy, r, thickness int, c color.RGBA) {
	ro := float64(r)
	ri := float64(r - thickness)
	for dy := -r; dy <= r; dy++ {
		for dx := -r; dx <= r; dx++ {
			d := math.Sqrt(float64(dx*dx + dy*dy))
			if d >= ri && d <= ro {
				fb.blendPx(cx+dx, cy+dy, c)
			}
		}
	}
}

func (fb *FB) blendPx(x, y int, c color.RGBA) {
	if x < 0 || x >= fb.width || y < 0 || y >= fb.height {
		return
	}
	if c.A == 255 {
		fb.canvas.SetRGBA(x, y, c)
		return
	}
	dst := fb.canvas.RGBAAt(x, y)
	a := float64(c.A) / 255.0
	inv := 1.0 - a
	fb.canvas.SetRGBA(x, y, color.RGBA{
		R: uint8(float64(c.R)*a + float64(dst.R)*inv),
		G: uint8(float64(c.G)*a + float64(dst.G)*inv),
		B: uint8(float64(c.B)*a + float64(dst.B)*inv),
		A: 255,
	})
}

func (fb *FB) face(size int) font.Face {
	switch {
	case size >= 17 && fb.face18 != nil:
		return fb.face18
	case size >= 14 && fb.face14 != nil:
		return fb.face14
	case size >= 12 && fb.face12 != nil:
		return fb.face12
	default:
		if fb.face11 != nil {
			return fb.face11
		}
		return fb.face12
	}
}

func (fb *FB) MeasureText(s string, size int) int {
	fb.mu.Lock()
	defer fb.mu.Unlock()
	f := fb.face(size)
	if f == nil {
		return len([]rune(s)) * (size * 3 / 5)
	}
	return font.MeasureString(f, s).Ceil()
}

func (fb *FB) Truncate(s string, size, maxW int) string {
	if fb.MeasureText(s, size) <= maxW {
		return s
	}
	rs := []rune(s)
	for len(rs) > 1 {
		rs = rs[:len(rs)-1]
		cand := string(rs) + "…"
		if fb.MeasureText(cand, size) <= maxW {
			return cand
		}
	}
	return "…"
}

// DrawText draws UTF-8 text with top-left baseline offset (y is top of text box).
func (fb *FB) DrawText(s string, x, y, size int, c color.RGBA) {
	fb.mu.Lock()
	defer fb.mu.Unlock()
	f := fb.face(size)
	if f == nil || s == "" {
		return
	}
	ascent := f.Metrics().Ascent.Ceil()
	d := &font.Drawer{
		Dst:  fb.canvas,
		Src:  image.NewUniform(c),
		Face: f,
		Dot:  fixed.P(x, y+ascent),
	}
	d.DrawString(s)
}

func (fb *FB) DrawTextCenter(s string, cx, y, size int, c color.RGBA) {
	w := fb.MeasureText(s, size)
	fb.DrawText(s, cx-w/2, y, size, c)
}

func (fb *FB) DrawTextRight(s string, rx, y, size int, c color.RGBA) {
	w := fb.MeasureText(s, size)
	fb.DrawText(s, rx-w, y, size, c)
}

// DrawQR renders a crisp high-contrast black-on-white scannable QR code onto the canvas.
func (fb *FB) DrawQR(content string, x, y, boxSize int) bool {
	qr, err := qrcode.New(content, qrcode.Low)
	if err != nil {
		return false
	}
	qr.DisableBorder = true
	bm := qr.Bitmap()
	n := len(bm)
	if n == 0 {
		return false
	}
	// White quiet zone background
	fb.FillRoundRect(x, y, boxSize, boxSize, 6, color.RGBA{0xFF, 0xFF, 0xFF, 0xFF})
	quiet := 6
	avail := boxSize - quiet*2
	scale := avail / n
	if scale < 1 {
		scale = 1
	}
	drawSize := n * scale
	ox := x + (boxSize-drawSize)/2
	oy := y + (boxSize-drawSize)/2
	black := color.RGBA{0x00, 0x00, 0x00, 0xFF}
	for r := 0; r < n; r++ {
		for c := 0; c < n; c++ {
			if bm[r][c] {
				fb.FillRect(ox+c*scale, oy+r*scale, scale, scale, black)
			}
		}
	}
	return true
}

// DrawImageCrisp scales an image (e.g. Baidu QR PNG) cleanly onto the canvas inside a white box.
func (fb *FB) DrawImageCrisp(img image.Image, x, y, boxSize int) {
	if img == nil {
		return
	}
	fb.FillRoundRect(x, y, boxSize, boxSize, 6, color.RGBA{0xFF, 0xFF, 0xFF, 0xFF})
	pad := 4
	dstW := boxSize - pad*2
	dstH := boxSize - pad*2
	srcB := img.Bounds()
	sw, sh := srcB.Dx(), srcB.Dy()
	if sw <= 0 || sh <= 0 {
		return
	}
	for dy := 0; dy < dstH; dy++ {
		sy := srcB.Min.Y + dy*sh/dstH
		for dx := 0; dx < dstW; dx++ {
			sx := srcB.Min.X + dx*sw/dstW
			r, g, b, _ := img.At(sx, sy).RGBA()
			// Threshold slightly to keep QR modules razor-sharp on 320x170 LCD
			lum := (r + g + b) / 3
			c := color.RGBA{0xFF, 0xFF, 0xFF, 0xFF}
			if lum < 0x8000 {
				c = color.RGBA{0x00, 0x00, 0x00, 0xFF}
			}
			fb.blendPx(x+pad+dx, y+pad+dy, c)
		}
	}
}

// Present converts RGBA canvas to RGB565 and writes it to /dev/fb0.
func (fb *FB) Present() {
	fb.mu.Lock()
	defer fb.mu.Unlock()
	if fb.file == nil {
		return
	}
	pix := fb.canvas.Pix
	cStride := fb.canvas.Stride
	buf := fb.buf565
	for y := 0; y < fb.height; y++ {
		srcRow := y * cStride
		dstRow := y * fb.stride
		for x := 0; x < fb.width; x++ {
			si := srcRow + x*4
			r := uint16(pix[si])
			g := uint16(pix[si+1])
			b := uint16(pix[si+2])
			rgb := ((r & 0xF8) << 8) | ((g & 0xFC) << 3) | (b >> 3)
			di := dstRow + x*2
			buf[di] = byte(rgb & 0xFF)
			buf[di+1] = byte(rgb >> 8)
		}
	}
	_, _ = fb.file.WriteAt(buf, 0)
}

// PresentRaw565 blasts a pre-encoded RGB565 frame directly to /dev/fb0 (used for video).
func (fb *FB) PresentRaw565(raw []byte) {
	fb.mu.Lock()
	defer fb.mu.Unlock()
	if fb.file == nil || len(raw) < fb.width*fb.height*2 {
		return
	}
	if fb.stride == fb.width*2 {
		_, _ = fb.file.WriteAt(raw[:fb.width*fb.height*2], 0)
		return
	}
	for y := 0; y < fb.height; y++ {
		src := y * fb.width * 2
		dst := y * fb.stride
		copy(fb.buf565[dst:dst+fb.width*2], raw[src:src+fb.width*2])
	}
	_, _ = fb.file.WriteAt(fb.buf565, 0)
}

// BlitRaw565IntoCanvas copies a 320x170 RGB565 frame into the RGBA canvas so we can draw OSD on top.
func (fb *FB) BlitRaw565IntoCanvas(raw []byte) {
	if len(raw) < fb.width*fb.height*2 {
		return
	}
	pix := fb.canvas.Pix
	cStride := fb.canvas.Stride
	for y := 0; y < fb.height; y++ {
		src := y * fb.width * 2
		dst := y * cStride
		for x := 0; x < fb.width; x++ {
			lo := uint16(raw[src+x*2])
			hi := uint16(raw[src+x*2+1])
			v := lo | (hi << 8)
			di := dst + x*4
			pix[di] = byte((v>>11)&0x1F) << 3
			pix[di+1] = byte((v>>5)&0x3F) << 2
			pix[di+2] = byte(v&0x1F) << 3
			pix[di+3] = 255
		}
	}
}
