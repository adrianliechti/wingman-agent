package main

import (
	"errors"
	"fmt"
	"image"
	"runtime"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	shell32                         = windows.NewLazySystemDLL("shell32.dll")
	procSHCreateItemFromParsingName = shell32.NewProc("SHCreateItemFromParsingName")
)

// winApp is an entry of the Start menu, for desktop and store apps alike.
type winApp struct{ name, id string }

func (a *winApp) open() error {
	// The app may only come to the front if this process made the last input.
	if err := sendInput(mouseEvent(0, image.Point{}, 0)); err != nil {
		return err
	}
	verb, _ := windows.UTF16PtrFromString("open")
	path, err := windows.UTF16PtrFromString(`shell:AppsFolder\` + a.id)
	if err != nil {
		return err
	}
	if err := windows.ShellExecute(0, verb, path, nil, nil, windows.SW_SHOWNORMAL); err != nil {
		return fmt.Errorf("open %s: %w", a.name, err)
	}
	return nil
}

func findApp(name string) (*winApp, error) {
	apps, err := installedApps()
	if err != nil {
		return nil, err
	}
	var found *winApp
	for _, app := range apps {
		if !strings.EqualFold(app.name, strings.TrimSpace(name)) {
			continue
		}
		if found != nil && found.id != app.id {
			return nil, fmt.Errorf("several installed applications are named %q", name)
		}
		found = &app
	}
	if found == nil {
		return nil, fmt.Errorf("no installed application named %q", name)
	}
	return found, nil
}

type comObject struct{ methods *[16]uintptr }

func (o *comObject) call(method int, args ...uintptr) error {
	hr, _, _ := syscall.SyscallN(o.methods[method], append([]uintptr{uintptr(unsafe.Pointer(o))}, args...)...)
	if hr != 0 { // S_FALSE ends an enumeration
		return syscall.Errno(hr)
	}
	return nil
}

func (o *comObject) release() { _, _, _ = syscall.SyscallN(o.methods[2], uintptr(unsafe.Pointer(o))) }

func (o *comObject) displayName(kind uintptr) string {
	var text *uint16
	if o.call(5, kind, uintptr(unsafe.Pointer(&text))) != nil || text == nil {
		return ""
	}
	defer windows.CoTaskMemFree(unsafe.Pointer(text))
	return windows.UTF16PtrToString(text)
}

func installedApps() ([]winApp, error) {
	shellItem := windows.GUID{Data1: 0x43826d1e, Data2: 0xe718, Data3: 0x42ee, Data4: [8]byte{0xbc, 0x55, 0xa1, 0xe2, 0x61, 0xc3, 0x7b, 0xfe}}
	enumItems := windows.GUID{Data1: 0x94f60519, Data2: 0x2850, Data3: 0x4924, Data4: [8]byte{0xaa, 0x5a, 0xd1, 0x5e, 0x84, 0x86, 0x80, 0x39}}
	enumShellItems := windows.GUID{Data1: 0x70629033, Data2: 0xe363, Data3: 0x4a28, Data4: [8]byte{0xa5, 0x67, 0x0d, 0xb7, 0x80, 0x06, 0xe6, 0xd7}}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	// S_FALSE means that the thread is already initialized.
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err != nil && !errors.Is(err, syscall.Errno(1)) {
		return nil, fmt.Errorf("list installed applications: %w", err)
	}
	defer windows.CoUninitialize()
	path, err := windows.UTF16PtrFromString("shell:AppsFolder")
	if err != nil {
		return nil, err
	}
	var folder, list *comObject
	if hr, _, _ := procSHCreateItemFromParsingName.Call(uintptr(unsafe.Pointer(path)), 0, uintptr(unsafe.Pointer(&shellItem)), uintptr(unsafe.Pointer(&folder))); hr != 0 {
		return nil, fmt.Errorf("list installed applications: %w", syscall.Errno(hr))
	}
	defer folder.release()
	if err := folder.call(3, 0, uintptr(unsafe.Pointer(&enumItems)), uintptr(unsafe.Pointer(&enumShellItems)), uintptr(unsafe.Pointer(&list))); err != nil {
		return nil, fmt.Errorf("list installed applications: %w", err)
	}
	defer list.release()
	var apps []winApp
	for {
		var item *comObject
		if err := list.call(3, 1, uintptr(unsafe.Pointer(&item)), 0); err != nil || item == nil {
			return apps, nil
		}
		app := winApp{name: item.displayName(0), id: item.displayName(0x80018001)} // SIGDN_PARENTRELATIVEPARSING
		item.release()
		if app.name != "" && app.id != "" {
			apps = append(apps, app)
		}
	}
}
