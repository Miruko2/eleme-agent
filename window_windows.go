package main

import (
	"os"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32                  = windows.NewLazySystemDLL("user32.dll")
	procGetWindowRect       = user32.NewProc("GetWindowRect")
	procSetWindowPos        = user32.NewProc("SetWindowPos")
	procShowWindow          = user32.NewProc("ShowWindow")
	procIsIconic            = user32.NewProc("IsIconic")
	procSetForegroundWindow = user32.NewProc("SetForegroundWindow")
	procGetForegroundWindow = user32.NewProc("GetForegroundWindow")
	procMonitorFromWindow   = user32.NewProc("MonitorFromWindow")
	procGetMonitorInfo      = user32.NewProc("GetMonitorInfoW")
	procGetDpiForWindow     = user32.NewProc("GetDpiForWindow")
	procGetAsyncKeyState    = user32.NewProc("GetAsyncKeyState")
	procGetWindow           = user32.NewProc("GetWindow")
	procGetWindowLong       = user32.NewProc("GetWindowLongPtrW")
	procSetWindowLong       = user32.NewProc("SetWindowLongPtrW")
)

const (
	swShowNoActivate = 4
	swRestore        = 9

	swpNoSize     = 0x0001
	swpNoMove     = 0x0002
	swpNoActivate = 0x0010

	gwOwner       = 4
	gwlStyle      = ^uintptr(15) // -16
	ordinaryStyle = 0x00CF0000   // WS_OVERLAPPEDWINDOW
	bareStyle     = 0x80000000   // WS_POPUP

	hwndTopmost   = ^uintptr(0) // -1
	hwndNoTopmost = ^uintptr(1) // -2

	monitorNearest = 2
	ownWindowClass = "wailsWindow"
	chromeClass    = "Chrome_WidgetWin_1"
)

func boxOf(r windows.Rect) box {
	return box{int(r.Left), int(r.Top), int(r.Right - r.Left), int(r.Bottom - r.Top)}
}

var (
	enumMu       sync.Mutex
	enumFound    []windows.HWND
	enumCallback = windows.NewCallback(func(hwnd windows.HWND, _ uintptr) uintptr {
		enumFound = append(enumFound, hwnd)
		return 1
	})
)

// processWindows returns the top-level windows of a process, frontmost first.
func processWindows(pid uint32, class string) []windows.HWND {
	enumMu.Lock()
	enumFound = nil
	_ = windows.EnumWindows(enumCallback, nil)
	all := enumFound
	enumMu.Unlock()

	var out []windows.HWND
	for _, hwnd := range all {
		var owner uint32
		if _, err := windows.GetWindowThreadProcessId(hwnd, &owner); err != nil || owner != pid {
			continue
		}
		name := make([]uint16, 64)
		if _, err := windows.GetClassName(hwnd, &name[0], int32(len(name))); err == nil && windows.UTF16ToString(name) == class {
			out = append(out, hwnd)
		}
	}
	return out
}

// ownFrame returns where the desktop window is, the usable part of its screen,
// and the scale of that screen. Everything is in physical pixels.
func ownFrame() (win, work box, scale float64, ok bool) {
	own := processWindows(uint32(os.Getpid()), ownWindowClass)
	if len(own) == 0 {
		return box{}, box{}, 0, false
	}
	hwnd := uintptr(own[0])
	var rect windows.Rect
	if ret, _, _ := procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&rect))); ret == 0 {
		return box{}, box{}, 0, false
	}
	info := struct {
		size          uint32
		monitor, work windows.Rect
		flags         uint32
	}{}
	info.size = uint32(unsafe.Sizeof(info))
	monitor, _, _ := procMonitorFromWindow.Call(hwnd, monitorNearest)
	if ret, _, _ := procGetMonitorInfo.Call(monitor, uintptr(unsafe.Pointer(&info))); ret == 0 {
		return box{}, box{}, 0, false
	}
	dpi, _, _ := procGetDpiForWindow.Call(hwnd)
	if dpi == 0 {
		dpi = 96
	}
	return boxOf(rect), boxOf(info.work), float64(dpi) / 96, true
}

