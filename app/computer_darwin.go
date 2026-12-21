//go:build darwin && cgo

package main

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework Cocoa -framework ApplicationServices -framework ScreenCaptureKit -framework CoreMedia -framework CoreVideo -framework CoreImage
#include <ApplicationServices/ApplicationServices.h>
#include <stdlib.h>

char *wmTargets(void);
bool wmHasPicker(void);
void wmRunPickerLoop(void);
void wmStopPickerLoop(void);
void *wmPick(bool display);
int wmPickStatus(void *handle, uint32_t *wid, pid_t *pid, char **failure);
char *wmPickTitle(void *handle);
void *wmPickFrame(void *handle, size_t *length, char **failure);
void wmPickClose(void *handle);
const char *wmControlPanel(void);
bool wmInputAllowed(pid_t pid, bool prompt);
bool wmDisplayControlAllowed(bool prompt);
bool wmCanReadWindow(CGWindowID wid, pid_t pid, CGRect frame);
bool wmTestPointer(void);
bool wmFrame(CGWindowID wid, pid_t pid, bool front, CGRect *rect);
void wmOpenControlSettings(void);
void wmActivate(pid_t pid, CGRect frame, bool raise);
bool wmFocused(pid_t pid, CGRect frame);
CGEventRef wmMouse(CGWindowID wid, CGEventType type, CGPoint local, CGMouseButton button, int count);
void *wmScreenshot(uint32_t wid, pid_t pid, bool display, size_t *length, char **failure);
*/
import "C"

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"time"
	"unicode/utf16"
	"unsafe"

	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool/computer"
	"github.com/adrianliechti/wingman-agent/server"
)

type macTarget struct {
	ID      C.CGWindowID
	PID     C.pid_t
	Label   string
	App     string
	Bounds  image.Rectangle
	Display bool
	Blocked bool
	Own     bool
	Active  bool
}

type macSurface struct {
	macTarget
	capture     unsafe.Pointer
	stopped     chan struct{}
	stopMonitor context.CancelFunc
	size        image.Point
	activate    bool
	windows     []macTarget
	recipient   macTarget
	launch      *macLaunch
}

// The host shares the app's executable but normally serves HTTP without a
// run loop. ScreenCaptureKit delivers picker callbacks on the main queue.
func runDesktopHost(args []string) error {
	if !C.wmHasPicker() {
		return runHost(args)
	}
	done := make(chan error, 1)
	go func() {
		done <- runHost(args)
		C.wmStopPickerLoop()
	}()
	C.wmRunPickerLoop()
	return <-done
}

func macTargets() ([]macTarget, error) {
	list := C.wmTargets()
	if list == nil {
		return nil, errors.New("Desktop sharing requires macOS 14 or later.")
	}
	defer C.free(unsafe.Pointer(list))
	var targets []macTarget
	if err := json.Unmarshal([]byte(C.GoString(list)), &targets); err != nil {
		return nil, err
	}
	return targets, nil
}

func computerTargets() ([]server.ComputerTarget, error) {
	if C.wmHasPicker() {
		return []server.ComputerTarget{
			{Kind: "window", SystemPicker: true, TestControl: testPointer, Open: func(ctx context.Context) (computer.Surface, error) { return pickDesktop(ctx, false) }},
			{Kind: "display", SystemPicker: true, TestControl: testPointer, Open: func(ctx context.Context) (computer.Surface, error) { return pickDesktop(ctx, true) }},
		}, nil
	}
	targets, err := macTargets()
	if err != nil {
		return nil, err
	}
	var choices []server.ComputerTarget
	for _, target := range targets {
		if target.Blocked {
			continue
		}
		kind := "window"
		if target.Display {
			kind = "display"
		}
		choices = append(choices, server.ComputerTarget{Kind: kind, Label: target.Label, Access: target.access, TestControl: testPointer, Open: func(ctx context.Context) (computer.Surface, error) {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			return &macSurface{macTarget: target}, nil
		}})
	}
	return choices, nil
}

func testPointer() error {
	if !C.wmTestPointer() {
		return errors.New("Wingman couldn't verify pointer movement. Release the mouse buttons, keep the pointer still and try again.")
	}
	return nil
}

