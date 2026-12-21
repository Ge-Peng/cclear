//go:build windows

package main

import (
	"encoding/binary"
	"strings"
	"syscall"
	"unsafe"
)

const (
	regKeyRead  = 0x20019
	regSZ       = 1
	regExpandSZ = 2
	regDWORD    = 4

	hkeyClassesRoot  = syscall.Handle(0x80000000)
	hkeyCurrentUser  = syscall.Handle(0x80000001)
	hkeyLocalMachine = syscall.Handle(0x80000002)
)

const (
	regHiveHKLM = "HKLM"
	regHiveHKCU = "HKCU"
)

func hiveHandle(name string) (syscall.Handle, bool) {
	switch name {
	case regHiveHKLM:
		return hkeyLocalMachine, true
	case regHiveHKCU:
		return hkeyCurrentUser, true
	}
	return 0, false
}

func regOpen(parent syscall.Handle, path string, access uint32) (syscall.Handle, bool) {
	if path == "" {
		return 0, false
	}
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return 0, false
	}
	var h syscall.Handle
	if err := syscall.RegOpenKeyEx(parent, p, 0, access, &h); err != nil {
		return 0, false
	}
	return h, true
}

func regClose(h syscall.Handle) {
	if h != 0 {
		_ = syscall.RegCloseKey(h)
	}
}

// regSubKeys 返回直接子键名
func regSubKeys(h syscall.Handle) []string {
	var out []string
	for i := uint32(0); ; i++ {
		buf := make([]uint16, 512)
		n := uint32(len(buf))
		err := syscall.RegEnumKeyEx(h, i, &buf[0], &n, nil, nil, nil, nil)
		if err != nil {
			break
		}
		out = append(out, syscall.UTF16ToString(buf[:n]))
	}
	return out
}

var (
	advapi32          = syscall.NewLazyDLL("advapi32.dll")
	procRegEnumValueW = advapi32.NewProc("RegEnumValueW")
)

// regValueNames 返回键下所有值名（默认值返回空串）
func regValueNames(h syscall.Handle) []string {
	var out []string
	for i := uint32(0); ; i++ {
		buf := make([]uint16, 1024)
		n := uint32(len(buf))
		var typ, cb uint32
		r, _, _ := procRegEnumValueW.Call(
			uintptr(h), uintptr(i),
			uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&n)),
			0, uintptr(unsafe.Pointer(&typ)), 0, uintptr(unsafe.Pointer(&cb)),
		)
		if r != 0 {
			break
		}
		out = append(out, syscall.UTF16ToString(buf[:n]))
	}
	return out
}

func regReadString(h syscall.Handle, name string) (string, bool) {
	var p *uint16
	if name != "" {
		p, _ = syscall.UTF16PtrFromString(name)
	}
	var typ uint32
	buf := make([]byte, 1<<16)
	size := uint32(len(buf))
	if err := syscall.RegQueryValueEx(h, p, nil, &typ, &buf[0], &size); err != nil {
		return "", false
	}
	if typ != regSZ && typ != regExpandSZ {
		return "", false
	}
	if size < 2 {
		return "", true
	}
	chars := size / 2
	if chars > 32768 {
		chars = 32768
	}
	s := syscall.UTF16ToString((*[1 << 15]uint16)(unsafe.Pointer(&buf[0]))[:chars])
	s = strings.TrimRight(s, "\x00")
	if typ == regExpandSZ {
		s = envExpand(s)
	}
	return s, true
}

func regReadDWORD(h syscall.Handle, name string) (uint32, bool) {
	p, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return 0, false
	}
	var typ uint32
	var buf [4]byte
	size := uint32(4)
	if err := syscall.RegQueryValueEx(h, p, nil, &typ, &buf[0], &size); err != nil {
		return 0, false
	}
	if typ != regDWORD || size != 4 {
		return 0, false
	}
	return binary.LittleEndian.Uint32(buf[:]), true
}

// regDefault 读默认值
func regDefault(h syscall.Handle) string {
	s, _ := regReadString(h, "")
	return s
}

// regExists 判断某键是否存在
func regExists(hive syscall.Handle, path string) bool {
	h, ok := regOpen(hive, path, regKeyRead)
	if !ok {
		return false
	}
	regClose(h)
	return true
}

// firstExisting 依次尝试多个路径，返回第一个存在的
func firstExisting(hive syscall.Handle, paths ...string) string {
	for _, p := range paths {
		if regExists(hive, p) {
			return p
		}
	}
	return ""
}