// floatOwnWindow puts the island at its place above all other windows. It does
// so in one step, so nothing flickers, and leaves the keyboard where it is.
func floatOwnWindow(to box) {
	if own := processWindows(uint32(os.Getpid()), ownWindowClass); len(own) > 0 {
		procSetWindowPos.Call(uintptr(own[0]), hwndTopmost, uintptr(to.X), uintptr(to.Y), uintptr(to.W), uintptr(to.H), swpNoActivate)
	}
}

// ordinaryWindow makes the window an ordinary one or a bare one. The system would
// keep an ordinary window wider than the vertical island, and blow it up to half
// the screen when it is dragged to an edge.
func ordinaryWindow(on bool) {
	for _, own := range processWindows(uint32(os.Getpid()), ownWindowClass) {
		// Being visible is part of the style. If the window were shown between
		// reading and writing it, writing would hide it for good.
		for deadline := time.Now().Add(5 * time.Second); !windows.IsWindowVisible(own) && time.Now().Before(deadline); {
			time.Sleep(10 * time.Millisecond)
		}
		style, _, _ := procGetWindowLong.Call(uintptr(own), gwlStyle)
		next := style&^ordinaryStyle | bareStyle
		if on {
			next = style&^bareStyle | ordinaryStyle
		}
		if style != 0 && next != style {
			procSetWindowLong.Call(uintptr(own), gwlStyle, next)
		}
	}
}

// mouseHeld is true while a main mouse button is down, whichever hand it is for.
func mouseHeld() bool {
	for _, button := range []uintptr{1, 2} {
		if state, _, _ := procGetAsyncKeyState.Call(button); state&0x8000 != 0 {
			return true
		}
	}
	return false
}

// raiseBrowser puts the browser window in front of the others. Without focus,
// the user can go on typing where they are.
func raiseBrowser(pid uint32, focus bool) bool {
	for _, window := range processWindows(pid, chromeClass) {
		hwnd := uintptr(window)
		if owner, _, _ := procGetWindow.Call(hwnd, gwOwner); owner != 0 || !windows.IsWindowVisible(window) {
			continue // a bubble of the browser, or one of its hidden windows
		}
		if iconic, _, _ := procIsIconic.Call(hwnd); iconic != 0 {
			show := uintptr(swShowNoActivate)
			if focus {
				show = swRestore
			}
			before, _, _ := procGetForegroundWindow.Call()
			procShowWindow.Call(hwnd, show)
			// Chrome takes the keyboard when it is restored, asked to or not.
			for wait := 10; wait > 0 && !focus && before != 0; wait-- {
				time.Sleep(20 * time.Millisecond)
				if now, _, _ := procGetForegroundWindow.Call(); now != before {
					procSetForegroundWindow.Call(before)
					break
				}
			}
		}
		// Windows does not let a background program take the foreground. Being
		// topmost for a moment brings the window up all the same.
		for _, layer := range []uintptr{hwndTopmost, hwndNoTopmost} {
			procSetWindowPos.Call(hwnd, layer, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoActivate)
		}
		if focus {
			procSetForegroundWindow.Call(hwnd)
		}
		return true
	}
	return false
}

// waitForProcessExit blocks until pid exits (or timeout elapses) so a freshly
// relaunched binary acquires the single-instance lock only after the replaced
// process has finished shutting down.
func waitForProcessExit(pid int, timeout time.Duration) {
	if pid <= 0 {
		return
	}
	handle, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return
	}
	defer windows.CloseHandle(handle)
	ms := uint32(timeout / time.Millisecond)
	if ms == 0 {
		ms = 1
	}
	_, _ = windows.WaitForSingleObject(handle, ms)
	time.Sleep(150 * time.Millisecond)
}
