package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

// AssistItem 右键菜单项 / 应用列表条目共用的结构
type AssistItem struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"` // menu | app
	Hive      string `json:"hive"`
	Key       string `json:"key"`
	Label     string `json:"label"`
	Category  string `json:"category"`
	Detail    string `json:"detail"`
	Extra     string `json:"extra"`
	Status    string `json:"status"` // ok | warn | missing
	System    bool   `json:"system"`
	Version   string `json:"version"`
	Publisher string `json:"publisher"`
}

var menuRoots = []struct {
	Path     string
	Category string
	Kind     string // verb | handler
}{
	{`*\shell`, "文件", "verb"},
	{`*\shellex\ContextMenuHandlers`, "文件", "handler"},
	{`AllFilesystemObjects\shell`, "所有对象", "verb"},
	{`AllFilesystemObjects\shellex\ContextMenuHandlers`, "所有对象", "handler"},
	{`Directory\shell`, "文件夹", "verb"},
	{`Directory\shellex\ContextMenuHandlers`, "文件夹", "handler"},
	{`Directory\Background\shell`, "文件夹空白处", "verb"},
	{`Directory\Background\shellex\ContextMenuHandlers`, "文件夹空白处", "handler"},
	{`Folder\shell`, "目录", "verb"},
	{`Folder\shellex\ContextMenuHandlers`, "目录", "handler"},
	{`Drive\shell`, "驱动器", "verb"},
	{`Drive\shellex\ContextMenuHandlers`, "驱动器", "handler"},
	{`DesktopBackground\Shell`, "桌面空白处", "verb"},
	{`DesktopBackground\shellex\ContextMenuHandlers`, "桌面空白处", "handler"},
}

// Windows 自带、删掉会影响系统功能的菜单项
var systemVerbs = map[string]bool{
	"open": true, "edit": true, "print": true, "printto": true,
	"runas": true, "runasuser": true, "openwith": true, "find": true,
	"explore": true, "play": true, "mount": true, "unmount": true,
	"cmd": true, "powershell": true, "Windows.ModernShare": true,
	"Sharing": true, "Give access to": true, "Include in library": true,
	"Pin to Start": true, "Pin to taskbar": true, "pintostartscreen": true,
	"troubleshoot compatibility": true, "Previous Versions": true,
	"Restore previous versions": true, "SendTo": true, "AddToPlaylist": true,
	"Enqueue": true, "Play with Windows Media Player": true, "Burn": true,
}

func isRunDllLike(s string) bool {
	l := strings.ToLower(strings.Trim(strings.TrimSpace(s), `"`))
	l = strings.TrimSuffix(l, ".exe")
	return l == "rundll32" || l == "regsvr32"
}

// dllFromArgs 从 "C:\x\a.dll,Entry" 里取出 dll 路径
func dllFromArgs(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if strings.HasPrefix(s, `"`) {
		if i := strings.Index(s[1:], `"`); i >= 0 {
			return s[1 : 1+i]
		}
	}
	if i := strings.IndexByte(s, ','); i > 0 {
		s = s[:i]
	}
	if strings.HasPrefix(s, `"`) {
		s = strings.Trim(s, `"`)
	}
	return strings.TrimSpace(s)
}

// exePathFromCmd 从命令行里取出可执行文件路径
func exePathFromCmd(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if strings.HasPrefix(s, `"`) {
		if i := strings.Index(s[1:], `"`); i >= 0 {
			head := s[1 : 1+i]
			if isRunDllLike(head) {
				if p := dllFromArgs(s[2+i:]); p != "" {
					return p
				}
			}
			return head
		}
		return strings.Trim(s, `"`)
	}
	if i := strings.IndexByte(s, ' '); i > 0 && isRunDllLike(s[:i]) {
		if p := dllFromArgs(s[i+1:]); p != "" {
			return p
		}
	}
	lower := strings.ToLower(s)
	for _, ext := range []string{".exe", ".dll", ".com", ".bat", ".cmd", ".msi"} {
		if i := strings.Index(lower, ext); i > 0 {
			end := i + len(ext)
			if end == len(s) || s[end] == ' ' || s[end] == ',' || s[end] == ';' {
				return s[:end]
			}
		}
	}
	if i := strings.IndexByte(s, ' '); i > 0 {
		return s[:i]
	}
	return s
}

