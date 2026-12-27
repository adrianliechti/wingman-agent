package main

import (
	"errors"
	"fmt"
	"image"
	"slices"
	"strings"
	"time"
	"unicode/utf16"
	"unsafe"

	"github.com/adrianliechti/wingman-agent/pkg/harness/tool/computer"
	"golang.org/x/sys/windows"
)

var (
	procSendInput        = user32.NewProc("SendInput")
	procGetSystemMetrics = user32.NewProc("GetSystemMetrics")
	procGetAsyncKeyState = user32.NewProc("GetAsyncKeyState")
	procMapVirtualKey    = user32.NewProc("MapVirtualKeyW")

	procSendMessageTimeout = user32.NewProc("SendMessageTimeoutW")
)

const (
	mouseMove   = 0x0001
	mouseWheel  = 0x0800
	mouseHWheel = 0x1000
	keyExtended = 0x0001
	keyUp       = 0x0002
	keyUnicode  = 0x0004
)

// Virtual keys. Text goes through Unicode events, without paste.
var winKeys = map[string]uint16{
	"backspace": 0x08, "tab": 0x09, "enter": 0x0D, "escape": 0x1B, "space": 0x20,
	"pageup": 0x21, "pagedown": 0x22, "end": 0x23, "home": 0x24,
	"left": 0x25, "up": 0x26, "right": 0x27, "down": 0x28, "delete": 0x2E,
}

var winModifiers = map[string]uint16{"shift": 0x10, "ctrl": 0x11, "alt": 0x12}

// inputEvent has the size of the INPUT union on 64-bit Windows.
type inputEvent [5]uint64

func sendInput(events ...inputEvent) error {
	n, _, err := procSendInput.Call(uintptr(len(events)), uintptr(unsafe.Pointer(&events[0])), unsafe.Sizeof(events[0]))
	if int(n) != len(events) {
		return fmt.Errorf("Windows blocked the input: %w", err)
	}
	return nil
}

func systemMetric(index uintptr) int {
	n, _, _ := procGetSystemMetrics.Call(index)
	return int(int32(n))
}

func mouseEvent(flags uint32, p image.Point, data int32) inputEvent {
	e := struct {
		kind, _           uint32
		x, y, data        int32
		flags, time, _pad uint32
		extra             uintptr
	}{flags: flags, data: data}
	if flags&mouseMove != 0 {
		const absolute, virtualDesk = 0x8000, 0x4000
		e.flags |= absolute | virtualDesk
		// Round up, so that Windows rounds back down to the same pixel.
		normal := func(v, origin, size int) int32 {
			size = max(size, 1)
			return int32(((v-origin)*65536 + size - 1) / size)
		}
		e.x = normal(p.X, systemMetric(76), systemMetric(78))
		e.y = normal(p.Y, systemMetric(77), systemMetric(79))
	}
	return *(*inputEvent)(unsafe.Pointer(&e))
}

func keyEvent(key, scan uint16, flags uint32) inputEvent {
	e := struct {
		kind, _           uint32
		key, scan         uint16
		flags, time, _pad uint32
		extra, _          uintptr
	}{kind: 1, key: key, scan: scan, flags: flags}
	return *(*inputEvent)(unsafe.Pointer(&e))
}

func press(key uint16, up bool) inputEvent {
	scan, _, _ := procMapVirtualKey.Call(uintptr(key), 0)
	var flags uint32
	if key >= 0x21 && key <= 0x2E {
		flags |= keyExtended
	}
	if up {
		flags |= keyUp
	}
	return keyEvent(key, uint16(scan), flags)
}

// Keys the user holds would turn a click or text into a shortcut.
func modifiersReleased() error {
	for _, key := range []uintptr{0x10, 0x11, 0x12, 0x5B, 0x5C} {
		if state, _, _ := procGetAsyncKeyState.Call(key); state&0x8000 != 0 {
			return errors.New("a modifier key is held down on the keyboard")
		}
	}
	return nil
}

func modifierEvents(keys []string) (down, up []inputEvent) {
	for _, name := range keys {
		if key, ok := winModifiers[name]; ok {
			down = append(down, press(key, false))
			up = append(up, press(key, true))
		}
	}
	slices.Reverse(up)
	return down, up
}

func runeEvents(r rune) []inputEvent {
	switch r {
	case '\n':
		return []inputEvent{press(winKeys["enter"], false), press(winKeys["enter"], true)}
	case '\t':
		return []inputEvent{press(winKeys["tab"], false), press(winKeys["tab"], true)}
	}
	var events []inputEvent
	units := utf16.Encode([]rune{r})
	for _, unit := range units {
		events = append(events, keyEvent(0, unit, keyUnicode))
	}
	for _, unit := range units {
		events = append(events, keyEvent(0, unit, keyUnicode|keyUp))
	}
	return events
}

// Notepad on Windows 11 is busy for about 50 ms after a new line.
const keyDelay, enterDelay = 15 * time.Millisecond, 120 * time.Millisecond