func (t macTarget) access(prompt bool) server.ComputerAccess {
	return t.permissions(prompt, bool(C.CGPreflightScreenCaptureAccess()))
}

// A picker grant already authorizes the selected content. Don't request
// system-wide Screen Recording when checking permission to send input.
func (w *macSurface) ControlAccess(prompt bool) server.ComputerAccess {
	dest := w.macTarget
	if w.Display {
		if w.launch != nil {
			// Opening an application with NSWorkspace posts no input.
			return server.ComputerAccess{Screen: true, Control: true}
		}
		if w.recipient.PID > 0 {
			dest = w.recipient
		}
	}
	return dest.permissions(prompt, true)
}

func (t macTarget) permissions(prompt, screen bool) server.ComputerAccess {
	access := server.ComputerAccess{Panel: C.GoString(C.wmControlPanel()), Screen: screen, App: t.App}
	if exe, err := os.Executable(); err == nil {
		bundle := filepath.Dir(filepath.Dir(filepath.Dir(exe)))
		if filepath.Ext(bundle) == ".app" {
			access.Bundle = bundle
		}
	}
	var frame C.CGRect
	switch {
	case t.Display:
		access.Control = bool(C.wmDisplayControlAllowed(C.bool(prompt)))
	case t.PID > 0 && !t.Blocked && bool(C.wmFrame(t.ID, t.PID, false, &frame)):
		access.Control = bool(C.wmInputAllowed(t.PID, C.bool(prompt)))
		if access.Control && !bool(C.wmCanReadWindow(t.ID, t.PID, frame)) {
			access.Control = false
			access.Issue = "Wingman couldn't identify this window through macOS Accessibility. Bring it forward and try again."
		}
	default:
		access.Issue = "The selected window is no longer available. Choose another window."
	}
	if prompt && !access.Control && access.Issue == "" {
		C.wmOpenControlSettings()
	}
	return access
}

// Resolve only the exact item returned by the system picker. The picker
// filter also backs the stream, so a different window can never replace it.
func pickDesktop(ctx context.Context, display bool) (computer.Surface, error) {
	handle := C.wmPick(C.bool(display))
	if handle == nil {
		return nil, errors.New("the macOS sharing picker is unavailable")
	}
	defer func() {
		if handle != nil {
			C.wmPickClose(handle)
		}
	}()
	tick := time.NewTicker(60 * time.Millisecond)
	defer tick.Stop()
	timeout := time.NewTimer(2 * time.Minute)
	defer timeout.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-timeout.C:
			return nil, errors.New("the macOS sharing picker timed out")
		case <-tick.C:
		}
		var id C.uint32_t
		var pid C.pid_t
		var failure *C.char
		status := C.wmPickStatus(handle, &id, &pid, &failure)
		if status == -2 {
			return nil, context.Canceled
		}
		if status < 0 {
			defer C.free(unsafe.Pointer(failure))
			return nil, errors.New(C.GoString(failure))
		}
		if status == 0 {
			continue
		}
		items, err := macTargets()
		if err != nil {
			return nil, err
		}
		for _, item := range items {
			if item.Display != display || item.ID != C.CGWindowID(id) || item.PID != pid || item.Blocked {
				continue
			}
			if title := C.wmPickTitle(handle); title != nil {
				item.Label = item.App + " — " + C.GoString(title)
				C.free(unsafe.Pointer(title))
			}
			w := &macSurface{macTarget: item, capture: handle, stopped: make(chan struct{})}
			v, err := w.View()
			if err != nil {
				return nil, err
			}
			w.size = v.Size
			monitor, stop := context.WithCancel(ctx)
			w.stopMonitor = stop
			handle = nil
			go w.monitor(monitor)
			return w, nil
		}
		return nil, errors.New("choose a visible display or a window of an app other than Wingman")
	}
}

func (w *macSurface) monitor(ctx context.Context) {
	defer close(w.stopped)
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if C.wmPickStatus(w.capture, nil, nil, nil) < 0 {
				return
			}
		}
	}
}

func (w *macSurface) Close() {
	if w.capture != nil {
		w.stopMonitor()
		<-w.stopped
		C.wmPickClose(w.capture)
		w.capture = nil
	}
}

func (w *macSurface) Stopped() <-chan struct{} { return w.stopped }