// resolveExe 判断路径是否存在，必要时补全 System32 / PATH
func resolveExe(p string) (string, bool) {
	p = strings.Trim(envExpand(strings.TrimSpace(p)), `" `)
	if p == "" {
		return "", false
	}
	if !strings.ContainsAny(p, `\/`) {
		if sysDir := os.Getenv("SystemRoot"); sysDir != "" {
			cand := filepath.Join(sysDir, "System32", p)
			if _, err := os.Stat(cand); err == nil {
				return cand, true
			}
			cand = filepath.Join(sysDir, "SysWOW64", p)
			if _, err := os.Stat(cand); err == nil {
				return cand, true
			}
		}
		if full, err := exec.LookPath(p); err == nil {
			return full, true
		}
		p = filepath.Join(os.Getenv("SystemRoot"), "System32", p)
	}
	_, err := os.Stat(p)
	return p, err == nil
}

func regKeyExistsIn(hive string, path string) bool {
	h, ok := hiveHandle(hive)
	if !ok {
		return false
	}
	return regExists(h, path)
}

// locateMenuKey 判断某个菜单键实际存放在 HKLM 还是 HKCU
func locateMenuKey(relPath string) (hive, key string) {
	full := `SOFTWARE\Classes\` + relPath
	if regKeyExistsIn(regHiveHKLM, full) {
		return regHiveHKLM, full
	}
	if regKeyExistsIn(regHiveHKCU, full) {
		return regHiveHKCU, full
	}
	return regHiveHKLM, full
}

type clsidMeta struct {
	Name   string
	Binary string
	Exists bool
}

// approvedNames 读「已批准的 Shell 扩展」列表里的友好名
var approvedCache map[string]string

func approvedNames() map[string]string {
	if approvedCache != nil {
		return approvedCache
	}
	m := map[string]string{}
	h, ok := regOpen(hkeyLocalMachine, `SOFTWARE\Microsoft\Windows\CurrentVersion\Shell Extensions\Approved`, regKeyRead)
	if ok {
		for _, name := range regValueNames(h) {
			if v, ok := regReadString(h, name); ok {
				if v = cleanLabel(v); v != "" {
					m[strings.ToLower(name)] = v
				}
			}
		}
		regClose(h)
	}
	approvedCache = m
	return m
}

// lookupClsid 解析 CLSID 的名称与实现文件
func lookupClsid(clsid string) clsidMeta {
	var meta clsidMeta
	if clsid == "" {
		return meta
	}
	clsid = strings.TrimSpace(clsid)
	if !strings.Contains(clsid, "-") {
		return meta
	}
	if !strings.HasPrefix(clsid, "{") {
		clsid = "{" + clsid + "}"
	}

	if h, ok := regOpen(hkeyClassesRoot, `CLSID\`+clsid, regKeyRead); ok {
		meta.Exists = true
		meta.Name = cleanLabel(regDefault(h))
		regClose(h)
	}
	if meta.Name == "" {
		meta.Name = approvedNames()[strings.ToLower(clsid)]
	}

	if meta.Binary == "" {
		for _, p := range []struct {
			hive syscall.Handle
			path string
		}{
			{hkeyClassesRoot, `CLSID\` + clsid + `\InprocServer32`},
			{hkeyClassesRoot, `CLSID\` + clsid + `\LocalServer32`},
			{hkeyLocalMachine, `SOFTWARE\Classes\WOW6432Node\CLSID\` + clsid + `\InprocServer32`},
		} {
			if h, ok := regOpen(p.hive, p.path, regKeyRead); ok {
				meta.Exists = true
				bin := regDefault(h)
				regClose(h)
				if bin = exePathFromCmd(bin); bin != "" {
					meta.Binary = bin
					break
				}
			}
		}
	}

	// Win11 打包应用（PackagedCom）注册的扩展
	if meta.Binary == "" {
		if h, ok := regOpen(hkeyLocalMachine, `SOFTWARE\Classes\PackagedCom\ClassIndex\`+clsid, regKeyRead); ok {
			meta.Exists = true
			for _, sub := range regSubKeys(h) {
				if exePathFromCmd(sub) != "" {
					meta.Binary = exePathFromCmd(sub)
					break
				}
			}
			regClose(h)
		}
	}
	return meta
}

func clip(s string, n int) string {
	s = strings.Map(func(r rune) rune {
		if r == 0 || (r < 32 && r != '\t') {
			return -1
		}
		return r
	}, s)
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

func isSystemPath(p string) bool {
	w := strings.ToLower(os.Getenv("SystemRoot"))
	if w == "" || p == "" {
		return false
	}
	return strings.HasPrefix(strings.ToLower(p), w)
}

func cleanLabel(s string) string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "@") {
		if i := strings.LastIndex(s, ";"); i > 0 && i < len(s)-1 {
			return strings.TrimSpace(s[i+1:])
		}
		if i := strings.LastIndex(s, ","); i > 0 && i < len(s)-1 {
			tail := strings.TrimPrefix(s[i+1:], "-")
			if isAllDigits(tail) {
				return ""
			}
			return strings.TrimSpace(s[i+1:])
		}
	}
	return s
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// scanMenu 扫描右键菜单项
func scanMenu() []AssistItem {
	items := make([]AssistItem, 0, 120)
	for _, root := range menuRoots {
		h, ok := regOpen(hkeyClassesRoot, root.Path, regKeyRead)
		if !ok {
			continue
		}
		names := regSubKeys(h)
		regClose(h)

		for _, name := range names {
			rel := root.Path + `\` + name
			sh, ok := regOpen(hkeyClassesRoot, rel, regKeyRead)
			if !ok {
				continue
			}

			item := AssistItem{
				ID:       strings.ToLower(rel),
				Kind:     "menu",
				Category: root.Category,
				Key:      rel,
			}

			if root.Kind == "handler" {
				desc := cleanLabel(regDefault(sh))
				clsid := ""
				switch {
				case strings.HasPrefix(name, "{") && strings.HasSuffix(name, "}"):
					clsid = name
				case strings.HasPrefix(desc, "{") && strings.HasSuffix(desc, "}"):
					clsid, desc = desc, ""
				}
				if strings.HasPrefix(desc, "{") {
					desc = ""
				}
				meta := lookupClsid(clsid)
				item.Detail = clip(clsid, 80)
				if item.Detail == "" {
					item.Detail = clip(desc, 80)
				}

				label := desc
				if label == "" {
					label = meta.Name
				}
				if label == "" {
					label = name
				}
				item.Label = label

				switch {
				case clsid == "":
					// 按名字注册、没有 CLSID，无法校验实现文件，多半是系统内置扩展
					item.Status = "warn"
					item.System = true
				case meta.Binary != "":
					resolved, exists := resolveExe(meta.Binary)
					item.Extra = resolved
					item.System = isSystemPath(resolved)
					if exists {
						item.Status = "ok"
					} else {
						item.Status = "missing"
					}
				case meta.Exists:
					// 由资源管理器自身实现（如「固定到开始菜单」），没有独立 DLL
					item.Status = "ok"
					item.System = true
					if clsid != "" {
						item.Extra = "系统内置扩展（无独立文件）"
					}
				default:
					item.Status = "missing"
				}
			} else {
				label := cleanLabel(func() string {
					if v, ok := regReadString(sh, "MUIVerb"); ok && v != "" {
						return v
					}
					return regDefault(sh)
				}())
				if label == "" {
					label = name
				}
				item.Label = label
				item.System = systemVerbs[name] || systemVerbs[strings.ToLower(name)]

				cmdPath := rel + `\command`
				handler := ""
				if ch, ok := regOpen(hkeyClassesRoot, cmdPath, regKeyRead); ok {
					cmd := regDefault(ch)
					for _, vn := range []string{"DelegateExecute", "ExplorerCommandHandler"} {
						if handler == "" {
							if v, okv := regReadString(ch, vn); okv && v != "" {
								handler = v
							}
						}
					}
					regClose(ch)
					item.Detail = clip(cmd, 220)
					if exe := exePathFromCmd(cmd); exe != "" {
						if resolved, exists := resolveExe(exe); exists {
							item.Extra = resolved
							item.Status = "ok"
						} else {
							item.Extra = resolved
							item.Status = "missing"
						}
					}
				}

				// Win11 自带的菜单项通过 DelegateExecute / ExplorerCommandHandler 委托实现
				if item.Status == "" && handler == "" {
					for _, vn := range []string{"ExplorerCommandHandler", "DelegateExecute"} {
						if v, ok := regReadString(sh, vn); ok && v != "" {
							handler = v
							break
						}
					}
				}
				if item.Status == "" && handler != "" {
					meta := lookupClsid(handler)
					item.Detail = clip(handler, 80)
					switch {
					case meta.Binary != "":
						resolved, exists := resolveExe(meta.Binary)
						item.Extra = resolved
						item.System = item.System || isSystemPath(resolved)
						if exists {
							item.Status = "ok"
						} else {
							item.Status = "missing"
						}
					case meta.Exists:
						item.Status = "ok"
						item.System = true
					default:
						item.Status = "warn"
						item.Extra = "找不到委托的处理器"
					}
				}

				if item.Status == "" {
					if dh, ok2 := regOpen(hkeyClassesRoot, rel+`\DropTarget`, regKeyRead); ok2 {
						clsid := regDefault(dh)
						regClose(dh)
						meta := lookupClsid(clsid)
						if resolved, exists := resolveExe(meta.Binary); exists {
							item.Extra = resolved
							item.Status = "ok"
						} else {
							item.Status = "warn"
							item.Extra = "未找到执行命令"
						}
					} else {
						item.Status = "warn"
						item.Extra = "未找到执行命令"
					}
				}
			}
			regClose(sh)

			item.Hive, item.Key = locateMenuKey(rel)
			items = append(items, item)
		}
	}

	rank := func(s string) int {
		switch s {
		case "missing":
			return 0
		case "warn":
			return 1
		}
		return 2
	}
	sort.SliceStable(items, func(i, j int) bool {
		if rank(items[i].Status) != rank(items[j].Status) {
			return rank(items[i].Status) < rank(items[j].Status)
		}
		if items[i].System != items[j].System {
			return !items[i].System
		}
		return strings.ToLower(items[i].Label) < strings.ToLower(items[j].Label)
	})
	return items
}

var uninstallRoots = []struct {
	Hive string
	Path string
}{
	{regHiveHKLM, `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall`},
	{regHiveHKLM, `SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall`},
	{regHiveHKCU, `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall`},
}

// scanApps 扫描「应用和功能」列表里的卸载条目
func scanApps() []AssistItem {
	items := make([]AssistItem, 0, 200)
	for _, root := range uninstallRoots {
		hive, ok := hiveHandle(root.Hive)
		if !ok {
			continue
		}
		h, ok := regOpen(hive, root.Path, regKeyRead)
		if !ok {
			continue
		}
		names := regSubKeys(h)
		regClose(h)

		for _, name := range names {
			keyPath := root.Path + `\` + name
			kh, ok := regOpen(hive, keyPath, regKeyRead)
			if !ok {
				continue
			}
			display, _ := regReadString(kh, "DisplayName")
			if strings.TrimSpace(display) == "" {
				regClose(kh)
				continue
			}
			if v, ok := regReadDWORD(kh, "SystemComponent"); ok && v == 1 {
				regClose(kh)
				continue
			}
			if v, ok := regReadString(kh, "ParentKeyName"); ok && v != "" {
				regClose(kh)
				continue
			}
			if v, ok := regReadString(kh, "ReleaseType"); ok {
				lv := strings.ToLower(v)
				if strings.Contains(lv, "update") || strings.Contains(lv, "hotfix") {
					regClose(kh)
					continue
				}
			}

			uninstall, _ := regReadString(kh, "UninstallString")
			quiet, _ := regReadString(kh, "QuietUninstallString")
			loc, _ := regReadString(kh, "InstallLocation")
			version, _ := regReadString(kh, "DisplayVersion")
			publisher, _ := regReadString(kh, "Publisher")
			msi, isMSI := regReadDWORD(kh, "WindowsInstaller")
			regClose(kh)

			cmd := uninstall
			if cmd == "" {
				cmd = quiet
			}

			item := AssistItem{
				ID:        strings.ToLower(root.Hive + `\` + keyPath),
				Kind:      "app",
				Hive:      root.Hive,
				Key:       keyPath,
				Label:     strings.TrimSpace(display),
				Category:  root.Hive,
				Detail:    clip(cmd, 220),
				Version:   version,
				Publisher: publisher,
			}

			locPath := strings.Trim(envExpand(strings.TrimSpace(loc)), `" `)
			locOK := false
			if locPath != "" {
				if _, err := os.Stat(locPath); err == nil {
					locOK = true
				}
			}
			exe := exePathFromCmd(cmd)
			exeResolved, exeOK := "", false
			if exe != "" {
				exeResolved, exeOK = resolveExe(exe)
			}
			item.Extra = exeResolved
			if item.Extra == "" {
				item.Extra = locPath
			}

			switch {
			case isMSI && msi == 1:
				item.Status = "ok"
			case cmd == "" && locPath == "":
				item.Status = "missing"
			case !exeOK && !locOK:
				item.Status = "missing"
			case !exeOK && locPath != "" && locOK:
				item.Status = "warn"
			case exeOK && locPath != "" && !locOK:
				item.Status = "warn"
			default:
				item.Status = "ok"
			}
			items = append(items, item)
		}
	}

	rank := func(s string) int {
		switch s {
		case "missing":
			return 0
		case "warn":
			return 1
		}
		return 2
	}
	sort.SliceStable(items, func(i, j int) bool {
		if rank(items[i].Status) != rank(items[j].Status) {
			return rank(items[i].Status) < rank(items[j].Status)
		}
		return strings.ToLower(items[i].Label) < strings.ToLower(items[j].Label)
	})
	return items
}

