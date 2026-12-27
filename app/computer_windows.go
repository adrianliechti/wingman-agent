package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool/computer"
	"github.com/adrianliechti/wingman-agent/server"
	"golang.org/x/image/draw"
	"golang.org/x/sys/windows"
)

var (
	user32 = windows.NewLazySystemDLL("user32.dll")
	gdi32  = windows.NewLazySystemDLL("gdi32.dll")

	procSetThreadDpiAwarenessContext = user32.NewProc("SetThreadDpiAwarenessContext")
	procFindWindowEx                 = user32.NewProc("FindWindowExW")
	procGetWindowText                = user32.NewProc("GetWindowTextW")
	procGetWindowLongPtr             = user32.NewProc("GetWindowLongPtrW")
	procGetLayeredWindowAttributes   = user32.NewProc("GetLayeredWindowAttributes")
	procGetWindowRect                = user32.NewProc("GetWindowRect")
	procGetAncestor                  = user32.NewProc("GetAncestor")
	procIsIconic                     = user32.NewProc("IsIconic")
	procIsHungAppWindow              = user32.NewProc("IsHungAppWindow")
	procWindowFromPoint              = user32.NewProc("WindowFromPoint")
	procSetForegroundWindow          = user32.NewProc("SetForegroundWindow")
	procEnumDisplayMonitors          = user32.NewProc("EnumDisplayMonitors")
	procGetMonitorInfo               = user32.NewProc("GetMonitorInfoW")
	procOpenInputDesktop             = user32.NewProc("OpenInputDesktop")
	procCloseDesktop                 = user32.NewProc("CloseDesktop")
	procPrintWindow                  = user32.NewProc("PrintWindow")
	procGetDC                        = user32.NewProc("GetDC")
	procReleaseDC                    = user32.NewProc("ReleaseDC")

	procCreateCompatibleDC = gdi32.NewProc("CreateCompatibleDC")
	procCreateDIBSection   = gdi32.NewProc("CreateDIBSection")
	procSelectObject       = gdi32.NewProc("SelectObject")
	procBitBlt             = gdi32.NewProc("BitBlt")
	procGdiFlush           = gdi32.NewProc("GdiFlush")
	procDeleteObject       = gdi32.NewProc("DeleteObject")
	procDeleteDC           = gdi32.NewProc("DeleteDC")
)

type winSurface struct {
	desktopTarget
	stopped     chan struct{}
	stopMonitor context.CancelFunc
	size        image.Point
	activate    bool
	windows     []desktopTarget
	recipient   desktopTarget
	launch      *winApp
}

func runDesktopHost(args []string) error { return runHost(args) }

// Positions are only real pixels on a thread that is aware of each display's scale.
func desktopThread() func() {
	runtime.LockOSThread()
	old, _, _ := procSetThreadDpiAwarenessContext.Call(^uintptr(3)) // per monitor, version 2
	return func() {
		_, _, _ = procSetThreadDpiAwarenessContext.Call(old)
		runtime.UnlockOSThread()
	}
}

func fromRect(r windows.Rect) image.Rectangle {
	return image.Rect(int(r.Left), int(r.Top), int(r.Right), int(r.Bottom))
}

// The visible frame, without the invisible resize borders.
func windowFrame(hwnd windows.HWND) image.Rectangle {
	var r windows.Rect
	if windows.DwmGetWindowAttribute(hwnd, windows.DWMWA_EXTENDED_FRAME_BOUNDS, unsafe.Pointer(&r), uint32(unsafe.Sizeof(r))) != nil {
		return windowRect(hwnd)
	}
	return fromRect(r)
}

func windowRect(hwnd windows.HWND) image.Rectangle {
	var r windows.Rect
	_, _, _ = procGetWindowRect.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&r)))
	return fromRect(r)
}

func windowText(hwnd windows.HWND) string {
	var text [512]uint16
	_, _, _ = procGetWindowText.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&text[0])), uintptr(len(text)))
	return windows.UTF16ToString(text[:])
}

func windowClass(hwnd windows.HWND) string {
	var class [128]uint16
	_, _ = windows.GetClassName(hwnd, &class[0], int32(len(class)))
	return windows.UTF16ToString(class[:])
}

func ancestor(hwnd windows.HWND, flag uintptr) windows.HWND {
	root, _, _ := procGetAncestor.Call(uintptr(hwnd), flag)
	return windows.HWND(root)
}

