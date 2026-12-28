package main

import (
	"bufio"
	"encoding/binary"
	"os"
	"strings"
)

type KeyEvent struct {
	Name string // "up","down","left","right","enter","esc","space","bs","tab","char"
	Ch   rune
}

const (
	evKey = 0x01

	keyEsc       = 1
	key1         = 2
	key2         = 3
	key3         = 4
	key4         = 5
	key5         = 6
	key6         = 7
	key7         = 8
	key8         = 9
	key9         = 10
	key0         = 11
	keyMinus     = 12
	keyEqual     = 13
	keyBackspace = 14
	keyTab       = 15
	keyQ         = 16
	keyW         = 17
	keyE         = 18
	keyR         = 19
	keyT         = 20
	keyY         = 21
	keyU         = 22
	keyI         = 23
	keyO         = 24
	keyP         = 25
	keyLBrace    = 26
	keyRBrace    = 27
	keyEnter     = 28
	keyLCtrl     = 29
	keyA         = 30
	keyS         = 31
	keyD         = 32
	keyF         = 33
	keyG         = 34
	keyH         = 35
	keyJ         = 36
	keyK         = 37
	keyL         = 38
	keySemicolon = 39
	keyApostrophe = 40
	keyGrave     = 41
	keyLShift    = 42
	keyBackslash = 43
	keyZ         = 44
	keyX         = 45
	keyC         = 46
	keyV         = 47
	keyB         = 48
	keyN         = 49
	keyM         = 50
	keyComma     = 51
	keyDot       = 52
	keySlash     = 53
	keyRShift    = 54
	keySpace     = 57
	keyRCtrl     = 97
	keyUp        = 103
	keyLeft      = 105
	keyRight     = 106
	keyDown      = 108
	keyVolDown        = 114
	keyVolUp          = 115
	keyMute           = 113
	keyNextSong       = 163
	keyPlayPause      = 164
	keyPrevSong       = 165
	keyBrightnessDown = 224
	keyBrightnessUp   = 225
)

func findKeyboardDevice() string {
	f, err := os.Open("/proc/bus/input/devices")
	if err != nil {
		return "/dev/input/event3"
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	matched := false
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "N: Name=") {
			low := strings.ToLower(line)
			matched = strings.Contains(low, "tca8418") || strings.Contains(low, "keyboard")
		} else if matched && strings.HasPrefix(line, "H: Handlers=") {
			for _, tok := range strings.Fields(line) {
				if strings.HasPrefix(tok, "event") {
					return "/dev/input/" + tok
				}
			}
		} else if strings.TrimSpace(line) == "" {
			matched = false
		}
	}
	return "/dev/input/event3"
}

func StartInputReader(ch chan<- KeyEvent, stop <-chan struct{}) {
	go func() {
		dev := findKeyboardDevice()
		f, err := os.Open(dev)
		if err != nil {
			return
		}
		defer f.Close()

		buf := make([]byte, 24) // 64-bit Linux struct input_event
		shift := false
		for {
			select {
			case <-stop:
				return
			default:
			}
			n, err := f.Read(buf)
			if err != nil {
				return
			}
			if n < 24 {
				continue
			}
			evType := binary.LittleEndian.Uint16(buf[16:18])
			code := binary.LittleEndian.Uint16(buf[18:20])
			val := int32(binary.LittleEndian.Uint32(buf[20:24]))
			if evType != evKey {
				continue
			}
			if code == keyLShift || code == keyRShift {
				shift = (val != 0)
				continue
			}
			// Track Esc press/release for 2-second hold-to-quit
			if code == keyEsc || code == keyGrave {
				if val == 1 {
					ch <- KeyEvent{Name: "esc_down"}
				} else if val == 0 {
					ch <- KeyEvent{Name: "esc_up"}
				}
				continue
			}
			// Handle press (1) and autorepeat (2)
			if val == 0 {
				continue
			}
			if ev, ok := mapKey(code, shift); ok {
				ch <- ev
			}
		}
	}()
}

