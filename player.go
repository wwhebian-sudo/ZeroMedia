package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"
)

const mpvSockPath = "/tmp/zeromedia-mpv.sock"

type PlaybackState struct {
	Active     bool    `json:"active"`
	Kind       string  `json:"kind"` // "audio", "radio", "video"
	Title      string  `json:"title"`
	Sub        string  `json:"sub"`
	Path       string  `json:"path"`
	Source     string  `json:"source"`
	Paused     bool    `json:"paused"`
	Position   float64 `json:"position"`
	Duration   float64 `json:"duration"`
	Volume     int     `json:"volume"`
	Error      string  `json:"error"`
	Ended      bool    `json:"ended"`
	MediaTitle string  `json:"media_title"`
}

type Player struct {
	mu          sync.Mutex
	state       PlaybackState
	mpvCmd      *exec.Cmd
	mpvConn     net.Conn
	mpvReqID    int
	ffmpegCmd   *exec.Cmd
	videoStop   chan struct{}
	videoOnOSD  func(raw []byte) // called per decoded RGB565 frame
	videoDone   func(endedNaturally bool, pos float64)
	audioEnded  func()
	stopPoll      chan struct{}
	userAgent     string
	httpCookie    string
	videoURL      string
	videoHasAud bool
	videoStart  time.Time
	videoBase   float64
	videoPausedAt time.Time
	specPhase   float64
	fft         *SpectrumAnalyzer
}

func NewPlayer(vol int) *Player {
	p := &Player{
		state: PlaybackState{Volume: vol},
		fft:   NewSpectrumAnalyzer(),
	}
	return p
}

func (p *Player) Snapshot() PlaybackState {
	p.mu.Lock()
	defer p.mu.Unlock()
	st := p.state
	if st.Active && st.Kind == "video" && !st.Paused && !p.videoStart.IsZero() {
		st.Position = p.videoBase + time.Since(p.videoStart).Seconds()
		if st.Duration > 0 && st.Position > st.Duration {
			st.Position = st.Duration
		}
	}
	return st
}

func (p *Player) SpectrumBars(n int) []float64 {
	st := p.Snapshot()
	if !st.Active || st.Paused {
		bars := make([]float64, n)
		for i := range bars {
			bars[i] = 0.08
		}
		return bars
	}
	if p.fft != nil && p.fft.HasSignal() && n == 16 {
		return p.fft.Bars()
	}
	bars := make([]float64, n)
	p.mu.Lock()
	p.specPhase += 0.28
	ph := p.specPhase
	p.mu.Unlock()
	for i := 0; i < n; i++ {
		fi := float64(i)
		v := 0.45 +
			0.28*math.Sin(ph*1.3+fi*0.65) +
			0.18*math.Cos(ph*2.1-fi*0.92) +
			0.10*math.Sin(ph*0.7+fi*1.4)
		// Slight arch favoring low-mid frequencies
		env := 0.72 + 0.35*math.Sin(math.Pi*fi/float64(n-1))
		v *= env
		if v < 0.08 {
			v = 0.08
		}
		if v > 1.0 {
			v = 1.0
		}
		bars[i] = v
	}
	return bars
}

func baseEnv() []string {
	env := os.Environ()
	hasXDG := false
	for _, e := range env {
		if strings.HasPrefix(e, "XDG_RUNTIME_DIR=") {
			hasXDG = true
			break
		}
	}
	if !hasXDG {
		env = append(env, "XDG_RUNTIME_DIR=/run/user/1000")
	}
	return env
}

func (p *Player) ensureMPV() error {
	p.mu.Lock()
	if p.mpvCmd != nil && p.mpvCmd.Process != nil && p.mpvConn != nil {
		p.mu.Unlock()
		return nil
	}
	vol := p.state.Volume
	p.mu.Unlock()

	_ = os.Remove(mpvSockPath)
	logFile, _ := os.OpenFile("/tmp/zeromedia-mpv.log", os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	cmd := exec.Command("mpv",
		"--no-video",
		"--no-terminal",
		"--no-config",
		"--idle=yes",
		"--keep-open=no",
		"--ao=pipewire,pulse,alsa",
		fmt.Sprintf("--volume=%d", vol),
		"--input-ipc-server="+mpvSockPath,
		"--network-timeout=15",
		"--ytdl=no",
		"--cache=yes",
		"--cache-secs=10",
		"--msg-level=all=warn",
	)
	cmd.Env = baseEnv()
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGTERM}
	if logFile != nil {
		cmd.Stderr = logFile
	}
	if err := cmd.Start(); err != nil {
		return err
	}

	var conn net.Conn
	var err error
	for i := 0; i < 100; i++ {
		time.Sleep(50 * time.Millisecond)
		conn, err = net.DialTimeout("unix", mpvSockPath, 250*time.Millisecond)
		if err == nil {
			break
		}
	}
	if err != nil {
		_ = cmd.Process.Kill()
		return fmt.Errorf("mpv ipc connect failed: %w", err)
	}

	stopPoll := make(chan struct{})
	p.mu.Lock()
	p.mpvCmd = cmd
	p.mpvConn = conn
	p.stopPoll = stopPoll
	p.mu.Unlock()

	go p.mpvPollLoop(stopPoll)
	return nil
}