func windowShown(hwnd windows.HWND) bool {
	if iconic, _, _ := procIsIconic.Call(uintptr(hwnd)); iconic != 0 || !windows.IsWindowVisible(hwnd) {
		return false
	}
	var cloaked uint32 // on another virtual desktop, or a suspended store app
	_ = windows.DwmGetWindowAttribute(hwnd, windows.DWMWA_CLOAKED, unsafe.Pointer(&cloaked), uint32(unsafe.Sizeof(cloaked)))
	return cloaked == 0
}

// Overlays that let every click through, such as those of graphics drivers.
func windowPhantom(hwnd windows.HWND, style uintptr) bool {
	const transparent, layered, alphaFlag = 0x20, 0x80000, 0x2
	if style&layered == 0 {
		return false
	}
	var alpha byte
	var flags uint32
	ok, _, _ := procGetLayeredWindowAttributes.Call(uintptr(hwnd), 0, uintptr(unsafe.Pointer(&alpha)), uintptr(unsafe.Pointer(&flags)))
	return style&transparent != 0 || ok != 0 && flags&alphaFlag != 0 && alpha == 0
}

type winProcess struct {
	app      string
	own      bool
	elevated bool
}

var appNames sync.Map // executable path to product name

func appName(path string) string {
	if name, ok := appNames.Load(path); ok {
		return name.(string)
	}
	name := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	if size, err := windows.GetFileVersionInfoSize(path, nil); err == nil && size > 0 {
		info := make([]byte, size)
		var langs *[2]uint16
		var text *uint16
		var n uint32
		if windows.GetFileVersionInfo(path, 0, size, unsafe.Pointer(&info[0])) == nil &&
			windows.VerQueryValue(unsafe.Pointer(&info[0]), `\VarFileInfo\Translation`, unsafe.Pointer(&langs), &n) == nil && n >= 4 &&
			windows.VerQueryValue(unsafe.Pointer(&info[0]), fmt.Sprintf(`\StringFileInfo\%04x%04x\FileDescription`, langs[0], langs[1]), unsafe.Pointer(&text), &n) == nil && n > 1 {
			if s := strings.TrimSpace(windows.UTF16PtrToString(text)); s != "" {
				name = s
			}
		}
		runtime.KeepAlive(info)
	}
	appNames.Store(path, name)
	return name
}

func integrity(process windows.Handle) (uint32, error) {
	var token windows.Token
	if err := windows.OpenProcessToken(process, windows.TOKEN_QUERY, &token); err != nil {
		return 0, err
	}
	defer token.Close()
	buf := make([]uint64, 16) // Windows refuses an unaligned buffer
	var n uint32
	if err := windows.GetTokenInformation(token, windows.TokenIntegrityLevel, (*byte)(unsafe.Pointer(&buf[0])), uint32(len(buf)*8), &n); err != nil {
		return 0, err
	}
	sid := (*windows.Tokenmandatorylabel)(unsafe.Pointer(&buf[0])).Label.Sid
	level := sid.SubAuthority(uint32(sid.SubAuthorityCount()) - 1)
	runtime.KeepAlive(buf)
	return level, nil
}

// Windows drops input for a process with more rights without an error.
func processOf(pid uint32) (winProcess, error) {
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return winProcess{elevated: true}, err
	}
	defer windows.CloseHandle(handle)
	var buf [windows.MAX_LONG_PATH]uint16
	size := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(handle, 0, &buf[0], &size); err != nil {
		return winProcess{elevated: true}, err
	}
	path := windows.UTF16ToString(buf[:size])
	own, err := os.Executable()
	if err != nil {
		return winProcess{elevated: true}, err
	}
	mine, err := integrity(windows.CurrentProcess())
	if err != nil {
		return winProcess{elevated: true}, err
	}
	level, err := integrity(handle)
	return winProcess{
		app:      appName(path),
		own:      strings.EqualFold(path, own) || strings.EqualFold(filepath.Base(path), "Wingman Agent.exe"),
		elevated: err != nil || level > mine,
	}, err
}

var displayList struct {
	sync.Mutex
	handles []uint64
}

var displayCallback = windows.NewCallback(func(monitor, _, _, _ uintptr) uintptr {
	displayList.handles = append(displayList.handles, uint64(monitor))
	return 1
})