func mapKey(code uint16, shift bool) (KeyEvent, bool) {
	switch code {
	case keyUp:
		return KeyEvent{Name: "up"}, true
	case keyDown:
		return KeyEvent{Name: "down"}, true
	case keyLeft:
		return KeyEvent{Name: "left"}, true
	case keyRight:
		return KeyEvent{Name: "right"}, true
	case keyEnter:
		return KeyEvent{Name: "enter"}, true
	case keyEsc, keyGrave:
		return KeyEvent{Name: "esc"}, true
	case keyBackspace:
		return KeyEvent{Name: "bs"}, true
	case keyTab:
		return KeyEvent{Name: "tab"}, true
	case keySpace:
		return KeyEvent{Name: "space", Ch: ' '}, true
	case keyVolUp:
		return KeyEvent{Name: "volup"}, true
	case keyVolDown:
		return KeyEvent{Name: "voldown"}, true
	case keyMute:
		return KeyEvent{Name: "mute"}, true
	case keyPlayPause:
		return KeyEvent{Name: "space", Ch: ' '}, true
	case keyPrevSong:
		return KeyEvent{Name: "prev"}, true
	case keyNextSong:
		return KeyEvent{Name: "next"}, true
	case keyBrightnessDown:
		return KeyEvent{Name: "brdown"}, true
	case keyBrightnessUp:
		return KeyEvent{Name: "brup"}, true
	case keyMinus:
		return KeyEvent{Name: "char", Ch: '-'}, true
	case keyEqual:
		if shift {
			return KeyEvent{Name: "char", Ch: '+'}, true
		}
		return KeyEvent{Name: "char", Ch: '='}, true
	case keyLBrace:
		return KeyEvent{Name: "char", Ch: '['}, true
	case keyRBrace:
		return KeyEvent{Name: "char", Ch: ']'}, true
	case keyComma:
		return KeyEvent{Name: "char", Ch: ','}, true
	case keyDot:
		return KeyEvent{Name: "char", Ch: '.'}, true
	case keySlash:
		return KeyEvent{Name: "char", Ch: '/'}, true
	case keySemicolon:
		return KeyEvent{Name: "char", Ch: ';'}, true
	case keyQ:
		return KeyEvent{Name: "char", Ch: 'q'}, true
	case keyW:
		return KeyEvent{Name: "char", Ch: 'w'}, true
	case keyE:
		return KeyEvent{Name: "char", Ch: 'e'}, true
	case keyR:
		return KeyEvent{Name: "char", Ch: 'r'}, true
	case keyT:
		return KeyEvent{Name: "char", Ch: 't'}, true
	case keyY:
		return KeyEvent{Name: "char", Ch: 'y'}, true
	case keyU:
		return KeyEvent{Name: "char", Ch: 'u'}, true
	case keyI:
		return KeyEvent{Name: "char", Ch: 'i'}, true
	case keyO:
		return KeyEvent{Name: "char", Ch: 'o'}, true
	case keyP:
		return KeyEvent{Name: "char", Ch: 'p'}, true
	case keyA:
		return KeyEvent{Name: "char", Ch: 'a'}, true
	case keyS:
		return KeyEvent{Name: "char", Ch: 's'}, true
	case keyD:
		return KeyEvent{Name: "char", Ch: 'd'}, true
	case keyF:
		return KeyEvent{Name: "up"}, true
	case keyX:
		return KeyEvent{Name: "down"}, true
	case keyZ:
		return KeyEvent{Name: "left"}, true
	case keyC:
		return KeyEvent{Name: "right"}, true
	case keyG:
		return KeyEvent{Name: "char", Ch: 'g'}, true
	case keyH:
		return KeyEvent{Name: "char", Ch: 'h'}, true
	case keyJ:
		return KeyEvent{Name: "char", Ch: 'j'}, true
	case keyK:
		return KeyEvent{Name: "char", Ch: 'k'}, true
	case keyL:
		return KeyEvent{Name: "char", Ch: 'l'}, true
	case keyV:
		return KeyEvent{Name: "char", Ch: 'v'}, true
	case keyB:
		return KeyEvent{Name: "char", Ch: 'b'}, true
	case keyN:
		return KeyEvent{Name: "char", Ch: 'n'}, true
	case keyM:
		return KeyEvent{Name: "char", Ch: 'm'}, true
	case key0:
		return KeyEvent{Name: "char", Ch: '0'}, true
	case key1:
		return KeyEvent{Name: "char", Ch: '1'}, true
	case key2:
		return KeyEvent{Name: "char", Ch: '2'}, true
	case key3:
		return KeyEvent{Name: "char", Ch: '3'}, true
	case key4:
		return KeyEvent{Name: "char", Ch: '4'}, true
	case key5:
		return KeyEvent{Name: "char", Ch: '5'}, true
	case key6:
		return KeyEvent{Name: "char", Ch: '6'}, true
	case key7:
		return KeyEvent{Name: "char", Ch: '7'}, true
	case key8:
		return KeyEvent{Name: "char", Ch: '8'}, true
	case key9:
		return KeyEvent{Name: "char", Ch: '9'}, true
	}
	return KeyEvent{}, false
}
