//go:build darwin && cgo

package main

/*
#include <stdlib.h>
char *wmApplicationPath(const char *name);
char *wmOpenApplication(const char *path);
*/
import "C"

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"unicode"
	"unsafe"

	"github.com/adrianliechti/wingman-agent/pkg/harness/tool/computer"
)

type macLaunch struct {
	path string
	info os.FileInfo
}

func (w *macSurface) ComputerInstructions() string {
	if !w.Display {
		return "This is one macOS window. System shortcuts and launching other applications are unavailable."
	}
	return "This is a macOS display. To open an installed app, send CMD+SPACE, type its exact app name, and press ENTER in a single batch. Wingman opens it directly. Never use a shell for this. For normal input, click a visible field before typing. Do not interact with Wingman itself."
}

// Spotlight is a system shortcut. Posting it to a process can type the
// search and Enter into an unrelated document or shell. Only translate a
// complete app launch, never arbitrary searches, paths, URLs or arguments.
func spotlightName(actions []computer.Action) (string, error) {
	var input []computer.Action
	spotlight := false
	for _, a := range actions {
		if a.Type == "screenshot" || a.Type == "wait" {
			continue
		}
		if a.Type == "keypress" && slices.Contains(a.Keys, "cmd") {
			switch a.Keys[len(a.Keys)-1] {
			case "space":
				spotlight = true
			case "tab":
				return "", errors.New("click a visible application window instead of using the system app switcher")
			}
		}
		input = append(input, a)
	}
	if !spotlight {
		return "", nil
	}
	if len(input) != 3 || !slices.Equal(input[0].Keys, []string{"cmd", "space"}) ||
		input[1].Type != "type" || !slices.Equal(input[2].Keys, []string{"enter"}) {
		return "", errors.New("to open an app, take a fresh screenshot, then send only CMD+SPACE, type the exact app name and press ENTER in one batch")
	}
	name := input[1].Text
	if len(name) > 255 || strings.TrimSpace(name) == "" || strings.ContainsAny(name, "/:\\") || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return "", errors.New("expected the name of an installed application")
	}
	return name, nil
}

func (w *macSurface) PrepareInput(actions []computer.Action) ([]computer.Action, error) {
	w.launch = nil
	name, err := spotlightName(actions)
	if err != nil || name == "" {
		return actions, err
	}
	if !w.Display {
		return nil, errors.New("opening an application requires sharing a display")
	}
	query := C.CString(name)
	defer C.free(unsafe.Pointer(query))
	path := C.wmApplicationPath(query)
	if path == nil {
		return nil, fmt.Errorf("no unique installed application named %q", name)
	}
	defer C.free(unsafe.Pointer(path))
	app := &macLaunch{path: C.GoString(path)}
	app.info, err = os.Lstat(app.path)
	if err != nil || !app.info.IsDir() {
		return nil, errors.New("selected application is unavailable")
	}
	w.launch = app
	return []computer.Action{{Type: "open_app", Text: app.path}, {Type: "wait"}}, nil
}

func (w *macSurface) openApplication(ctx context.Context, path string) error {
	app := w.launch
	w.launch = nil
	if !w.Display || app == nil || app.path != path {
		return errors.New("no pending application launch")
	}
	info, err := os.Lstat(path)
	if err != nil || !os.SameFile(info, app.info) {
		return errors.New("selected application changed")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	target := C.CString(path)
	defer C.free(unsafe.Pointer(target))
	if failure := C.wmOpenApplication(target); failure != nil {
		defer C.free(unsafe.Pointer(failure))
		return errors.New(C.GoString(failure))
	}
	return nil
}