func (w *macSurface) View() (computer.View, error) {
	if w.capture != nil && C.wmPickStatus(w.capture, nil, nil, nil) != 1 {
		return computer.View{}, errors.New("macOS is no longer sharing visible content")
	}
	var rect C.CGRect
	if w.Display {
		id := C.CGDirectDisplayID(w.ID)
		if C.CGDisplayIsActive(id) == 0 {
			return computer.View{}, errors.New("the shared display is no longer active")
		}
		rect = C.CGDisplayBounds(id)
	} else if !C.wmFrame(w.ID, w.PID, false, &rect) {
		return computer.View{}, errors.New("the shared window is no longer visible")
	}
	view := w.view(rect)
	if w.size.X > 0 && w.size != view.Size {
		return computer.View{}, errors.New("the shared target was resized, stop and share it again")
	}
	return view, nil
}

func (w macTarget) view(rect C.CGRect) computer.View {
	return computer.View{
		Target: w.Label,
		Origin: image.Pt(int(rect.origin.x), int(rect.origin.y)),
		Size:   image.Pt(int(rect.size.width), int(rect.size.height)),
	}
}

func (w *macSurface) Screenshot(ctx context.Context) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if w.Display {
		windows, err := macTargets()
		if err != nil {
			return nil, err
		}
		w.windows = windows
	}
	var n C.size_t
	var failure *C.char
	var data unsafe.Pointer
	if w.capture != nil {
		data = C.wmPickFrame(w.capture, &n, &failure)
	} else {
		data = C.wmScreenshot(C.uint32_t(w.ID), w.PID, C.bool(w.Display), &n, &failure)
	}
	if failure != nil {
		defer C.free(unsafe.Pointer(failure))
		return nil, errors.New(C.GoString(failure))
	}
	if data == nil {
		return nil, errors.New("ScreenCaptureKit did not return an image for the selected target")
	}
	defer C.free(data)
	if n > tool.MaxImageSourceBytes {
		return nil, errors.New("screenshot too large")
	}
	w.recipient = macTarget{}
	w.launch = nil
	w.activate = true
	return C.GoBytes(data, C.int(n)), ctx.Err()
}

// A display allows switching apps between screenshots. Resolve clicks in
// front-to-back order and bind the entire approved batch to one app window.
// Never post global events or send keystrokes to an app behind the target.
func displayRecipient(windows []macTarget, view computer.View, a computer.Action) (macTarget, error) {
	display := image.Rectangle{Min: view.Origin, Max: view.Origin.Add(view.Size)}
	for _, window := range windows {
		if window.Display || !window.Bounds.Overlaps(display) {
			continue
		}
		if a.Type == "type" || a.Type == "keypress" {
			// Never guess a keyboard recipient behind Wingman or on another
			// display. The caller can click a visible field to establish focus.
			if !window.Active || window.Own {
				return macTarget{}, errors.New("click a visible window on this display before typing, or share that window directly")
			}
		} else if !a.Point.Add(view.Origin).In(window.Bounds) {
			continue
		}
		if window.Blocked || window.PID <= 0 {
			break
		}
		return window, nil
	}
	return macTarget{}, errors.New("select a visible application window on the shared display")
}

func (w *macSurface) InputTarget(view computer.View, actions []computer.Action) (string, error) {
	if !w.Display {
		return view.Target, nil
	}
	w.recipient = macTarget{}
	if w.launch != nil && len(actions) > 0 && actions[0].Type == "open_app" {
		return view.Target, nil
	}
	var dest macTarget
	for _, a := range actions {
		switch a.Type {
		case "screenshot", "wait":
			continue
		case "type", "keypress":
			if dest.ID != 0 {
				continue // the preceding action will have focused dest
			}
		}
		window, err := displayRecipient(w.windows, view, a)
		if err != nil {
			return "", err
		}
		if dest.ID != 0 && dest.ID != window.ID {
			return "", errors.New("use one application window per computer call")
		}
		dest = window
		for _, point := range a.Path {
			a.Point = point
			if hit, err := displayRecipient(w.windows, view, a); err != nil || hit.ID != dest.ID {
				return "", errors.New("keep the drag inside one visible window")
			}
		}
	}
	w.recipient = dest
	return dest.Label + " on " + view.Target, nil
}

