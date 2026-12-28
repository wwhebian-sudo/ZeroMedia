package main

import (
	"encoding/binary"
	"io"
	"math"
	"math/cmplx"
	"os/exec"
	"sync"
	"syscall"
)

type SpectrumAnalyzer struct {
	mu      sync.Mutex
	bars    [16]float64
	running bool
	cmd     *exec.Cmd
	stopCh  chan struct{}
}

func NewSpectrumAnalyzer() *SpectrumAnalyzer {
	return &SpectrumAnalyzer{}
}

func (s *SpectrumAnalyzer) Start() {
	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		return
	}
	s.running = true
	stopCh := make(chan struct{})
	s.stopCh = stopCh
	s.mu.Unlock()

	go func() {
		defer func() {
			s.mu.Lock()
			s.running = false
			s.cmd = nil
			s.mu.Unlock()
		}()

		// Capture system output monitor via ffmpeg pulse (16kHz mono s16le)
		cmd := exec.Command("ffmpeg",
			"-v", "error",
			"-nostdin",
			"-f", "pulse",
			"-i", "default.monitor",
			"-ac", "1",
			"-ar", "16000",
			"-f", "s16le",
			"pipe:1",
		)
		cmd.Env = baseEnv()
		cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGTERM}
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			return
		}
		if err := cmd.Start(); err != nil {
			return
		}
		s.mu.Lock()
		s.cmd = cmd
		s.mu.Unlock()

		const N = 512
		raw := make([]byte, N*2)
		samples := make([]complex128, N)
		hann := make([]float64, N)
		for i := 0; i < N; i++ {
			hann[i] = 0.5 * (1 - math.Cos(2*math.Pi*float64(i)/float64(N-1)))
		}
		// Logarithmic bin ranges for 16 bars across 60Hz..7000Hz (bin width = 31.25Hz)
		edges := []int{1, 2, 3, 4, 6, 8, 11, 15, 20, 27, 36, 48, 64, 86, 116, 156, 224}

		for {
			select {
			case <-stopCh:
				_ = cmd.Process.Kill()
				_, _ = cmd.Process.Wait()
				return
			default:
			}
			_, err := io.ReadFull(stdout, raw)
			if err != nil {
				break
			}
			for i := 0; i < N; i++ {
				v := float64(int16(binary.LittleEndian.Uint16(raw[i*2:i*2+2]))) / 32768.0
				samples[i] = complex(v*hann[i], 0)
			}
			fftInPlace(samples)

			s.mu.Lock()
			for b := 0; b < 16; b++ {
				lo, hi := edges[b], edges[b+1]
				if hi <= lo {
					hi = lo + 1
				}
				var sum float64
				for k := lo; k < hi && k < N/2; k++ {
					m := cmplx.Abs(samples[k])
					sum += m
				}
				avg := sum / float64(hi-lo)
				// Gentle log scaling + frequency boost for highs
				norm := math.Log1p(avg*0.35*(1.0+float64(b)*0.12)) / 2.2
				if norm > 1.0 {
					norm = 1.0
				}
				if norm < 0.06 {
					norm = 0.06
				}
				// Fast attack, smooth decay
				if norm > s.bars[b] {
					s.bars[b] = s.bars[b]*0.25 + norm*0.75
				} else {
					s.bars[b] = s.bars[b]*0.72 + norm*0.28
				}
			}
			s.mu.Unlock()
		}
		_ = cmd.Wait()
	}()
}

func (s *SpectrumAnalyzer) Stop() {
	s.mu.Lock()
	if s.stopCh != nil {
		close(s.stopCh)
		s.stopCh = nil
	}
	cmd := s.cmd
	s.cmd = nil
	s.mu.Unlock()
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}

func (s *SpectrumAnalyzer) Bars() []float64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]float64, 16)
	copy(out, s.bars[:])
	return out
}

func (s *SpectrumAnalyzer) HasSignal() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, v := range s.bars {
		if v > 0.09 {
			return true
		}
	}
	return false
}

// Pure-Go iterative radix-2 Cooley-Tukey FFT.
func fftInPlace(a []complex128) {
	n := len(a)
	for i, j := 1, 0; i < n; i++ {
		bit := n >> 1
		for ; j&bit != 0; bit >>= 1 {
			j ^= bit
		}
		j ^= bit
		if i < j {
			a[i], a[j] = a[j], a[i]
		}
	}
	for l := 2; l <= n; l <<= 1 {
		ang := -2 * math.Pi / float64(l)
		wl := complex(math.Cos(ang), math.Sin(ang))
		for i := 0; i < n; i += l {
			w := complex(1, 0)
			for j := 0; j < l/2; j++ {
				u := a[i+j]
				v := a[i+j+l/2] * w
				a[i+j] = u + v
				a[i+j+l/2] = u - v
				w *= wl
			}
		}
	}
}