func displayBounds(id uint64) (bounds image.Rectangle, primary, ok bool) {
	info := struct {
		size          uint32
		monitor, work windows.Rect
		flags         uint32
	}{}
	info.size = uint32(unsafe.Sizeof(info))
	r, _, _ := procGetMonitorInfo.Call(uintptr(id), uintptr(unsafe.Pointer(&info)))
	return fromRect(info.monitor), info.flags&1 != 0, r != 0
}

func topWindows() []windows.HWND {
	for range 5 {
		var list []windows.HWND
		var last uintptr
		for len(list) < 10000 {
			next, _, err := procFindWindowEx.Call(0, last, 0, 0)
			if next == 0 {
				// The previous window closed meanwhile, so the rest is missing.
				if errors.Is(err, windows.ERROR_INVALID_WINDOW_HANDLE) {
					break
				}
				return list
			}
			list = append(list, windows.HWND(next))
			last = next
		}
	}
	return nil
}

func isDesktopClass(class string) bool { return class == "Progman" || class == "WorkerW" }

func winTargets() ([]desktopTarget, error) {
	defer desktopThread()()
	var targets []desktopTarget
	processes := map[uint32]winProcess{}
	front := windows.GetForegroundWindow()
	for _, hwnd := range topWindows() {
		if !windowShown(hwnd) {
			continue
		}
		style, _, _ := procGetWindowLongPtr.Call(uintptr(hwnd), ^uintptr(19)) // GWL_EXSTYLE
		bounds := windowFrame(hwnd)
		if bounds.Empty() || windowPhantom(hwnd, style) {
			continue
		}
		var pid uint32
		if _, err := windows.GetWindowThreadProcessId(hwnd, &pid); err != nil || pid == 0 {
			continue
		}
		process, ok := processes[pid]
		if !ok {
			process, _ = processOf(pid)
			processes[pid] = process
		}
		title := windowText(hwnd)
		if title == "" { // menus and drop-downs belong to a titled window
			title = windowText(ancestor(hwnd, 3))
		}
		label := process.app
		switch class := windowClass(hwnd); {
		case isDesktopClass(class):
			label = "Desktop"
		case class == "Shell_TrayWnd" || class == "Shell_SecondaryTrayWnd":
			label = "Taskbar"
		case title != "" && title != label:
			label = strings.TrimPrefix(label+" — "+title, " — ")
		}
		targets = append(targets, desktopTarget{
			ID: uint64(hwnd), PID: int32(pid), Label: label, App: process.app, Bounds: bounds,
			Own: process.own, Blocked: process.own || process.elevated,
			Active: hwnd == front, Floating: style&0x8 != 0, // WS_EX_TOPMOST
		})
	}
	displayList.Lock()
	defer displayList.Unlock()
	displayList.handles = nil
	if r, _, err := procEnumDisplayMonitors.Call(0, 0, displayCallback, 0); r == 0 {
		return nil, fmt.Errorf("Windows did not list the displays: %w", err)
	}
	for i, id := range displayList.handles {
		bounds, primary, ok := displayBounds(id)
		if !ok {
			continue
		}
		main := ""
		if primary {
			main = " (main)"
		}
		targets = append(targets, desktopTarget{
			ID: id, Display: true, Bounds: bounds,
			Label: fmt.Sprintf("Display %d%s · %d × %d", i+1, main, bounds.Dx(), bounds.Dy()),
		})
	}
	return targets, nil
}

// The user can see and pick these. The taskbar and the desktop only make
// sense as part of a display.
func shareable(targets []desktopTarget) []desktopTarget {
	var items []desktopTarget
	for _, t := range targets {
		if t.Display {
			items = append(items, t)
		}
	}
	for _, t := range targets {
		if t.Display || t.Blocked || t.Label == "Desktop" || t.Label == "Taskbar" || t.Label == "" ||
			t.Bounds.Dx() < 100 || t.Bounds.Dy() < 60 || windowText(windows.HWND(t.ID)) == "" {
			continue
		}
		items = append(items, t)
	}
	return items
}

var computerPicker func(context.Context) (server.DesktopSurface, error)