func (w *macSurface) inputWindow(view computer.View, a computer.Action) (macTarget, error) {
	if !w.Display {
		return w.macTarget, nil
	}
	if !w.activate && (a.Type == "type" || a.Type == "keypress") {
		// The preceding click focused this exact window. Input still checks
		// its PID, frame and AX focus before each key.
		return w.recipient, nil
	}
	current, err := macTargets()
	if err != nil {
		return macTarget{}, err
	}
	dest, err := displayRecipient(current, view, a)
	if err != nil {
		return macTarget{}, err
	}
	expected := w.recipient
	if expected.ID != dest.ID || expected.PID != dest.PID || expected.Bounds != dest.Bounds {
		return macTarget{}, errors.New("the destination window changed, take a fresh screenshot")
	}
	return dest, nil
}

func (w *macSurface) Input(ctx context.Context, view computer.View, a computer.Action) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if a.Type == "open_app" {
		return w.openApplication(ctx, a.Text)
	}
	dest, err := w.inputWindow(view, a)
	if err != nil {
		return err
	}
	frame := func(front bool) (C.CGRect, bool) {
		var rect C.CGRect
		if !C.wmFrame(dest.ID, dest.PID, C.bool(front), &rect) {
			return rect, false
		}
		actual := dest.view(rect)
		if w.Display {
			return rect, actual.Origin == dest.Bounds.Min && actual.Size == dest.Bounds.Size()
		}
		return rect, actual == view
	}
	authorized := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if w.capture != nil && C.wmPickStatus(w.capture, nil, nil, nil) != 1 {
			return errors.New("macOS is no longer sharing visible content")
		}
		if !C.wmInputAllowed(dest.PID, false) {
			return fmt.Errorf("macOS no longer allows input in %s, check %s before continuing", dest.App, C.GoString(C.wmControlPanel()))
		}
		return nil
	}
	focused := func() bool {
		rect, ok := frame(true)
		return ok && bool(C.wmFocused(dest.PID, rect))
	}
	check := func() error {
		if err := authorized(); err != nil {
			return err
		}
		if !focused() {
			return errors.New("shared window moved or lost focus")
		}
		return ctx.Err()
	}
	// Activate once per approved batch. Wait for the selected window, not
	// just its app, and never retake focus between actions.
	if w.activate {
		w.activate = false
		if err := authorized(); err != nil {
			return err
		}
		rect, ok := frame(false)
		if !ok {
			return errors.New("shared window moved before activation")
		}
		_, front := frame(true)
		C.wmActivate(dest.PID, rect, C.bool(!front))
		deadline := time.Now().Add(time.Second)
		for !focused() {
			if time.Now().After(deadline) {
				return errors.New("could not focus the selected window, bring it forward and take a fresh screenshot")
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(30 * time.Millisecond):
			}
		}
	}
	if err := check(); err != nil {
		return err
	}

	var flags C.CGEventFlags
	for _, key := range a.Keys {
		flags |= macModifiers[key]
	}
	post := func(event C.CGEventRef) error {
		if event == 0 {
			return errors.New("could not create input event")
		}
		defer C.CFRelease(C.CFTypeRef(event))
		C.CGEventSetFlags(event, flags)
		if a.Type != "keypress" && a.Type != "type" {
			// Process-directed events do not pass through the global mouse
			// hit test. Supply the selected window explicitly for AppKit.
			C.CGEventSetIntegerValueField(event, C.kCGMouseEventWindowUnderMousePointer, C.int64_t(dest.ID))
			C.CGEventSetIntegerValueField(event, C.kCGMouseEventWindowUnderMousePointerThatCanHandleThisEvent, C.int64_t(dest.ID))
		}
		C.CGEventPostToPid(dest.PID, event)
		return nil
	}
	press := func(key C.CGKeyCode, text []uint16) error {
		for _, down := range []bool{true, false} {
			event := C.CGEventCreateKeyboardEvent(0, key, C.bool(down))
			if len(text) > 0 && event != 0 {
				C.CGEventKeyboardSetUnicodeString(event, C.UniCharCount(len(text)), (*C.UniChar)(unsafe.Pointer(&text[0])))
			}
			if err := post(event); err != nil {
				return err
			}
		}
		return nil
	}
	origin := view.Origin
	point := func(p image.Point) C.CGPoint {
		return C.CGPointMake(C.CGFloat(origin.X+p.X), C.CGFloat(origin.Y+p.Y))
	}
	switch a.Type {
	case "type":
		// Keep UTF-16 surrogate pairs together within each event.
		runes := []rune(a.Text)
		for len(runes) > 0 {
			if err := check(); err != nil {
				return err
			}
			n := min(len(runes), 10)
			if err := press(0, utf16.Encode(runes[:n])); err != nil {
				return err
			}
			runes = runes[n:]
		}
		return nil
	case "keypress":
		key := a.Keys[len(a.Keys)-1]
		code, ok := macKeys[key]
		if !ok {
			return fmt.Errorf("unsupported key %q", key)
		}
		return press(code, nil)
	case "scroll":
		event := C.CGEventCreateScrollWheelEvent2(0, C.kCGScrollEventUnitPixel, 2, C.int32_t(-a.Scroll.Y), C.int32_t(-a.Scroll.X), 0)
		if event != 0 {
			C.CGEventSetLocation(event, point(a.Point))
		}
		return post(event)
	case "move", "click", "double_click", "drag":
	default:
		return errors.New("unsupported window input")
	}
	button := C.CGMouseButton(map[string]int{"right": 1, "wheel": 2, "back": 3, "forward": 4}[a.Button])
	down, up := C.CGEventType(C.kCGEventLeftMouseDown), C.CGEventType(C.kCGEventLeftMouseUp)
	if button == 1 {
		down, up = C.kCGEventRightMouseDown, C.kCGEventRightMouseUp
	} else if button > 1 {
		down, up = C.kCGEventOtherMouseDown, C.kCGEventOtherMouseUp
	}
	mouse := func(kind C.CGEventType, p image.Point, count int) error {
		if w.Display {
			p = p.Add(view.Origin).Sub(dest.Bounds.Min)
		}
		local := C.CGPointMake(C.CGFloat(p.X), C.CGFloat(p.Y))
		return post(C.wmMouse(dest.ID, kind, local, button, C.int(count)))
	}
	if a.Type == "move" {
		return mouse(C.kCGEventMouseMoved, a.Point, 0)
	}
	if err := mouse(down, a.Point, 1); err != nil {
		return err
	}
	p := a.Point
	if a.Type == "drag" {
		for _, next := range a.Path[1:] {
			if err := check(); err != nil {
				return errors.Join(err, mouse(up, p, 1))
			}
			if err := mouse(C.kCGEventLeftMouseDragged, next, 1); err != nil {
				return errors.Join(err, mouse(up, p, 1))
			}
			p = next
		}
	}
	if err := mouse(up, p, 1); err != nil || a.Type != "double_click" {
		return err
	}
	if err := check(); err != nil {
		return err
	}
	if err := mouse(down, p, 2); err != nil {
		return err
	}
	return mouse(up, p, 2)
}

var macModifiers = map[string]C.CGEventFlags{
	"cmd": C.kCGEventFlagMaskCommand, "shift": C.kCGEventFlagMaskShift,
	"ctrl": C.kCGEventFlagMaskControl, "alt": C.kCGEventFlagMaskAlternate,
}

// macOS virtual key codes. Text goes through Unicode events, without paste.
var macKeys = map[string]C.CGKeyCode{
	"a": 0, "s": 1, "d": 2, "f": 3, "h": 4, "g": 5, "z": 6, "x": 7, "c": 8, "v": 9, "b": 11,
	"q": 12, "w": 13, "e": 14, "r": 15, "y": 16, "t": 17, "1": 18, "2": 19, "3": 20, "4": 21,
	"6": 22, "5": 23, "9": 25, "7": 26, "8": 28, "0": 29, "o": 31, "u": 32, "i": 34, "p": 35,
	"enter": 36, "l": 37, "j": 38, "k": 40, "n": 45, "m": 46, "tab": 48, "space": 49, "backspace": 51,
	"escape": 53, "home": 115, "pageup": 116, "delete": 117, "end": 119, "pagedown": 121,
	"left": 123, "right": 124, "down": 125, "up": 126,
}
