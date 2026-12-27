package main

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/adrianliechti/wingman-agent/pkg/harness/tool/computer"
	"github.com/adrianliechti/wingman-agent/server"
	"golang.org/x/sys/windows"
)

// The child shows an edit field above a green area and reports the mouse
// events that arrive there.
func TestWindowsInputChild(t *testing.T) {
	if os.Getenv("WINGMAN_TEST_WINDOW") == "" {
		t.Skip("only runs as the child of TestWindowsComputerInput")
	}
	defer desktopThread()()
	proc := func(name string) *windows.LazyProc { return user32.NewProc(name) }
	defWindowProc := proc("DefWindowProcW")
	point := func(l uintptr) image.Point { return image.Pt(int(int16(l)), int(int16(l>>16))) }
	callback := windows.NewCallback(func(hwnd, msg, wparam, lparam uintptr) uintptr {
		names := map[uintptr]string{0x201: "down", 0x202: "up", 0x203: "double", 0x205: "right"}
		if name, ok := names[msg]; ok {
			p := point(lparam)
			fmt.Printf("event %s %d,%d shift=%v\n", name, p.X, p.Y, wparam&0x4 != 0)
		}
		if msg == 0x20A || msg == 0x20E {
			fmt.Printf("event wheel%x %d\n", msg, int16(wparam>>16))
		}
		r, _, _ := defWindowProc.Call(hwnd, msg, wparam, lparam)
		return r
	})
	brush, _, _ := gdi32.NewProc("CreateSolidBrush").Call(0x1EC80A) // RGB 10, 200, 30
	class := windows.StringToUTF16Ptr("WingmanInputTest")
	wc := struct {
		size, style             uint32
		proc                    uintptr
		classExtra, windowExtra int32
		instance, icon, cursor  uintptr
		background              uintptr
		menu, name              *uint16
		small                   uintptr
	}{style: 0x8, proc: callback, background: brush, name: class}
	wc.size = uint32(unsafe.Sizeof(wc))
	if r, _, err := proc("RegisterClassExW").Call(uintptr(unsafe.Pointer(&wc))); r == 0 {
		t.Fatal(err)
	}
	create := proc("CreateWindowExW")
	hwnd, _, err := create.Call(0, uintptr(unsafe.Pointer(class)), uintptr(unsafe.Pointer(windows.StringToUTF16Ptr("Input Test"))),
		0x10CF0000, 120, 120, 520, 420, 0, 0, 0, 0) // WS_OVERLAPPEDWINDOW | WS_VISIBLE
	if hwnd == 0 {
		t.Fatal(err)
	}
	edit, _, _ := create.Call(0, uintptr(unsafe.Pointer(windows.StringToUTF16Ptr("EDIT"))), 0, 0x50000004, 0, 0, 500, 100, hwnd, 0, 0, 0)
	var origin struct{ x, y int32 }
	_, _, _ = proc("ClientToScreen").Call(hwnd, uintptr(unsafe.Pointer(&origin)))
	fmt.Printf("window %d %d %d\n", hwnd, origin.x, origin.y)
	go func() {
		in := bufio.NewScanner(os.Stdin)
		for in.Scan() {
			var text [512]uint16
			_, _, _ = proc("SendMessageW").Call(edit, 0xD, uintptr(len(text)), uintptr(unsafe.Pointer(&text[0])))
			fmt.Printf("text %q\n", windows.UTF16ToString(text[:]))
		}
		os.Exit(0)
	}()
	var msg [8]uint64
	for {
		if r, _, _ := proc("GetMessageW").Call(uintptr(unsafe.Pointer(&msg[0])), 0, 0, 0); int32(r) <= 0 {
			return
		}
		_, _, _ = proc("TranslateMessage").Call(uintptr(unsafe.Pointer(&msg[0])))
		_, _, _ = proc("DispatchMessageW").Call(uintptr(unsafe.Pointer(&msg[0])))
	}
}