func (p *Player) mpvCmdJSON(args ...any) (map[string]any, error) {
	p.mu.Lock()
	conn := p.mpvConn
	if conn == nil {
		p.mu.Unlock()
		return nil, fmt.Errorf("mpv not running")
	}
	p.mpvReqID++
	id := p.mpvReqID
	req := map[string]any{"command": args, "request_id": id}
	data, _ := json.Marshal(req)
	data = append(data, '\n')
	_ = conn.SetWriteDeadline(time.Now().Add(800 * time.Millisecond))
	_, err := conn.Write(data)
	p.mu.Unlock()
	return nil, err
}

func (p *Player) mpvPollLoop(stop <-chan struct{}) {
	p.mu.Lock()
	conn := p.mpvConn
	p.mu.Unlock()
	if conn == nil {
		return
	}
	reader := bufio.NewReader(conn)
	// Read loop
	go func() {
		for {
			line, err := reader.ReadBytes('\n')
			if err != nil {
				return
			}
			var msg map[string]any
			if json.Unmarshal(line, &msg) != nil {
				continue
			}
			if ev, ok := msg["event"].(string); ok {
				switch ev {
				case "end-file":
					reason, _ := msg["reason"].(string)
					p.mu.Lock()
					wasAudio := p.state.Active && (p.state.Kind == "audio" || p.state.Kind == "radio")
					if wasAudio && reason == "eof" {
						p.state.Ended = true
						p.state.Active = false
						cb := p.audioEnded
						p.mu.Unlock()
						if cb != nil {
							go cb()
						}
						continue
					}
					if wasAudio && reason == "error" {
						p.state.Error = "播放失败，请检查网络或文件"
					}
					p.mu.Unlock()
				}
				continue
			}
			// Property responses matched by request_id ranges
			if rid, ok := msg["request_id"].(float64); ok {
				p.mu.Lock()
				switch int(rid) % 10000 {
				case 9001:
					if v, ok := msg["data"].(float64); ok {
						p.state.Position = v
					}
				case 9002:
					if v, ok := msg["data"].(float64); ok {
						p.state.Duration = v
					}
				case 9003:
					if v, ok := msg["data"].(bool); ok {
						p.state.Paused = v
					}
				case 9004:
					if v, ok := msg["data"].(string); ok && v != "" {
						p.state.MediaTitle = v
					}
				}
				p.mu.Unlock()
			}
		}
	}()

	ticker := time.NewTicker(300 * time.Millisecond)
	defer ticker.Stop()
	sendProp := func(id int, prop string) {
		p.mu.Lock()
		c := p.mpvConn
		if c == nil {
			p.mu.Unlock()
			return
		}
		req := map[string]any{"command": []any{"get_property", prop}, "request_id": id}
		b, _ := json.Marshal(req)
		b = append(b, '\n')
		_ = c.SetWriteDeadline(time.Now().Add(300 * time.Millisecond))
		_, _ = c.Write(b)
		p.mu.Unlock()
	}
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			p.mu.Lock()
			active := p.state.Active && (p.state.Kind == "audio" || p.state.Kind == "radio")
			p.mu.Unlock()
			if active {
				sendProp(9001, "time-pos")
				sendProp(9002, "duration")
				sendProp(9003, "pause")
				sendProp(9004, "media-title")
			}
		}
	}
}

