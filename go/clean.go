package main

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// ---------------- 设置 ----------------

type Settings struct {
	Exclusions []string `json:"exclusions"`
}

func settingsPath() string {
	return filepath.Join(appDataDir(), "settings.json")
}

func loadSettings() Settings {
	var s Settings
	b, err := os.ReadFile(settingsPath())
	if err != nil {
		return s
	}
	_ = json.Unmarshal(b, &s)
	var clean []string
	for _, x := range s.Exclusions {
		x = strings.TrimSpace(x)
		if x != "" {
			clean = append(clean, filepath.Clean(x))
		}
	}
	s.Exclusions = clean
	return s
}

func saveSettings(s Settings) error {
	b, _ := json.MarshalIndent(s, "", "  ")
	return os.WriteFile(settingsPath(), b, 0o644)
}

func isExcluded(p string, excl []string) bool {
	if len(excl) == 0 {
		return false
	}
	pl := strings.ToLower(filepath.Clean(p))
	for _, e := range excl {
		el := strings.ToLower(filepath.Clean(e))
		if pl == el || strings.HasPrefix(pl, el+`\`) {
			return true
		}
	}
	return false
}

// ---------------- 事件 ----------------

type CleanEvent struct {
	Type    string `json:"type"` // log | cat | done
	ID      string `json:"id,omitempty"`
	Name    string `json:"name,omitempty"`
	Size    int64  `json:"size"`
	Freed   int64  `json:"freed"`
	Count   int64  `json:"count"`
	Skipped int64  `json:"skipped"`
	Error   string `json:"error,omitempty"`
	Text    string `json:"text,omitempty"`
	Level   string `json:"level,omitempty"`
}

func logEvent(emit func(CleanEvent), level, format string, a ...any) {
	emit(CleanEvent{Type: "log", Level: level, Text: fmt.Sprintf(format, a...)})
}

// ---------------- 执行外部命令 ----------------

func hiddenCmd(name string, args ...string) *exec.Cmd {
	cmd := exec.Command(name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return cmd
}

func runQuiet(name string, args ...string) error {
	cmd := hiddenCmd(name, args...)
	return cmd.Run()
}

func runWithTimeout(timeout time.Duration, name string, args ...string) (int, error) {
	cmd := hiddenCmd(name, args...)
	done := make(chan error, 1)
	if err := cmd.Start(); err != nil {
		return -1, err
	}
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err == nil {
			return 0, nil
		}
		if ee, ok := err.(*exec.ExitError); ok {
			return ee.ExitCode(), err
		}
		return -1, err
	case <-time.After(timeout):
		_ = cmd.Process.Kill()
		<-done
		return -1, fmt.Errorf("命令超时")
	}
}

// ---------------- 文件清理 ----------------

func deleteTree(p string) error {
	info, err := os.Lstat(p)
	if err != nil {
		return nil
	}
	if !info.IsDir() {
		clearReadOnly(p)
		return os.Remove(p)
	}
	var dirs []string
	var files []string
	_ = filepath.WalkDir(p, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if d.Type()&fs.ModeSymlink != 0 {
				return fs.SkipDir
			}
			dirs = append(dirs, path)
			return nil
		}
		files = append(files, path)
		return nil
	})
	var firstErr error
	for _, f := range files {
		clearReadOnly(f)
		if err := os.Remove(f); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(dirs)))
	for _, d := range dirs {
		if err := os.Remove(d); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func removeTree(p string, emit func(CleanEvent)) error {
	if _, err := os.Lstat(p); err != nil {
		return nil
	}
	if err := deleteTree(p); err == nil {
		return nil
	}
	logEvent(emit, "warn", "需要接管权限，正在 takeown：%s", p)
	_ = runQuiet("takeown.exe", "/f", p, "/r", "/a", "/d", "y")
	_ = runQuiet("icacls.exe", p, "/grant", "*S-1-5-32-544:F", "/t", "/c", "/q")
	if err := deleteTree(p); err == nil {
		return nil
	}
	logEvent(emit, "warn", "改用系统命令删除：%s", p)
	if err := runQuiet("cmd.exe", "/c", "rd", "/s", "/q", p); err == nil {
		if _, e := os.Lstat(p); e != nil {
			return nil
		}
	}
	if _, e := os.Lstat(p); e == nil {
		return fmt.Errorf("删除失败：%s", p)
	}
	return nil
}

func removeEmptyDirs(root string) {
	var dirs []string
	info, err := os.Lstat(root)
	if err != nil || !info.IsDir() {
		return
	}
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if d.Type()&fs.ModeSymlink != 0 {
				return fs.SkipDir
			}
			if p != root {
				dirs = append(dirs, p)
			}
		}
		return nil
	})
	sort.Sort(sort.Reverse(sort.StringSlice(dirs)))
	for _, d := range dirs {
		_ = os.Remove(d)
	}
}

type fileItem struct {
	path string
	size int64
}

func cleanFiles(c *Category, excl []string, emit func(CleanEvent)) (freed, count, skipped int64) {
	roots := resolvePaths(c.Paths)
	if len(roots) == 0 {
		return 0, 0, 0
	}
	filter := catFilter(c)
	var items []fileItem
	for _, root := range roots {
		walkFiles(root, filter, func(p string, size int64) {
			if isExcluded(p, excl) {
				return
			}
			items = append(items, fileItem{p, size})
		})
	}
	if len(items) == 0 {
		return 0, 0, 0
	}

	var freedA, countA, skipA atomic.Int64
	idx := atomic.Int64{}
	var wg sync.WaitGroup
	workers := 8
	if len(items) < workers {
		workers = len(items)
	}
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				i := int(idx.Add(1)) - 1
				if i >= len(items) {
					return
				}
				it := items[i]
				err := os.Remove(it.path)
				if err != nil {
					clearReadOnly(it.path)
					err = os.Remove(it.path)
				}
				if err != nil {
					skipA.Add(1)
					continue
				}
				freedA.Add(it.size)
				countA.Add(1)
			}
		}()
	}
	wg.Wait()

	for _, root := range roots {
		removeEmptyDirs(root)
	}
	return freedA.Load(), countA.Load(), skipA.Load()
}

// ---------------- 特殊操作 ----------------

func opRecycle(emit func(CleanEvent)) error {
	if err := emptyRecycleBin(); err != nil {
		return err
	}
	return nil
}

func opWinUpdate(c *Category, excl []string, emit func(CleanEvent)) (int64, int64, int64, error) {
	services := []string{"wuauserv", "bits", "dosvc"}
	was := make([]bool, len(services))
	for i, s := range services {
		err := runQuiet("sc.exe", "query", s)
		was[i] = err == nil
		if was[i] {
			_ = runQuiet("sc.exe", "stop", s)
		}
	}
	logEvent(emit, "info", "已暂停 Windows 更新相关服务，开始删除缓存")
	time.Sleep(1200 * time.Millisecond)

	c.Kind = "files"
	freed, count, skipped := cleanFiles(c, excl, emit)
	c.Kind = "op"

	for i, s := range services {
		if was[i] {
			_ = runQuiet("sc.exe", "start", s)
		}
	}
	return freed, count, skipped, nil
}

func opWinOld(c *Category, emit func(CleanEvent)) (int64, int64, error) {
	roots := resolvePaths(c.Paths)
	var freed, count int64
	for _, p := range roots {
		logEvent(emit, "info", "正在删除 %s …", p)
		if err := removeTree(p, emit); err != nil {
			logEvent(emit, "err", "%v", err)
			continue
		}
		logEvent(emit, "ok", "已删除 %s", p)
		count++
	}
	_ = freed
	return freed, count, nil
}

func opDism(emit func(CleanEvent)) error {
	dism := filepath.Join(os.Getenv("SystemRoot"), "System32", "dism.exe")
	if _, err := os.Stat(dism); err != nil {
		dism = "dism.exe"
	}
	logEvent(emit, "info", "正在压缩 WinSxS 组件存储（/StartComponentCleanup /ResetBase），通常 3-15 分钟，请勿关闭…")
	code, err := runWithTimeout(40*time.Minute, dism, "/Online", "/Cleanup-Image", "/StartComponentCleanup", "/ResetBase")
	if err != nil {
		return fmt.Errorf("DISM 执行失败（退出码 %d）", code)
	}
	logEvent(emit, "ok", "DISM 组件清理完成")
	return nil
}

func opShadows(emit func(CleanEvent)) error {
	logEvent(emit, "info", "正在删除所有系统还原点与卷影副本…")
	code, err := runWithTimeout(10*time.Minute, "vssadmin.exe", "delete", "shadows", "/for="+strings.TrimRight(systemDrive(), `\`), "/all", "/quiet")
	if err != nil && code != 0 {
		// 没有还原点时 vssadmin 也会返回非 0，视为完成
		logEvent(emit, "warn", "vssadmin 退出码 %d（可能本来就没有还原点）", code)
		return nil
	}
	logEvent(emit, "ok", "还原点/卷影副本已清理")
	return nil
}

func opHiber(emit func(CleanEvent)) error {
	logEvent(emit, "info", "正在关闭休眠并删除 hiberfil.sys …")
	if _, err := runWithTimeout(2*time.Minute, "powercfg.exe", "-h", "off"); err != nil {
		return fmt.Errorf("powercfg -h off 执行失败：%v", err)
	}
	logEvent(emit, "ok", "休眠已关闭，休眠文件已释放")
	return nil
}

// runClean 依次清理选中的分类，逐类回报
func runClean(cats []*Category, excl []string, emit func(CleanEvent)) (freed, count, skipped int64) {
	admin := isAdmin()
	for _, c := range cats {
		if c.Kind == "report" {
			logEvent(emit, "warn", "%s 属于个人/虚拟磁盘数据，已跳过（只统计不删除）", c.Name)
			continue
		}
		if c.Admin && !admin {
			emit(CleanEvent{Type: "cat", ID: c.ID, Name: c.Name, Error: "需要管理员权限"})
			logEvent(emit, "err", "%s 需要管理员权限，已跳过", c.Name)
			continue
		}

		logEvent(emit, "info", "开始清理：%s", c.Name)

		before := int64(0)
		freeBefore, _, _ := diskInfo(systemDrive())
		if c.Kind == "op" {
			// 特殊操作本身不做统计，用清理前后占用/可用空间差值计算
			saved := *c
			saved.Kind = "files"
			before = scanCat(&saved, excl).Size
		}

		var rf, rc, rs int64
		var err error

		switch {
		case c.Op == "recycle":
			err = opRecycle(emit)
		case c.Op == "winupdate":
			rf, rc, rs, err = opWinUpdate(c, excl, emit)
		case c.Op == "winold":
			rf, rc, err = opWinOld(c, emit)
		case c.Op == "dism":
			err = opDism(emit)
		case c.Op == "shadows":
			err = opShadows(emit)
		case c.Op == "hiber":
			err = opHiber(emit)
		default:
			rf, rc, rs = cleanFiles(c, excl, emit)
			if rc == 0 && rs > 0 {
				logEvent(emit, "warn", "%s 有 %d 个文件被占用，跳过（关闭相关程序后可再试）", c.Name, rs)
			}
		}

		if err != nil {
			emit(CleanEvent{Type: "cat", ID: c.ID, Name: c.Name, Error: err.Error()})
			logEvent(emit, "err", "%s：%v", c.Name, err)
			continue
		}

		if c.Kind == "op" {
			after := int64(0)
			saved := *c
			saved.Kind = "files"
			after = scanCat(&saved, excl).Size
			freeAfter, _, _ := diskInfo(systemDrive())
			byScan := before - after
			byDisk := int64(freeAfter) - int64(freeBefore)
			if byScan > rf {
				rf = byScan
			}
			if rf <= 0 && byDisk > 0 {
				rf = byDisk
			}
		}

		emit(CleanEvent{Type: "cat", ID: c.ID, Name: c.Name, Freed: rf, Count: rc, Skipped: rs})
		if rf > 0 {
			logEvent(emit, "ok", "%s：释放 %s（%d 个文件）", c.Name, humanBytes(rf), rc)
		} else {
			logEvent(emit, "ok", "%s：清理完成", c.Name)
		}
		freed += rf
		count += rc
		skipped += rs
	}
	return freed, count, skipped
}

func humanBytes(n int64) string {
	if n <= 0 {
		return "0 B"
	}
	units := []string{"B", "KB", "MB", "GB", "TB"}
	f := float64(n)
	i := 0
	for f >= 1024 && i < len(units)-1 {
		f /= 1024
		i++
	}
	if i == 0 {
		return fmt.Sprintf("%d B", n)
	}
	return fmt.Sprintf("%.2f %s", f, units[i])
}
