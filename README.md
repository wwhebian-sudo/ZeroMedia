# ZeroMedia

Minimalist dark pocket media center for **M5Stack CardputerZero** (320×170 RGB565 `/dev/fb0` + 46-key `tca8418c` keyboard + ES8389 audio).

ZeroMedia 是专为 **M5Stack CardputerZero** 打造的现代极简暗色口袋影音中心，Go 语言交叉编译静态单文件，零依赖直写 `/dev/fb0`。

## Features / 核心功能

- **Local Music (`~/Music`)** — MP3 / FLAC / WAV / OGG / M4A / AAC / OPUS via `mpv` IPC, auto `Artist - Title` parsing, synced `.lrc` lyrics (UTF-8/GBK/GB18030 auto-detect), real-time 512-pt **FFT spectrum visualizer**, sleep timer (`15/30/60m`), screen-off listening (`B`).
- **QQ Music (`QQ音乐`)** — Official **WeChat QR login** (`Tab` switches to Mobile QQ QR), personal playlists & public charts, **VIP song badges**, one-key **Free-only filter (`V`)**, online synced lyrics, plus Web Portal search-and-play.
- **Local Video (`~/Videos`)** — Single-process `ffmpeg` raw RGB565 + PulseAudio/PipeWire synced playback, translucent auto-hiding OSD, resume playback, mute toggle (`M`).
- **Baidu Netdisk (`网盘`)** — Official Passport **QR code login** (no `AppKey` needed!), remembers last folder (`H` returns to `/`), in-memory directory caching, VIP direct streaming, automatic 500 MB LRU audio/book cache, auto re-login on session expiry.
- **Online Radio / M3U (`电台`)** — 24 verified playable stations built in (13 CNR official streams, 2 RTHK Hong Kong streams, SomaFM, Swiss Jazz/Classic, Chillhop) + M3U import/export.
- **E-Book Reader (`电子书`)** — Local `~/Books` and Baidu Netdisk `.txt` / `.md` / `.epub` reader with UTF-8/GBK/GB18030 auto-detect, EPUB native TOC (`toc.ncx` / `nav.xhtml`) + regex chapter detection (`G`), 12px/14px font toggle (`M`), ±10 page jump (`[`/`]`), auto-saved progress, listen to music while reading.
- **Built-in Web Console (`http://<zero-ip>:8088`)** — Remote control, drag-and-drop upload for music/video/books/LRC/M3U, file management, Baidu/QQ logout, cache cleanup, radio editor, and QQ Music search-and-play.

## Controls (CardputerZero 46-key Keyboard)

| Key | Action |
| :--- | :--- |
| `F` / `X` / `Z` / `C` | Up / Down / Left / Right (bare keys, no `Fn` required!) |
| `Enter` / `Space` | Open / Play / Pause |
| `Backspace` / Short `Esc` | Back |
| **Hold `Esc` (2s)** | Exit ZeroMedia back to launcher |
| `P` | Jump to Now Playing from any view |
| `T` / `B` / `M` | Sleep timer / Screen-off / Mode (or Mute in video, Font size in reader) |
| `V` / `R` / `H` | Free-only filter (QQ) / Refresh / Baidu root `/` |
| `[` / `]` / `G` | Jump ±10 pages / Chapter list (E-Book reader) |
| `Fn+S/D` or `-`/`=` | Volume -/+ 5% |

## Install / 安装

Download `zeromedia_1.0.0_arm64.deb` from [Releases](https://github.com/wwhebian-sudo/ZeroMedia/releases) and run:

```bash
sudo dpkg -i zeromedia_1.0.0_arm64.deb
```

Dependencies: `mpv`, `ffmpeg` (pre-installed on CardputerZero OS).

## Build on PC (Cross-compile)

```bash
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -ldflags="-s -w" -o zeromedia .
```

## License

MIT