// Windows' own capture picker does not tell which window was chosen, so
// input could not be limited to it.
func computerSources(ctx context.Context, _ bool) ([]server.DesktopSource, error) {
	targets, err := winTargets()
	if err != nil {
		return nil, err
	}
	var sources []server.DesktopSource
	for _, t := range shareable(targets) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		source := server.DesktopSource{Kind: "window", Title: windowText(windows.HWND(t.ID)), Detail: t.App, Image: thumbnail(t)}
		if t.Display {
			source.Kind = "display"
			source.Title, source.Detail, _ = strings.Cut(t.Label, " · ")
		}
		source.Open = func(ctx context.Context) (server.DesktopSurface, error) { return share(ctx, t) }
		sources = append(sources, source)
	}
	return sources, nil
}

func thumbnail(t desktopTarget) []byte {
	if hung, _, _ := procIsHungAppWindow.Call(uintptr(t.ID)); !t.Display && hung != 0 {
		return nil // would block the capture
	}
	img, err := grab(t, t.Bounds)
	if err != nil {
		return nil
	}
	size := img.Bounds().Size()
	scale := min(1, 480/float64(size.X), 300/float64(size.Y))
	small := image.NewRGBA(image.Rect(0, 0, max(1, int(float64(size.X)*scale)), max(1, int(float64(size.Y)*scale))))
	draw.ApproxBiLinear.Scale(small, small.Bounds(), img, img.Bounds(), draw.Src, nil)
	var out bytes.Buffer
	if jpeg.Encode(&out, small, &jpeg.Options{Quality: 80}) != nil {
		return nil
	}
	return out.Bytes()
}

func share(ctx context.Context, target desktopTarget) (server.DesktopSurface, error) {
	w := &winSurface{desktopTarget: target, stopped: make(chan struct{})}
	view, err := w.View()
	if err != nil {
		return nil, err
	}
	w.size = view.Size
	monitor, stop := context.WithCancel(ctx)
	w.stopMonitor = stop
	go w.monitor(monitor)
	return w, nil
}

func (w *winSurface) monitor(ctx context.Context) {
	defer close(w.stopped)
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if w.Display {
				if _, _, ok := displayBounds(w.ID); !ok {
					return
				}
			} else if !windows.IsWindow(windows.HWND(w.ID)) {
				return
			}
		}
	}
}

func (w *winSurface) Close() {
	if w.stopMonitor != nil {
		w.stopMonitor()
		<-w.stopped
	}
}

func (w *winSurface) Stopped() <-chan struct{} { return w.stopped }

func (w *winSurface) Kind() string {
	if w.Display {
		return "display"
	}
	return "window"
}

// Windows has no separate grant for input. Windows of apps with more rights
// are never offered.
func (w *winSurface) ControlAccess(bool) server.ComputerAccess {
	return server.ComputerAccess{App: w.App, Control: true}
}

func (w *winSurface) View() (computer.View, error) {
	defer desktopThread()()
	bounds := image.Rectangle{}
	if w.Display {
		var ok bool
		if bounds, _, ok = displayBounds(w.ID); !ok {
			return computer.View{}, errors.New("the shared display is no longer active")
		}
	} else {
		hwnd := windows.HWND(w.ID)
		var pid uint32
		_, _ = windows.GetWindowThreadProcessId(hwnd, &pid)
		if int32(pid) != w.PID || !windowShown(hwnd) {
			return computer.View{}, errors.New("the shared window is no longer visible")
		}
		bounds = windowFrame(hwnd)
	}
	if w.size.X > 0 && w.size != bounds.Size() {
		return computer.View{}, errors.New("the shared target was resized, stop and share it again")
	}
	return computer.View{Target: w.Label, Origin: bounds.Min, Size: bounds.Size()}, nil
}

// The lock screen and administrator prompts run on a desktop of their own.
func desktopAvailable() error {
	desktop, _, _ := procOpenInputDesktop.Call(0, 0, 0x1) // DESKTOP_READOBJECTS
	if desktop == 0 {
		return errors.New("Windows shows the lock screen or an administrator prompt. Ask the user to complete it")
	}
	_, _, _ = procCloseDesktop.Call(desktop)
	return nil
}

func (w *winSurface) Screenshot(ctx context.Context) ([]byte, error) {
	view, err := w.View()
	if err != nil {
		return nil, err
	}
	if w.Display {
		if w.windows, err = settledTargets(ctx, winTargets); err != nil {
			return nil, err
		}
	}
	img, err := grab(w.desktopTarget, image.Rectangle{Min: view.Origin, Max: view.Origin.Add(view.Size)})
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := (&png.Encoder{CompressionLevel: png.BestSpeed}).Encode(&out, img); err != nil {
		return nil, err
	}
	if out.Len() > tool.MaxImageSourceBytes {
		return nil, errors.New("screenshot too large")
	}
	w.recipient = desktopTarget{}
	w.launch = nil
	w.activate = true
	return out.Bytes(), ctx.Err()
}

