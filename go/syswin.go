//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"unsafe"
)

var (
	modkernel32 = syscall.NewLazyDLL("kernel32.dll")
	modshell32  = syscall.NewLazyDLL("shell32.dll")
	modadvapi32 = syscall.NewLazyDLL("advapi32.dll")

	procGetDiskFreeSpaceExW      = modkernel32.NewProc("GetDiskFreeSpaceExW")
	procSetFileAttributesW       = modkernel32.NewProc("SetFileAttributesW")
	procOpenProcess              = modkernel32.NewProc("OpenProcess")
	procCloseHandle              = modkernel32.NewProc("CloseHandle")
	procSHEmptyRecycleBinW       = modshell32.NewProc("SHEmptyRecycleBinW")
	procShellExecuteW            = modshell32.NewProc("ShellExecuteW")
	procAllocateAndInitializeSid = modadvapi32.NewProc("AllocateAndInitializeSid")
	procCheckTokenMembership     = modadvapi32.NewProc("CheckTokenMembership")
	procFreeSid                  = modadvapi32.NewProc("FreeSid")
)

const (
	fileAttrNormal          = 0x80
	sherbNoConfirmation     = 0x00000001
	sherbNoProgressUI       = 0x00000002
	sherbNoSound            = 0x00000004
	swShowNormal            = 1
	processQueryLimitedInfo = 0x1000
)

// isAdmin 通过 CheckTokenMembership 判断当前进程是否在管理员组令牌中运行
func isAdmin() bool {
	var authority = [6]byte{0, 0, 0, 0, 0, 5} // SECURITY_NT_AUTHORITY
	var pSid unsafe.Pointer
	ret, _, _ := procAllocateAndInitializeSid.Call(
		uintptr(unsafe.Pointer(&authority)),
		2, 32, 544,
		0, 0, 0, 0, 0, 0,
		uintptr(unsafe.Pointer(&pSid)),
	)
	if ret == 0 {
		return false
	}
	defer procFreeSid.Call(uintptr(pSid))
	var isMember int32
	ret, _, _ = procCheckTokenMembership.Call(0, uintptr(pSid), uintptr(unsafe.Pointer(&isMember)))
	if ret == 0 {
		return false
	}
	return isMember != 0
}

// diskInfo 返回指定盘的容量与可用空间
func diskInfo(root string) (total uint64, free uint64, err error) {
	p, e := syscall.UTF16PtrFromString(root)
	if e != nil {
		return 0, 0, e
	}
	var freeToCaller, totalBytes, totalFree uint64
	ret, _, lastErr := procGetDiskFreeSpaceExW.Call(
		uintptr(unsafe.Pointer(p)),
		uintptr(unsafe.Pointer(&freeToCaller)),
		uintptr(unsafe.Pointer(&totalBytes)),
		uintptr(unsafe.Pointer(&totalFree)),
	)
	if ret == 0 {
		return 0, 0, lastErr
	}
	return totalBytes, freeToCaller, nil
}

// clearReadOnly 去掉文件的只读属性，便于删除
func clearReadOnly(path string) {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return
	}
	procSetFileAttributesW.Call(uintptr(unsafe.Pointer(p)), fileAttrNormal)
}

// emptyRecycleBin 静默清空回收站
func emptyRecycleBin() error {
	ret, _, lastErr := procSHEmptyRecycleBinW.Call(0, 0,
		sherbNoConfirmation|sherbNoProgressUI|sherbNoSound)
	if ret != 0 {
		if lastErr == syscall.Errno(0) {
			return errors.New("清空回收站失败")
		}
		return lastErr
	}
	return nil
}

func shellExec(verb, target string) error {
	v, err := syscall.UTF16PtrFromString(verb)
	if err != nil {
		return err
	}
	t, err := syscall.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	ret, _, _ := procShellExecuteW.Call(0,
		uintptr(unsafe.Pointer(v)),
		uintptr(unsafe.Pointer(t)),
		0, 0, swShowNormal)
	if ret <= 32 {
		return fmt.Errorf("ShellExecute 失败，代码 %d", ret)
	}
	return nil
}

// revealPath 用资源管理器打开路径：目录直接进入，文件则打开所在目录并选中它。
// 不走 ShellExecute 的 "open" 动词，避免系统把路径当 URL 交给浏览器。
func revealPath(p string) error {
	info, err := os.Lstat(p)
	if err != nil {
		return err
	}
	args := []string{p}
	if !info.IsDir() {
		args = []string{"/select," + p}
	}
	cmd := exec.Command("explorer.exe", args...)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

// relaunchElevated 以管理员身份重新启动自身
func relaunchElevated(exe string, extraArgs []string) bool {
	args := strings.Join(extraArgs, " ")
	verb, _ := syscall.UTF16PtrFromString("runas")
	file, _ := syscall.UTF16PtrFromString(exe)
	params, _ := syscall.UTF16PtrFromString(args)
	dir, _ := syscall.UTF16PtrFromString(dirOf(exe))
	ret, _, _ := procShellExecuteW.Call(0,
		uintptr(unsafe.Pointer(verb)),
		uintptr(unsafe.Pointer(file)),
		uintptr(unsafe.Pointer(params)),
		uintptr(unsafe.Pointer(dir)),
		swShowNormal)
	return ret > 32
}

func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, _, _ := procOpenProcess.Call(processQueryLimitedInfo, 0, uintptr(pid))
	if h == 0 {
		return false
	}
	procCloseHandle.Call(h)
	return true
}
