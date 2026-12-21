//go:build darwin && cgo

package main

import (
	"bufio"
	"context"
	"fmt"
	"image"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/harness/tool/computer"
)

// Opt in from a graphical session with permission to control the test app.
// Never send input to a window outside the child process or prompt for access.
func TestMacComputerInput(t *testing.T) {
	if os.Getenv("WINGMAN_TEST_MAC_INPUT") != "1" {
		t.Skip("set WINGMAN_TEST_MAC_INPUT=1 to exercise an AppKit text field")
	}
	bundle := filepath.Join(t.TempDir(), "InputTest.app")
	exe := filepath.Join(bundle, "Contents", "MacOS", "InputTest")
	if err := os.MkdirAll(filepath.Dir(exe), 0755); err != nil {
		t.Fatal(err)
	}
	plist := `<plist version="1.0"><dict>
	<key>CFBundleExecutable</key><string>InputTest</string>
	<key>CFBundleIdentifier</key><string>com.adrianliechti.wingman-input-test</string>
	<key>CFBundlePackageType</key><string>APPL</string>
	</dict></plist>`
	if err := os.WriteFile(filepath.Join(bundle, "Contents", "Info.plist"), []byte(plist), 0644); err != nil {
		t.Fatal(err)
	}
	for _, cmd := range []*exec.Cmd{
		exec.Command("clang", "-fobjc-arc", "-framework", "Cocoa", "testdata/input.m", "-o", exe),
		exec.Command("codesign", "--force", "--sign", "-", bundle),
	} {
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v %s", cmd, err, out)
		}
	}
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
	var target macTarget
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
	surface := macSurface{macTarget: target, activate: true}
	if access := surface.ControlAccess(false); !access.Control {
		t.Fatalf("input unavailable to the test app: %+v", access)
	}
	if err := testPointer(); err != nil {
		t.Fatal(err)
	}
	view, err := surface.View()
	if err != nil {
		t.Fatal(err)
	}
	actions := []computer.Action{
		{Type: "click", Point: image.Pt(110, view.Size.Y-100), Button: "left"},
		{Type: "type", Text: "Grüezi 👋X"},
		{Type: "keypress", Keys: []string{"backspace"}},
		{Type: "type", Text: "!"},
	}
	for _, a := range actions {
		if err := surface.Input(ctx, view, a); err != nil {
			t.Fatalf("%s: %v", a.Type, err)
		}
	}
	if err := child.Wait(); err != nil {
		t.Fatal(err)
	}
}