func (p *Player) PlayAudio(url, title, sub, source, kind, userAgent, cookie string, startPos float64) error {
	p.stopVideoOnly()
	if err := p.ensureMPV(); err != nil {
		return err
	}
	p.mu.Lock()
	p.state = PlaybackState{
		Active: true,
		Kind:   kind,
		Title:  title,
		Sub:    sub,
		Path:   url,
		Source: source,
		Paused: false,
		Volume: p.state.Volume,
	}
	vol := p.state.Volume
	p.mu.Unlock()

	if userAgent != "" {
		_, _ = p.mpvCmdJSON("set_property", "user-agent", userAgent)
	} else {
		_, _ = p.mpvCmdJSON("set_property", "user-agent", "ZeroMedia/1.0")
	}
	if cookie != "" {
		_, _ = p.mpvCmdJSON("set_property", "http-header-fields", []string{"Cookie: " + cookie})
	} else {
		_, _ = p.mpvCmdJSON("set_property", "http-header-fields", []string{})
	}
	_, _ = p.mpvCmdJSON("set_property", "volume", vol)
	_, _ = p.mpvCmdJSON("set_property", "pause", false)
	if startPos > 2 && kind == "audio" {
		_, _ = p.mpvCmdJSON("loadfile", url, "replace", -1, fmt.Sprintf("start=%.1f", startPos))
	} else {
		_, _ = p.mpvCmdJSON("loadfile", url, "replace")
	}
	if p.fft != nil {
		p.fft.Start()
	}
	return nil
}

func probeMedia(url, userAgent, cookie string) (duration float64, hasAudio bool) {
	args := []string{"-v", "error"}
	if userAgent != "" {
		args = append(args, "-user_agent", userAgent)
	}
	if cookie != "" {
		args = append(args, "-headers", "Cookie: "+cookie+"\r\n")
	}
	args = append(args, "-show_entries", "format=duration:stream=codec_type", "-of", "json", url)
	cmd := exec.Command("ffprobe", args...)
	out, err := cmd.Output()
	if err != nil {
		return 0, true
	}
	var res struct {
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
		Streams []struct {
			CodecType string `json:"codec_type"`
		} `json:"streams"`
	}
	if json.Unmarshal(out, &res) != nil {
		return 0, true
	}
	if res.Format.Duration != "" {
		fmt.Sscanf(res.Format.Duration, "%f", &duration)
	}
	for _, s := range res.Streams {
		if s.CodecType == "audio" {
			hasAudio = true
		}
	}
	return duration, hasAudio
}

func (p *Player) PlayVideo(url, title, source, userAgent, cookie string, startPos float64) error {
	p.stopMPV()
	p.stopVideoOnly()

	dur, hasAud := probeMedia(url, userAgent, cookie)
	p.mu.Lock()
	p.userAgent = userAgent
	p.httpCookie = cookie
	p.videoURL = url
	p.videoHasAud = hasAud
	p.state = PlaybackState{
		Active:   true,
		Kind:     "video",
		Title:    title,
		Path:     url,
		Source:   source,
		Paused:   false,
		Position: startPos,
		Duration: dur,
		Volume:   p.state.Volume,
	}
	vol := p.state.Volume
	p.mu.Unlock()

	setSystemVolume(vol)
	return p.spawnVideoFFmpeg(startPos)
}

func (p *Player) spawnVideoFFmpeg(startPos float64) error {
	p.mu.Lock()
	url := p.videoURL
	ua := p.userAgent
	ck := p.httpCookie
	hasAud := p.videoHasAud
	p.videoBase = startPos
	p.videoStart = time.Now()
	stopCh := make(chan struct{})
	p.videoStop = stopCh
	p.mu.Unlock()

	args := []string{"-v", "error", "-nostdin", "-re"}
	if ua != "" {
		args = append(args, "-user_agent", ua)
	}
	if ck != "" {
		args = append(args, "-headers", "Cookie: "+ck+"\r\n")
	}
	if startPos > 1 {
		args = append(args, "-ss", fmt.Sprintf("%.1f", startPos))
	}
	args = append(args, "-i", url)

	// Video raw RGB565 output to stdout
	vf := fmt.Sprintf("scale=%d:%d:force_original_aspect_ratio=decrease,pad=%d:%d:(ow-iw)/2:(oh-ih)/2:color=black",
		ScreenW, ScreenH, ScreenW, ScreenH)
	args = append(args,
		"-map", "0:v:0",
		"-vf", vf,
		"-r", "24",
		"-f", "rawvideo",
		"-pix_fmt", "rgb565le",
		"pipe:1",
	)

	// Audio output straight to PulseAudio/PipeWire in the same ffmpeg process (locked A/V sync!)
	if hasAud {
		args = append(args,
			"-map", "0:a:0?",
			"-ac", "2",
			"-ar", "48000",
			"-f", "pulse",
			"-name", "ZeroMedia",
			"default",
		)
	}

	cmd := exec.Command("ffmpeg", args...)
	cmd.Env = baseEnv()
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGTERM}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}

	p.mu.Lock()
	p.ffmpegCmd = cmd
	p.mu.Unlock()

	frameSize := ScreenW * ScreenH * 2
	go func() {
		buf := make([]byte, frameSize)
		naturalEnd := false
		for {
			select {
			case <-stopCh:
				return
			default:
			}
			_, err := io.ReadFull(stdout, buf)
			if err != nil {
				if err == io.EOF || err == io.ErrUnexpectedEOF {
					naturalEnd = true
				}
				break
			}
			p.mu.Lock()
			cb := p.videoOnOSD
			p.mu.Unlock()
			if cb != nil {
				cb(buf)
			}
		}
		_ = cmd.Wait()
		select {
		case <-stopCh:
			return
		default:
		}
		p.mu.Lock()
		pos := p.videoBase + time.Since(p.videoStart).Seconds()
		p.state.Active = false
		p.state.Ended = naturalEnd
		doneCB := p.videoDone
		p.mu.Unlock()
		if doneCB != nil {
			doneCB(naturalEnd, pos)
		}
	}()
	return nil
}