// Opt in from an unlocked desktop. The test moves the pointer.
func TestWindowsComputerInput(t *testing.T) {
	if os.Getenv("WINGMAN_TEST_WINDOWS_INPUT") != "1" {
		t.Skip("set WINGMAN_TEST_WINDOWS_INPUT=1 to exercise native input")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	self, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	// Windows of this executable count as Wingman's own.
	exe := filepath.Join(t.TempDir(), "InputTest.exe")
	if err := os.WriteFile(exe, self, 0755); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"window", "display"} {
		t.Run(kind, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			child := exec.CommandContext(ctx, exe, "-test.run=^TestWindowsInputChild$")
			child.Env = append(os.Environ(), "WINGMAN_TEST_WINDOW=1")
			in, err := child.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			out, err := child.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := child.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() { cancel(); _ = child.Wait() }()
			lines := make(chan string, 1000)
			go func() {
				defer close(lines)
				for scan := bufio.NewScanner(out); scan.Scan(); {
					lines <- scan.Text()
				}
			}()
			next := func(prefix string) string {
				t.Helper()
				for {
					select {
					case line, ok := <-lines:
						if !ok {
							t.Fatalf("the child ended before %q", prefix)
						}
						if strings.HasPrefix(line, prefix) {
							return line
						}
					case <-time.After(3 * time.Second):
						t.Fatalf("no %q from the child", prefix)
					}
				}
			}
			var id uint64
			var client image.Point
			if _, err := fmt.Sscanf(next("window"), "window %d %d %d", &id, &client.X, &client.Y); err != nil {
				t.Fatal(err)
			}
			time.Sleep(500 * time.Millisecond)
			sources, err := computerSources(ctx, false)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.ContainsFunc(sources, func(s server.DesktopSource) bool {
				_, err := jpeg.Decode(bytes.NewReader(s.Image))
				return err == nil && s.Kind == "window" && s.Title == "Input Test" && s.Detail != ""
			}) {
				t.Fatalf("the picker misses the window or its preview: %+v", sources)
			}
			targets, err := winTargets()
			if err != nil {
				t.Fatal(err)
			}
			at := slices.IndexFunc(targets, func(item desktopTarget) bool {
				if kind == "display" {
					return item.Display && client.In(item.Bounds)
				}
				return item.ID == id
			})
			if at < 0 || targets[at].Blocked {
				t.Fatalf("target is not available: %+v", targets)
			}
			surface := &winSurface{desktopTarget: targets[at]}
			if kind == "display" {
				if err := bringForward(ctx, windows.HWND(id)); err != nil {
					t.Fatal(err)
				}
			}
			view, err := surface.View()
			if err != nil {
				t.Fatal(err)
			}
			local := func(x, y int) image.Point { return client.Add(image.Pt(x, y)).Sub(view.Origin) }
			run := func(actions ...computer.Action) {
				t.Helper()
				shot, err := surface.Screenshot(ctx)
				if err != nil {
					t.Fatal(err)
				}
				img, err := png.Decode(bytes.NewReader(shot))
				if err != nil {
					t.Fatal(err)
				}
				p := local(250, 300)
				if got := color.NRGBAModel.Convert(img.At(p.X, p.Y)); img.Bounds().Size() != view.Size || got != (color.NRGBA{10, 200, 30, 255}) {
					t.Fatalf("screenshot %v has %v at %v", img.Bounds(), got, p)
				}
				if target, err := surface.InputTarget(view, actions); err != nil || !strings.Contains(target, "Input Test") {
					t.Fatalf("recipient %q: %v", target, err)
				}
				for _, a := range actions {
					if err := surface.Input(ctx, view, a); err != nil {
						t.Fatalf("%s: %v", a.Type, err)
					}
				}
			}
			text := func(want string) {
				t.Helper()
				time.Sleep(200 * time.Millisecond)
				_, _ = io.WriteString(in, "\n")
				if got := next("text"); got != fmt.Sprintf("text %q", want) {
					t.Fatalf("got %s, want %q", got, want)
				}
			}
			run(computer.Action{Type: "click", Button: "left", Point: local(40, 50)}, computer.Action{Type: "type", Text: "Grüezi 👋\nZwei!"})
			text("Grüezi 👋\r\nZwei!")
			run(computer.Action{Type: "keypress", Keys: []string{"backspace"}}, computer.Action{Type: "keypress", Keys: []string{"shift", "home"}}, computer.Action{Type: "type", Text: "Drei"})
			text("Grüezi 👋\r\nDrei")

			run(computer.Action{Type: "click", Button: "right", Point: local(200, 200)})
			next("event right 200,200")
			run(computer.Action{Type: "double_click", Point: local(201, 203)})
			next("event double 201,203")
			run(computer.Action{Type: "scroll", Point: local(200, 200), Scroll: image.Pt(0, 300)})
			next("event wheel20a -360")
			run(computer.Action{Type: "scroll", Point: local(200, 200), Scroll: image.Pt(-100, 0)})
			next("event wheel20e -120")
			run(computer.Action{Type: "drag", Keys: []string{"shift"}, Point: local(100, 150), Path: []image.Point{local(100, 150), local(300, 250)}})
			next("event down 100,150 shift=true")
			next("event up 300,250 shift=true")
			if err := modifiersReleased(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestWindowsBlocksItsOwnWindows(t *testing.T) {
	own, err := processOf(uint32(os.Getpid()))
	if err != nil || !own.own || own.elevated || own.app == "" {
		t.Fatalf("%+v: %v", own, err)
	}
	if system, err := processOf(4); err == nil || !system.elevated {
		t.Fatalf("an unknown process is not blocked: %+v", system)
	}
	window := desktopTarget{ID: 1, Label: "Wingman Agent", Own: true, Blocked: true, Bounds: image.Rect(0, 0, 800, 600)}
	if items := shareable([]desktopTarget{window}); len(items) != 0 {
		t.Fatalf("offered %+v", items)
	}
}

func TestWindowsLaunchAndShortcuts(t *testing.T) {
	key := func(keys ...string) computer.Action { return computer.Action{Type: "keypress", Keys: keys} }
	typing := computer.Action{Type: "type", Text: "No such application 42"}
	display := &winSurface{desktopTarget: desktopTarget{Display: true}}
	for _, batch := range [][]computer.Action{
		{key("cmd", "r")}, {key("alt", "tab")}, {key("alt", "escape")}, {key("ctrl", "alt", "delete")}, {key("ctrl", "shift", "escape")},
		{key("ctrl", "escape")}, {key("ctrl", "escape"), typing}, {key("ctrl", "escape"), typing, key("enter"), typing},
		{key("ctrl", "escape"), {Type: "type", Text: `C:\Windows\System32\cmd.exe`}, key("enter")},
		{key("ctrl", "escape"), typing, key("enter")},
	} {
		if _, err := display.PrepareInput(batch); err == nil {
			t.Fatalf("accepted %+v", batch)
		}
	}
	if actions, err := display.PrepareInput([]computer.Action{key("ctrl", "a"), key("escape")}); err != nil || len(actions) != 2 {
		t.Fatalf("%+v: %v", actions, err)
	}
	apps, err := installedApps()
	if err != nil || len(apps) == 0 {
		t.Fatalf("installed apps: %v %v", apps, err)
	}
	if err := display.openApplication(t.Context(), apps[0].name); err == nil {
		t.Fatal("opened an app without a pending launch")
	}
}