func grab(t desktopTarget, bounds image.Rectangle) (*image.NRGBA, error) {
	defer desktopThread()()
	if err := desktopAvailable(); err != nil {
		return nil, err
	}
	area := bounds
	if !t.Display {
		area = windowRect(windows.HWND(t.ID)) // PrintWindow includes the invisible borders
	}
	width, height := area.Dx(), area.Dy()
	if width <= 0 || height <= 0 || width > 1<<15 || height > 1<<15 || !bounds.In(area) {
		return nil, errors.New("the shared target has no visible content")
	}
	screen, _, err := procGetDC.Call(0)
	if screen == 0 {
		return nil, fmt.Errorf("capture the screen: %w", err)
	}
	defer procReleaseDC.Call(0, screen)
	memory, _, err := procCreateCompatibleDC.Call(screen)
	if memory == 0 {
		return nil, fmt.Errorf("capture the screen: %w", err)
	}
	defer procDeleteDC.Call(memory)
	header := struct {
		size                   uint32
		width, height          int32
		planes, bits           uint16
		compression, sizeImage uint32
		x, y                   int32
		used, important        uint32
	}{size: 40, width: int32(width), height: -int32(height), planes: 1, bits: 32}
	var bits unsafe.Pointer
	bitmap, _, err := procCreateDIBSection.Call(memory, uintptr(unsafe.Pointer(&header)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if bitmap == 0 || bits == nil {
		return nil, fmt.Errorf("capture the screen: %w", err)
	}
	defer procDeleteObject.Call(bitmap)
	previous, _, _ := procSelectObject.Call(memory, bitmap)
	defer procSelectObject.Call(memory, previous)
	var ok uintptr
	if t.Display {
		const copyLayered = 0x00CC0020 | 0x40000000 // SRCCOPY | CAPTUREBLT
		ok, _, err = procBitBlt.Call(memory, 0, 0, uintptr(width), uintptr(height), screen, uintptr(area.Min.X), uintptr(area.Min.Y), copyLayered)
	} else {
		ok, _, err = procPrintWindow.Call(uintptr(t.ID), memory, 2) // PW_RENDERFULLCONTENT
	}
	if ok == 0 {
		return nil, fmt.Errorf("Windows did not return an image of the shared target: %w", err)
	}
	_, _, _ = procGdiFlush.Call()
	source := unsafe.Slice((*byte)(bits), width*height*4)
	img := image.NewNRGBA(image.Rectangle{Max: bounds.Size()})
	offset := bounds.Min.Sub(area.Min)
	for y := range bounds.Dy() {
		from := source[((y+offset.Y)*width+offset.X)*4:]
		to := img.Pix[y*img.Stride:]
		for x := 0; x < bounds.Dx()*4; x += 4 {
			to[x], to[x+1], to[x+2], to[x+3] = from[x+2], from[x+1], from[x], 255
		}
	}
	return img, nil
}

func (w *winSurface) InputTarget(view computer.View, actions []computer.Action) (string, error) {
	if !w.Display {
		return view.Target, nil
	}
	w.recipient = desktopTarget{}
	if w.launch != nil && len(actions) > 0 && actions[0].Type == "open_app" {
		return view.Target, nil
	}
	dest, err := batchRecipient(w.windows, view, actions)
	if err != nil {
		return "", err
	}
	w.recipient = dest
	return dest.Label + " on " + view.Target, nil
}

func (w *winSurface) inputWindow(view computer.View, a computer.Action) (desktopTarget, error) {
	if !w.Display {
		dest := w.desktopTarget
		dest.Bounds = image.Rectangle{Min: view.Origin, Max: view.Origin.Add(view.Size)}
		return dest, nil
	}
	if !w.activate && (a.Type == "type" || a.Type == "keypress") {
		return w.recipient, nil // the preceding click focused this window
	}
	current, err := winTargets()
	if err != nil {
		return desktopTarget{}, err
	}
	dest, err := displayRecipient(current, view, a)
	if err != nil {
		return desktopTarget{}, err
	}
	if w.recipient.ID != dest.ID || w.recipient.PID != dest.PID || w.recipient.Bounds != dest.Bounds {
		return desktopTarget{}, errors.New("the destination window changed, take a fresh screenshot")
	}
	return dest, nil
}

// Input on Windows goes to whatever is in front, so check right before
// each event that this is still the approved window.
func (w *winSurface) Input(ctx context.Context, view computer.View, a computer.Action) error {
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
	defer desktopThread()()
	hwnd := windows.HWND(dest.ID)
	if w.activate && !w.Display && windows.GetForegroundWindow() != hwnd {
		if err := desktopAvailable(); err != nil {
			return err
		}
		if err := bringForward(ctx, hwnd); err != nil {
			return err
		}
	}
	w.activate = false
	ready := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := desktopAvailable(); err != nil {
			return err
		}
		if !windowShown(hwnd) || windowFrame(hwnd) != dest.Bounds {
			return errors.New("shared window moved or closed")
		}
		return nil
	}
	at := func(p image.Point) error {
		if err := ready(); err != nil {
			return err
		}
		if !hits(p, hwnd) {
			return errors.New("another window covers this point, take a fresh screenshot")
		}
		return nil
	}
	focused := func() error {
		if err := ready(); err != nil {
			return err
		}
		if windows.GetForegroundWindow() != hwnd {
			return errors.New("the window lost focus, take a fresh screenshot")
		}
		return nil
	}
	return sendAction(view.Origin, a, at, focused)
}

func hits(p image.Point, dest windows.HWND) bool {
	hit, _, _ := procWindowFromPoint.Call(uintptr(uint32(int32(p.X))) | uintptr(uint32(int32(p.Y)))<<32)
	root := ancestor(windows.HWND(hit), 2) // GA_ROOT
	return root == dest || isDesktopClass(windowClass(root)) && isDesktopClass(windowClass(dest))
}

func bringForward(ctx context.Context, hwnd windows.HWND) error {
	// Only a process that made the last input may change the front window.
	if err := sendInput(mouseEvent(0, image.Point{}, 0)); err != nil {
		return err
	}
	_, _, _ = procSetForegroundWindow.Call(uintptr(hwnd))
	deadline := time.Now().Add(time.Second)
	for windows.GetForegroundWindow() != hwnd {
		if time.Now().After(deadline) {
			return errors.New("could not focus the selected window. A dialog of this app may be in front, which needs sharing the display")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(30 * time.Millisecond):
		}
	}
	return nil
}

func (w *winSurface) ComputerInstructions() string {
	if !w.Display {
		return "This is one Windows window. Use CTRL shortcuts, not CMD. System shortcuts, dialogs in separate windows and launching other applications are unavailable."
	}
	return "This is a Windows display. Use CTRL shortcuts, not CMD. To open an installed app, send CTRL+ESC, type its exact app name, and press ENTER in a single batch. Wingman opens it directly. Never use a shell for this. For normal input, click a visible field before typing. Do not interact with Wingman itself."
}

func (w *winSurface) PrepareInput(actions []computer.Action) ([]computer.Action, error) {
	w.launch = nil
	launch := false
	for _, a := range actions {
		has := func(key string) bool { return slices.Contains(a.Keys, key) }
		switch {
		case has("cmd"):
			return nil, errors.New("Windows key shortcuts are unavailable, use CTRL for app shortcuts")
		case a.Type != "keypress":
		case has("alt") && (has("tab") || has("escape")), has("ctrl") && has("alt") && has("delete"), has("ctrl") && has("shift") && has("escape"):
			return nil, errors.New("click a visible application window instead of using system shortcuts")
		case has("ctrl") && has("escape"):
			launch = true
		}
	}
	if !launch {
		return actions, nil
	}
	name, err := launchName(actions, "ctrl", "escape")
	if err != nil {
		return nil, err
	}
	if !w.Display {
		return nil, errors.New("opening an application requires sharing a display")
	}
	app, err := findApp(name)
	if err != nil {
		return nil, err
	}
	w.launch = app
	return []computer.Action{{Type: "open_app", Text: app.name}, {Type: "wait"}}, nil
}

func (w *winSurface) openApplication(ctx context.Context, name string) error {
	app := w.launch
	w.launch = nil
	if !w.Display || app == nil || app.name != name {
		return errors.New("no pending application launch")
	}
	if err := errors.Join(ctx.Err(), desktopAvailable()); err != nil {
		return err
	}
	return app.open()
}