func (p *Player) TogglePause() {
	p.mu.Lock()
	if !p.state.Active {
		p.mu.Unlock()
		return
	}
	kind := p.state.Kind
	paused := !p.state.Paused
	p.state.Paused = paused
	if kind == "video" {
		cmd := p.ffmpegCmd
		if cmd != nil && cmd.Process != nil {
			if paused {
				p.videoPausedAt = time.Now()
				_ = cmd.Process.Signal(syscall.SIGSTOP)
			} else {
				if !p.videoPausedAt.IsZero() {
					p.videoStart = p.videoStart.Add(time.Since(p.videoPausedAt))
					p.videoPausedAt = time.Time{}
				}
				_ = cmd.Process.Signal(syscall.SIGCONT)
			}
		}
		p.mu.Unlock()
		return
	}
	p.mu.Unlock()
	_, _ = p.mpvCmdJSON("set_property", "pause", paused)
}

func (p *Player) Seek(delta float64) {
	p.mu.Lock()
	if !p.state.Active {
		p.mu.Unlock()
		return
	}
	kind := p.state.Kind
	if kind == "radio" {
		p.mu.Unlock()
		return
	}
	if kind == "video" {
		cur := p.videoBase
		if !p.videoStart.IsZero() {
			cur += time.Since(p.videoStart).Seconds()
		}
		target := cur + delta
		if target < 0 {
			target = 0
		}
		if p.state.Duration > 0 && target > p.state.Duration-1 {
			target = p.state.Duration - 1
		}
		p.state.Paused = false
		p.mu.Unlock()
		p.stopVideoOnly()
		_ = p.spawnVideoFFmpeg(target)
		return
	}
	p.mu.Unlock()
	_, _ = p.mpvCmdJSON("seek", delta, "relative")
}

func (p *Player) SetVolume(vol int) {
	if vol < 0 {
		vol = 0
	}
	if vol > 100 {
		vol = 100
	}
	p.mu.Lock()
	p.state.Volume = vol
	isAudio := p.mpvConn != nil
	p.mu.Unlock()

	if isAudio {
		_, _ = p.mpvCmdJSON("set_property", "volume", vol)
	}
	setSystemVolume(vol)
}

func setSystemVolume(vol int) {
	go func() {
		cmd := exec.Command("wpctl", "set-volume", "@DEFAULT_AUDIO_SINK@", fmt.Sprintf("%.2f", float64(vol)/100.0))
		cmd.Env = baseEnv()
		_ = cmd.Run()
	}()
}

func (p *Player) stopVideoOnly() {
	p.mu.Lock()
	if p.videoStop != nil {
		close(p.videoStop)
		p.videoStop = nil
	}
	cmd := p.ffmpegCmd
	p.ffmpegCmd = nil
	p.mu.Unlock()
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Signal(syscall.SIGCONT)
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
	}
}

func (p *Player) stopMPV() {
	p.mu.Lock()
	if p.stopPoll != nil {
		close(p.stopPoll)
		p.stopPoll = nil
	}
	conn := p.mpvConn
	p.mpvConn = nil
	cmd := p.mpvCmd
	p.mpvCmd = nil
	p.mu.Unlock()
	if conn != nil {
		_ = conn.Close()
	}
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
	}
	_ = os.Remove(mpvSockPath)
}

func (p *Player) Stop() {
	if p.fft != nil {
		p.fft.Stop()
	}
	p.stopVideoOnly()
	p.mu.Lock()
	wasAudio := p.state.Active && (p.state.Kind == "audio" || p.state.Kind == "radio")
	p.state.Active = false
	p.state.Paused = false
	p.state.Position = 0
	p.state.Duration = 0
	p.state.Error = ""
	p.mu.Unlock()
	if wasAudio {
		_, _ = p.mpvCmdJSON("stop")
	}
}

func (p *Player) Shutdown() {
	if p.fft != nil {
		p.fft.Stop()
	}
	p.stopVideoOnly()
	p.stopMPV()
}