// settle lets the app in front handle the last event. Some, such as Notepad,
// read all waiting keys first and then see only the last character and the
// final state of the modifiers.
func settle(delay time.Duration) {
	time.Sleep(delay)
	hwnd := windows.GetForegroundWindow()
	info := windows.GUIThreadInfo{}
	info.Size = uint32(unsafe.Sizeof(info))
	if windows.GetGUIThreadInfo(0, &info) == nil && info.Focus != 0 {
		hwnd = info.Focus
	}
	const abortIfHung = 0x2
	_, _, _ = procSendMessageTimeout.Call(uintptr(hwnd), 0, 0, 0, abortIfHung, 500, 0)
}

// Browsers scroll 100 pixels per notch. Many apps ignore partial notches.
func notches(pixels int) int32 {
	if pixels == 0 {
		return 0
	}
	n := (max(pixels, -pixels) + 50) / 100
	n = max(n, 1)
	if pixels < 0 {
		n = -n
	}
	return int32(n * 120)
}

// sendAction checks the pointer position or the keyboard focus before each
// step and never leaves a key or button pressed.
func sendAction(origin image.Point, a computer.Action, at func(image.Point) error, focused func() error) error {
	down, up := modifierEvents(a.Keys)
	batch := func(events ...inputEvent) error {
		if len(down) == 0 {
			return sendInput(events...)
		}
		err := sendInput(slices.Concat(down, events)...)
		settle(keyDelay)
		return errors.Join(err, sendInput(up...))
	}
	p := a.Point.Add(origin)
	if err := modifiersReleased(); err != nil {
		return err
	}
	delay := keyDelay
	defer func() { settle(delay) }()
	switch a.Type {
	case "type":
		for _, r := range strings.ReplaceAll(a.Text, "\r\n", "\n") {
			if err := focused(); err != nil {
				return err
			}
			if err := sendInput(runeEvents(r)...); err != nil {
				return err
			}
			if r == '\n' {
				settle(enterDelay)
			} else {
				settle(keyDelay)
			}
		}
		return nil
	case "keypress":
		name := a.Keys[len(a.Keys)-1]
		key, ok := winKeys[name]
		if !ok {
			if len(name) != 1 {
				return fmt.Errorf("unsupported key %q", name)
			}
			key = uint16(name[0]) // letters and digits
			if key >= 'a' && key <= 'z' {
				key -= 'a' - 'A'
			}
		}
		if err := focused(); err != nil {
			return err
		}
		if name == "enter" {
			delay = enterDelay
		}
		err := sendInput(append(slices.Clone(down), press(key, false))...)
		settle(keyDelay)
		return errors.Join(err, sendInput(append([]inputEvent{press(key, true)}, up...)...))
	}
	if err := at(p); err != nil {
		return err
	}
	button := a.Button
	if systemMetric(23) != 0 { // the user swapped the buttons
		switch button {
		case "right":
			button = "left"
		case "left", "":
			button = "right"
		}
	}
	downFlag, upFlag, data := uint32(0x0002), uint32(0x0004), int32(0)
	switch button {
	case "right":
		downFlag, upFlag = 0x0008, 0x0010
	case "wheel":
		downFlag, upFlag = 0x0020, 0x0040
	case "back":
		downFlag, upFlag, data = 0x0080, 0x0100, 1
	case "forward":
		downFlag, upFlag, data = 0x0080, 0x0100, 2
	}
	// Every event carries its position, so a pointer the user moves
	// meanwhile cannot take the click elsewhere.
	hold := func(p image.Point) inputEvent { return mouseEvent(mouseMove|downFlag, p, data) }
	release := func(p image.Point) inputEvent { return mouseEvent(mouseMove|upFlag, p, data) }
	switch a.Type {
	case "move":
		return sendInput(mouseEvent(mouseMove, p, 0))
	case "click":
		return batch(hold(p), release(p))
	case "double_click":
		return batch(hold(p), release(p), hold(p), release(p))
	case "scroll":
		events := []inputEvent{mouseEvent(mouseMove, p, 0)}
		if n := notches(a.Scroll.Y); n != 0 {
			events = append(events, mouseEvent(mouseMove|mouseWheel, p, -n))
		}
		if n := notches(a.Scroll.X); n != 0 {
			events = append(events, mouseEvent(mouseMove|mouseHWheel, p, n))
		}
		return batch(events...)
	case "drag":
		return drag(origin, a.Path, at, down, up, hold, release)
	}
	return errors.New("unsupported window input")
}

// Apps only start a drag after the pointer moved a few pixels, so send steps.
func drag(origin image.Point, path []image.Point, at func(image.Point) error, down, up []inputEvent, hold, release func(image.Point) inputEvent) (err error) {
	last := path[0].Add(origin)
	defer func() { err = errors.Join(err, sendInput(append([]inputEvent{release(last)}, up...)...)) }()
	if err := sendInput(append(slices.Clone(down), hold(last))...); err != nil {
		return err
	}
	const steps = 8
	for _, next := range path[1:] {
		next = next.Add(origin)
		for i := 1; i <= steps; i++ {
			time.Sleep(8 * time.Millisecond)
			p := last.Add(next.Sub(last).Mul(i).Div(steps))
			if err := at(p); err != nil {
				return err
			}
			if err := sendInput(mouseEvent(mouseMove, p, 0)); err != nil {
				return err
			}
		}
		last = next
	}
	return nil
}
