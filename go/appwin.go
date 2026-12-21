//go:build windows

package main

import (
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

// appTitle 与页面 <title> 一致，用来找回自己那个窗口
const appTitle = "C盘清理大师"

const (
	swRestore = 9
	wmClose   = 0x0010
)

var (
	modUser32               = syscall.NewLazyDLL("user32.dll")
	procEnumWindows         = modUser32.NewProc("EnumWindows")
	procGetWindowTextW      = modUser32.NewProc("GetWindowTextW")
	procGetClassNameW       = modUser32.NewProc("GetClassNameW")
	procIsWindowVisible     = modUser32.NewProc("IsWindowVisible")
	procShowWindow          = modUser32.NewProc("ShowWindow")
	procSetForegroundWindow = modUser32.NewProc("SetForegroundWindow")
	procPostMessageW        = modUser32.NewProc("PostMessageW")
)

var appWnd uintptr

// enumProc 找标题含「C盘清理大师」的浏览器窗口（类名必须是 Chromium 的窗口类）
var enumProc = syscall.NewCallback(func(hwnd, lparam uintptr) uintptr {
	if v, _, _ := procIsWindowVisible.Call(hwnd); v == 0 {
		return 1
	}
	var cls [128]uint16
	n, _, _ := procGetClassNameW.Call(hwnd, uintptr(unsafe.Pointer(&cls[0])), uintptr(len(cls)))
	if n == 0 || !strings.HasPrefix(syscall.UTF16ToString(cls[:n]), "Chrome_WidgetWin") {
		return 1
	}
	var buf [512]uint16
	m, _, _ := procGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if m == 0 || !strings.Contains(syscall.UTF16ToString(buf[:m]), appTitle) {
		return 1
	}
	appWnd = hwnd
	return 0
})

func findAppWindow() uintptr {
	appWnd = 0
	procEnumWindows.Call(enumProc, 0)
	return appWnd
}

// focusAppWindow 已存在窗口时直接把它提到前台
func focusAppWindow() bool {
	h := findAppWindow()
	if h == 0 {
		return false
	}
	procShowWindow.Call(h, swRestore)
	procSetForegroundWindow.Call(h)
	return true
}

// closeAppWindow 给窗口发 WM_CLOSE，让浏览器窗口随程序一起关掉
func closeAppWindow() {
	h := findAppWindow()
	if h == 0 {
		return
	}
	procPostMessageW.Call(h, wmClose, 0, 0)
}

// findChromium 找一个 Chromium 内核浏览器（Edge 优先，Win10/11 自带）
func findChromium() string {
	var cands []string
	for _, base := range []string{
		os.Getenv("ProgramFiles(x86)"),
		os.Getenv("ProgramFiles"),
		os.Getenv("LOCALAPPDATA"),
	} {
		if base == "" {
			continue
		}
		cands = append(cands,
			filepath.Join(base, `Microsoft\Edge\Application\msedge.exe`),
			filepath.Join(base, `Google\Chrome\Application\chrome.exe`),
		)
	}
	for _, p := range cands {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return ""
}

// openAppWindow 用 Edge/Chrome 的 --app 模式开一个无地址栏独立窗口，
// 独立 user-data-dir 保证不掺进用户自己的浏览器会话
func openAppWindow(url string) bool {
	exe := findChromium()
	if exe == "" {
		return false
	}
	if focusAppWindow() {
		return true
	}
	profile := filepath.Join(appDataDir(), "uiprofile")
	if err := os.MkdirAll(profile, 0o755); err != nil {
		return false
	}
	args := []string{
		"--app=" + url,
		"--user-data-dir=" + profile,
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-background-mode",
		"--disable-features=Translate,msEdgeSidebarV2",
		"--window-size=1280,900",
	}
	cmd := exec.Command(exe, args...)
	if err := cmd.Start(); err != nil {
		log.Printf("启动应用窗口失败: %v", err)
		return false
	}
	go func() { _ = cmd.Wait() }()
	return true
}
