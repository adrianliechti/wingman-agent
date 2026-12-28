//go:build darwin && cgo

package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"image"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/harness/tool/computer"
	"github.com/adrianliechti/wingman-agent/server"
)

func buildMacTest(t *testing.T, name string, sources ...string) string {
	t.Helper()
	bundle := filepath.Join(t.TempDir(), name+"Test.app")
	exe := filepath.Join(bundle, "Contents", "MacOS", name+"Test")
	if err := os.MkdirAll(filepath.Dir(exe), 0755); err != nil {
		t.Fatal(err)
	}
	plist := fmt.Sprintf(`<plist version="1.0"><dict>
	<key>CFBundleExecutable</key><string>%sTest</string>
	<key>CFBundleIdentifier</key><string>com.adrianliechti.wingman-%s-test</string>
	<key>CFBundlePackageType</key><string>APPL</string>
	</dict></plist>`, name, strings.ToLower(name))
	if err := os.WriteFile(filepath.Join(bundle, "Contents", "Info.plist"), []byte(plist), 0644); err != nil {
		t.Fatal(err)
	}
	args := append([]string{"-fobjc-arc", "-framework", "Cocoa", "-o", exe}, sources...)
	for _, cmd := range []*exec.Cmd{
		exec.Command("clang", args...),
		exec.Command("codesign", "--force", "--sign", "-", bundle),
	} {
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v %s", cmd, err, out)
		}
	}
	return exe
}

// Use a disposable bundle so Launch Services can never reopen the installed app.
func TestMacHostReopen(t *testing.T) {
	if os.Getenv("WINGMAN_TEST_MAC_REOPEN") != "1" {
		t.Skip("set WINGMAN_TEST_MAC_REOPEN=1 in a graphical session to test Dock reopening")
	}
	exe := buildMacTest(t, fmt.Sprintf("Reopen%d", os.Getpid()), "testdata/reopen.m", "host_darwin.m")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if out, err := exec.CommandContext(ctx, exe, hostCommand).CombinedOutput(); err != nil {
		t.Fatalf("reopening the host did not launch a window process: %v %s", err, out)
	}
}

// Opt in from a graphical session with permission to control the test app.
// Never send input to a window outside the child process or prompt for access.
func TestMacComputerInput(t *testing.T) {
	if os.Getenv("WINGMAN_TEST_MAC_INPUT") != "1" {
		t.Skip("set WINGMAN_TEST_MAC_INPUT=1 to exercise an AppKit text field")
	}
	exe := buildMacTest(t, "Input", "testdata/input.m")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	child := exec.CommandContext(ctx, exe)
	child.Stderr = os.Stderr
	out, err := child.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if child.ProcessState == nil {
			cancel()
			_ = child.Wait()
		}
	}()
	var window int
	if _, err := fmt.Fscanln(bufio.NewReader(out), &window); err != nil {
		t.Fatal(err)
	}
	// Wait for WindowServer to register both windows in stacking order.
	var target desktopTarget
	for target.ID == 0 {
		targets, err := macTargets()
		if err != nil {
			t.Fatal(err)
		}
		other := false
		for _, item := range targets {
			if int(item.PID) != child.Process.Pid || item.Blocked {
				continue
			}
			if int(item.ID) != window {
				other = true
			} else if other {
				target = item
				break
			}
		}
		if target.ID == 0 {
			select {
			case <-ctx.Done():
				t.Fatal("test windows unavailable")
			case <-time.After(25 * time.Millisecond):
			}
		}
	}
	var denied *server.ScreenAccessError
	if sources, err := computerSources(ctx, false); errors.As(err, &denied) {
		t.Log("window previews not checked:", err)
	} else if err != nil {
		t.Fatal(err)
	} else if !slices.ContainsFunc(sources, func(s server.DesktopSource) bool {
		return s.Kind == "window" && (s.Title == target.App || s.Detail == target.App) && len(s.Image) > 0
	}) {
		t.Fatal("the picker does not show the test window")
	}
	surface := macSurface{desktopTarget: target, activate: true}
	if access := surface.ControlAccess(false); !access.Control {
		t.Fatalf("input unavailable to the test app: %+v", access)
	}
	view, err := surface.View()
	if err != nil {
		t.Fatal(err)
	}
	actions := []computer.Action{
		{Type: "click", Point: image.Pt(110, view.Size.Y-100), Button: "left"},
		{Type: "scroll", Point: image.Pt(200, view.Size.Y-30), Scroll: image.Pt(0, 100)},
		{Type: "type", Text: "Grüezi 👋X"},
		{Type: "keypress", Keys: []string{"backspace"}},
		{Type: "type", Text: "!"},
	}
	var list desktopTarget
	for i, a := range actions {
		if err := surface.Input(ctx, view, a); err != nil {
			t.Fatalf("%s: %v", a.Type, err)
		}
		for i == 0 && list.ID == 0 {
			targets, err := macTargets()
			if err != nil {
				t.Fatal(err)
			}
			if at := slices.IndexFunc(targets, func(item desktopTarget) bool {
				return item.PID == target.PID && item.Bounds.Size() == image.Pt(120, 70)
			}); at >= 0 {
				list = targets[at]
				keys, err := displayRecipient(targets, view, computer.Action{Type: "type", Text: "a"})
				if err != nil || keys.ID != target.ID {
					t.Fatalf("keys go to %+v: %v", keys, err)
				}
			} else if ctx.Err() != nil {
				t.Fatal("the list did not open")
			}
		}
	}
	surface = macSurface{desktopTarget: list, activate: true}
	if view, err = surface.View(); err != nil {
		t.Fatal(err)
	}
	if err := surface.Input(ctx, view, computer.Action{Type: "click", Point: image.Pt(60, 35), Button: "left"}); err != nil {
		t.Fatal("click in the list:", err)
	}
	if err := child.Wait(); err != nil {
		t.Fatal(err)
	}
}