// ---------------- 备份与删除 ----------------

func backupDir() string {
	return filepath.Join(appDataDir(), "backup")
}

func sanitizeName(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '-' || r == '_' || r == '{' || r == '}':
			b.WriteRune(r)
		default:
			if r > 127 {
				b.WriteRune(r)
			} else {
				b.WriteRune('_')
			}
		}
		if b.Len() > 48 {
			break
		}
	}
	out := strings.TrimSpace(b.String())
	if out == "" {
		out = "item"
	}
	return out
}

var backupSeq atomic.Int32

// allowedRegKey 限制只能删右键菜单与卸载列表里的键
func allowedRegKey(key string) bool {
	k := strings.ToUpper(strings.TrimSpace(key))
	switch {
	case strings.HasPrefix(k, `SOFTWARE\CLASSES\`):
		return true
	case strings.HasPrefix(k, `SOFTWARE\MICROSOFT\WINDOWS\CURRENTVERSION\UNINSTALL\`):
		return true
	case strings.HasPrefix(k, `SOFTWARE\WOW6432NODE\MICROSOFT\WINDOWS\CURRENTVERSION\UNINSTALL\`):
		return true
	}
	return false
}

type deleteResult struct {
	Label  string `json:"label"`
	OK     bool   `json:"ok"`
	Backup string `json:"backup"`
	Error  string `json:"error"`
}

func backupAndDelete(hive, key, label string) deleteResult {
	res := deleteResult{Label: label}
	if hive != regHiveHKLM && hive != regHiveHKCU {
		res.Error = "未知的注册表根"
		return res
	}
	if !allowedRegKey(key) {
		res.Error = "不在允许范围内"
		return res
	}
	full := hive + `\` + key
	if !regKeyExistsIn(hive, key) {
		res.Error = "键已不存在"
		return res
	}

	_ = os.MkdirAll(backupDir(), 0o755)
	seq := backupSeq.Add(1)
	name := fmt.Sprintf("%s-%02d-%s.reg",
		time.Now().Format("20060102-150405"), seq%100, sanitizeName(label))
	path := filepath.Join(backupDir(), name)

	if err := runQuiet("reg.exe", "export", full, path, "/y"); err != nil {
		res.Error = "备份失败，已中止删除"
		return res
	}
	res.Backup = path

	if err := runQuiet("reg.exe", "delete", full, "/f"); err != nil {
		res.Error = "删除失败（可能权限不足）"
		return res
	}
	res.OK = true
	return res
}

func deleteAssistItems(items []AssistItem) []deleteResult {
	out := make([]deleteResult, 0, len(items))
	admin := isAdmin()
	for _, it := range items {
		if it.Hive == regHiveHKLM && !admin {
			out = append(out, deleteResult{Label: it.Label, Error: "需要管理员权限"})
			continue
		}
		out = append(out, backupAndDelete(it.Hive, it.Key, it.Label))
	}
	return out
}

type backupFile struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Size int64  `json:"size"`
	Time int64  `json:"time"`
}

func listBackups() []backupFile {
	entries, err := os.ReadDir(backupDir())
	if err != nil {
		return nil
	}
	out := make([]backupFile, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".reg") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, backupFile{
			Name: e.Name(),
			Path: filepath.Join(backupDir(), e.Name()),
			Size: info.Size(),
			Time: info.ModTime().Unix(),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Time > out[j].Time })
	return out
}

func restoreBackup(name string) error {
	base := filepath.Base(name)
	if !strings.HasSuffix(strings.ToLower(base), ".reg") {
		return fmt.Errorf("不是备份文件")
	}
	p := filepath.Join(backupDir(), base)
	if _, err := os.Stat(p); err != nil {
		return fmt.Errorf("备份文件不存在")
	}
	return runQuiet("reg.exe", "import", p)
}

// ---------------- 经典右键菜单 ----------------

const classicMenuKey = `Software\Classes\CLSID\{86ca1aa0-34aa-4e8b-a509-50c905bae2a2}\InprocServer32`

func classicMenuEnabled() bool {
	return regExists(hkeyCurrentUser, classicMenuKey)
}

func setClassicMenu(on bool) error {
	if on {
		return runQuiet("reg.exe", "add", `HKCU\`+classicMenuKey, "/ve", "/d", "", "/f")
	}
	return runQuiet("reg.exe", "delete", `HKCU\Software\Classes\CLSID\{86ca1aa0-34aa-4e8b-a509-50c905bae2a2}`, "/f")
}

func restartExplorer() error {
	_ = runQuiet("taskkill.exe", "/f", "/im", "explorer.exe")
	time.Sleep(1200 * time.Millisecond)
	cmd := exec.Command("explorer.exe")
	return cmd.Start()
}