// Another process draws Open and Save dialogs. Input sent to the app that
// shows one is lost without an error.
func TestMacComputerInputFileDialog(t *testing.T) {
	if os.Getenv("WINGMAN_TEST_MAC_INPUT") != "1" {
		t.Skip("set WINGMAN_TEST_MAC_INPUT=1 to exercise Open and Save dialogs")
	}
	exe := buildMacTest(t, "Input", "testdata/dialog.m")
	folder := t.TempDir()
	for i := range 80 {
		if err := os.WriteFile(filepath.Join(folder, fmt.Sprintf("file-%02d.txt", i)), nil, 0644); err != nil {
			t.Fatal(err)
		}
	}
	shortcut := computer.Action{Type: "keypress", Keys: []string{"cmd", "n"}}
	for _, mode := range []string{"open", "save"} {
		t.Run(mode, func(t *testing.T) {
			want := map[string]string{"open": "file-79.txt", "save": "Grüezi"}[mode]
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			child := exec.CommandContext(ctx, exe, mode, folder, want)
			child.Stderr = os.Stderr
			out, err := child.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := child.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() {
				if child.ProcessState == nil {
					cancel()
					_ = child.Wait()
				}
			}()
			var window int
			if _, err := fmt.Fscanln(bufio.NewReader(out), &window); err != nil {
				t.Fatal(err)
			}
			targets, err := macTargets()
			if err != nil {
				t.Fatal(err)
			}
			at := slices.IndexFunc(targets, func(item desktopTarget) bool { return int(item.ID) == window })
			if at < 0 {
				t.Fatal("dialog is not on screen")
			}
			surface := macSurface{desktopTarget: targets[at], activate: true}
			if access := surface.ControlAccess(false); !access.Control {
				t.Fatalf("input unavailable to the test app: %+v", access)
			}
			view, err := surface.View()
			if err != nil {
				t.Fatal(err)
			}
			find := func(role, name string) image.Point {
				t.Helper()
				for ctx.Err() == nil {
					answer, err := exec.CommandContext(ctx, exe, "find", fmt.Sprint(child.Process.Pid), role, name).Output()
					var p image.Point
					if err == nil {
						_, err = fmt.Sscan(string(answer), &p.X, &p.Y)
					}
					if err != nil {
						t.Fatal(err)
					}
					if p = p.Sub(view.Origin); p.In(image.Rectangle{Max: view.Size}) {
						return p
					}
					time.Sleep(200 * time.Millisecond) // the list loads on its own time
				}
				t.Fatalf("%s is not visible in the dialog", name)
				return image.Point{}
			}
			input := func(a computer.Action) {
				t.Helper()
				if err := surface.Input(ctx, view, a); err != nil {
					t.Fatalf("%s: %v", a.Type, err)
				}
				time.Sleep(400 * time.Millisecond)
			}
			input(shortcut)
			if mode == "save" {
				input(computer.Action{Type: "type", Text: want})
				input(computer.Action{Type: "keypress", Keys: []string{"enter"}})
			} else {
				// The column with the files starts past the right edge.
				input(computer.Action{Type: "scroll", Point: view.Size.Mul(2).Div(3), Scroll: image.Pt(3000, 0)})
				input(computer.Action{Type: "scroll", Point: find("AXTextField", "file-02.txt"), Scroll: image.Pt(0, 9000)})
				input(computer.Action{Type: "click", Button: "left", Point: find("AXTextField", want)})
				input(computer.Action{Type: "click", Button: "left", Point: find("AXButton", "Open")})
			}
			if err := child.Wait(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
