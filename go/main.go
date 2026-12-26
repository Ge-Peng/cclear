package main

import (
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

//go:embed web
var webFS embed.FS

var (
	version  = "2.2.3"
	token    string
	busy     int32
	lastPing atomic.Int64
)

type instanceInfo struct {
	PID   int    `json:"pid"`
	Port  int    `json:"port"`
	Token string `json:"token"`
}

func appDataDir() string {
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		base = os.TempDir()
	}
	return filepath.Join(base, "CClearGo")
}

func instancePath() string {
	return filepath.Join(appDataDir(), "instance.json")
}

func dirOf(p string) string {
	return filepath.Dir(p)
}

func hasArg(a string) bool {
	for _, x := range os.Args[1:] {
		if x == a {
			return true
		}
	}
	return false
}

func setupLog() {
	_ = os.MkdirAll(appDataDir(), 0o755)
	p := filepath.Join(appDataDir(), "cclear.log")
	if st, err := os.Stat(p); err == nil && st.Size() > 2<<20 {
		_ = os.Remove(p)
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err == nil {
		log.SetOutput(f)
	} else {
		log.SetOutput(io.Discard)
	}
}

func randHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}

func openBrowser(url string) {
	if os.Getenv("CCLEAR_NO_BROWSER") != "" {
		return
	}
	// 优先用 Edge/Chrome 的应用窗口模式：无地址栏、无标签页，就像原生软件的窗口
	if openAppWindow(url) {
		return
	}
	_ = exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", url).Start()
}

// existingInstance 如果已有实例在运行，直接打开它的页面
func existingInstance() (string, bool) {
	b, err := os.ReadFile(instancePath())
	if err != nil {
		return "", false
	}
	var ins instanceInfo
	if json.Unmarshal(b, &ins) != nil || ins.Port <= 0 {
		return "", false
	}
	if !processAlive(ins.PID) {
		return "", false
	}
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", ins.Port), 500*time.Millisecond)
	if err != nil {
		return "", false
	}
	_ = conn.Close()
	return fmt.Sprintf("http://127.0.0.1:%d/?token=%s", ins.Port, ins.Token), true
}

func main() {
	setupLog()
	if st, err := os.Executable(); err == nil {
		log.Printf("启动 %s (admin=%v) pid=%d", st, isAdmin(), os.Getpid())
	}

	if !hasArg("--new") {
		if url, ok := existingInstance(); ok {
			openBrowser(url)
			return
		}
	}

	if !isAdmin() && !hasArg("--admin-child") {
		if exe, err := os.Executable(); err == nil {
			if relaunchElevated(exe, []string{"--admin-child", "--new"}) {
				return
			}
			log.Printf("用户取消了权限提升，以普通权限继续")
		}
	}

	serve()
}

func serve() {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		log.Printf("监听失败: %v", err)
		return
	}
	port := ln.Addr().(*net.TCPAddr).Port
	token = randHex(20)

	ins := instanceInfo{PID: os.Getpid(), Port: port, Token: token}
	if b, err := json.Marshal(ins); err == nil {
		_ = os.WriteFile(instancePath(), b, 0o644)
	}

	url := fmt.Sprintf("http://127.0.0.1:%d/?token=%s", port, token)
	log.Printf("服务地址 %s", url)
	go func() {
		time.Sleep(300 * time.Millisecond)
		openBrowser(url)
	}()
	go watchdog()

	if err := http.Serve(ln, routes()); err != nil {
		log.Printf("服务结束: %v", err)
	}
	closeAppWindow()
	_ = os.Remove(instancePath())
}

// watchdog 页面长时间无心跳（用户关闭了窗口）时自动退出
func watchdog() {
	for {
		time.Sleep(20 * time.Second)
		if atomic.LoadInt32(&busy) != 0 {
			continue
		}
		last := lastPing.Load()
		if last == 0 {
			continue
		}
		if time.Since(time.Unix(last, 0)) > 5*time.Minute {
			log.Printf("页面已断开，自动退出")
			closeAppWindow()
			_ = os.Remove(instancePath())
			os.Exit(0)
		}
	}
}

// ---------------- SSE ----------------

type sseWriter struct {
	mu     sync.Mutex
	w      http.ResponseWriter
	f      http.Flusher
	closed bool
	done   chan struct{}
}

func newSSE(w http.ResponseWriter) *sseWriter {
	h := w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("Cache-Control", "no-cache, no-transform")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	f, _ := w.(http.Flusher)
	s := &sseWriter{w: w, f: f, done: make(chan struct{})}
	s.raw(": ok\n\n")
	go func() {
		t := time.NewTicker(10 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-s.done:
				return
			case <-t.C:
				s.raw(": keep-alive\n\n")
			}
		}
	}()
	return s
}

func (s *sseWriter) raw(str string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	_, _ = io.WriteString(s.w, str)
	if s.f != nil {
		s.f.Flush()
	}
}

func (s *sseWriter) send(v any) {
	b, err := json.Marshal(v)
	if err != nil {
		return
	}
	s.raw("data: " + string(b) + "\n\n")
}

func (s *sseWriter) close() {
	s.mu.Lock()
	if !s.closed {
		s.closed = true
		close(s.done)
	}
	s.mu.Unlock()
}

// ---------------- 路由 ----------------

func routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/ping", func(w http.ResponseWriter, r *http.Request) {
		lastPing.Store(time.Now().Unix())
		writeJSON(w, 200, map[string]any{"ok": true, "version": version})
	})
	mux.HandleFunc("/api/state", auth(handleState))
	mux.HandleFunc("/api/settings", auth(handleSettings))
	mux.HandleFunc("/api/categories", auth(handleCategories))
	mux.HandleFunc("/api/scan", auth(handleScan))
	mux.HandleFunc("/api/clean", auth(handleClean))
	mux.HandleFunc("/api/analyze", auth(handleAnalyze))
	mux.HandleFunc("/api/ls", auth(handleLs))
	mux.HandleFunc("/api/delete", auth(handleDeleteFiles))
	mux.HandleFunc("/api/reveal", auth(handleReveal))
	mux.HandleFunc("/api/assist/menu", auth(handleAssistMenu))
	mux.HandleFunc("/api/assist/apps", auth(handleAssistApps))
	mux.HandleFunc("/api/assist/delete", auth(handleAssistDelete))
	mux.HandleFunc("/api/assist/backups", auth(handleAssistBackups))
	mux.HandleFunc("/api/assist/restore", auth(handleAssistRestore))
	mux.HandleFunc("/api/assist/classic", auth(handleAssistClassic))
	mux.HandleFunc("/api/assist/explorer", auth(handleAssistExplorer))
	mux.HandleFunc("/api/elevate", auth(handleElevate))
	mux.HandleFunc("/api/exit", auth(handleExit))
	mux.HandleFunc("/api/bye", auth(handleBye))
	mux.HandleFunc("/", handleStatic)
	return mux
}

func auth(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		t := r.URL.Query().Get("token")
		if t == "" {
			t = r.Header.Get("X-Token")
		}
		if t != token {
			writeJSON(w, 401, map[string]any{"error": "unauthorized"})
			return
		}
		lastPing.Store(time.Now().Unix())
		h(w, r)
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func handleStatic(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/")
	if name == "" || name == "index.html" {
		name = "web/index.html"
	} else {
		name = "web/" + name
	}
	b, err := webFS.ReadFile(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	ct := "application/octet-stream"
	switch strings.ToLower(filepath.Ext(name)) {
	case ".html":
		ct = "text/html; charset=utf-8"
	case ".css":
		ct = "text/css; charset=utf-8"
	case ".js":
		ct = "text/javascript; charset=utf-8"
	case ".svg":
		ct = "image/svg+xml"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(b)
}

func handleState(w http.ResponseWriter, r *http.Request) {
	total, free, _ := diskInfo(systemDrive())
	exe, _ := os.Executable()
	writeJSON(w, 200, map[string]any{
		"admin":   isAdmin(),
		"version": version,
		"drive":   systemDrive(),
		"disk":    map[string]any{"total": total, "free": free},
		"exe":     exe,
		"log":     filepath.Join(appDataDir(), "cclear.log"),
	})
}

func handleSettings(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		writeJSON(w, 200, loadSettings())
		return
	}
	var s Settings
	if err := json.NewDecoder(r.Body).Decode(&s); err != nil {
		writeJSON(w, 400, map[string]any{"error": "参数错误"})
		return
	}
	if err := saveSettings(s); err != nil {
		writeJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, 200, loadSettings())
}

func handleCategories(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{"categories": defCategories()})
}

func handleScan(w http.ResponseWriter, r *http.Request) {
	if !atomic.CompareAndSwapInt32(&busy, 0, 1) {
		writeJSON(w, 409, map[string]any{"error": "已有任务正在运行"})
		return
	}
	defer atomic.StoreInt32(&busy, 0)

	s := newSSE(w)
	defer s.close()
	excl := loadSettings().Exclusions
	cats := defCategories()
	s.send(map[string]any{"type": "begin", "total": len(cats)})
	total := scanAll(cats, excl, func(res CatResult) { s.send(res) })
	t, f, _ := diskInfo(systemDrive())
	s.send(map[string]any{"type": "done", "totalSize": total,
		"disk": map[string]any{"total": t, "free": f}})
}

func handleClean(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs []string `json:"ids"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	want := map[string]bool{}
	for _, id := range req.IDs {
		want[id] = true
	}
	var cats []*Category
	for _, c := range defCategories() {
		if want[c.ID] {
			cats = append(cats, c)
		}
	}
	if len(cats) == 0 {
		writeJSON(w, 400, map[string]any{"error": "未选择任何项目"})
		return
	}
	if !atomic.CompareAndSwapInt32(&busy, 0, 1) {
		writeJSON(w, 409, map[string]any{"error": "已有任务正在运行"})
		return
	}
	defer atomic.StoreInt32(&busy, 0)

	s := newSSE(w)
	defer s.close()
	excl := loadSettings().Exclusions
	emit := func(ev CleanEvent) { s.send(ev) }

	logEvent(emit, "info", "开始清理 %d 个分类", len(cats))
	freed, count, skipped := runClean(cats, excl, emit)
	t, f, _ := diskInfo(systemDrive())
	s.send(map[string]any{
		"type": "done", "freed": freed, "count": count, "skipped": skipped,
		"disk": map[string]any{"total": t, "free": f},
	})
}

func handleAnalyze(w http.ResponseWriter, r *http.Request) {	if !atomic.CompareAndSwapInt32(&busy, 0, 1) {
		writeJSON(w, 409, map[string]any{"error": "已有任务正在运行"})
		return
	}
	defer atomic.StoreInt32(&busy, 0)

	s := newSSE(w)
	defer s.close()
	analyzeDrive(systemDrive(), func(v map[string]any) { s.send(v) })
}

// handleLs 目录下钻：列出某个目录下各子项的占用
func handleLs(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path string `json:"path"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	p := filepath.Clean(envExpand(req.Path))
	if p == "" || p == "." {
		writeJSON(w, 400, map[string]any{"error": "路径无效"})
		return
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(systemDrive(), p)
	}
	info, err := os.Lstat(p)
	if err != nil || !info.IsDir() {
		writeJSON(w, 400, map[string]any{"error": "目录不存在：" + p})
		return
	}
	if !atomic.CompareAndSwapInt32(&busy, 0, 1) {
		writeJSON(w, 409, map[string]any{"error": "已有任务正在运行"})
		return
	}
	defer atomic.StoreInt32(&busy, 0)

	start := time.Now()
	items, err := listDir(p)
	took := time.Since(start).Milliseconds()
	if err != nil {
		writeJSON(w, 500, map[string]any{"error": err.Error(), "took": took})
		return
	}
	parent := filepath.Dir(p)
	if len(filepath.VolumeName(parent)) == len(parent) {
		parent = ""
	}
	var total int64
	for _, it := range items {
		total += it.Size
	}
	writeJSON(w, 200, map[string]any{
		"path": p, "parent": parent, "items": items, "took": took, "total": total,
	})
}

// ---------------- 辅助功能：右键菜单 / 应用列表 ----------------

func handleAssistMenu(w http.ResponseWriter, r *http.Request) {
	items := scanMenu()
	missing, warn := 0, 0
	for _, it := range items {
		switch it.Status {
		case "missing":
			missing++
		case "warn":
			warn++
		}
	}
	writeJSON(w, 200, map[string]any{
		"admin": isAdmin(), "items": items, "missing": missing, "warn": warn,
	})
}

func handleAssistApps(w http.ResponseWriter, r *http.Request) {
	items := scanApps()
	missing, warn := 0, 0
	for _, it := range items {
		switch it.Status {
		case "missing":
			missing++
		case "warn":
			warn++
		}
	}
	writeJSON(w, 200, map[string]any{
		"admin": isAdmin(), "items": items, "missing": missing, "warn": warn,
	})
}

func handleAssistDelete(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Items []AssistItem `json:"items"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, 400, map[string]any{"error": "参数错误"})
		return
	}
	if len(req.Items) == 0 {
		writeJSON(w, 400, map[string]any{"error": "没有选中任何条目"})
		return
	}
	if len(req.Items) > 500 {
		req.Items = req.Items[:500]
	}
	if !atomic.CompareAndSwapInt32(&busy, 0, 1) {
		writeJSON(w, 409, map[string]any{"error": "已有任务正在运行"})
		return
	}
	defer atomic.StoreInt32(&busy, 0)

	results := deleteAssistItems(req.Items)
	ok := 0
	for _, x := range results {
		if x.OK {
			ok++
		}
	}
	writeJSON(w, 200, map[string]any{"results": results, "ok": ok, "total": len(results)})
}

func handleAssistBackups(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{"dir": backupDir(), "files": listBackups()})
}

func handleAssistRestore(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	if err := restoreBackup(req.Name); err != nil {
		writeJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func handleAssistClassic(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		writeJSON(w, 200, map[string]any{"enabled": classicMenuEnabled(), "admin": isAdmin()})
		return
	}
	var req struct {
		Enabled bool `json:"enabled"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, 400, map[string]any{"error": "参数错误"})
		return
	}
	if err := setClassicMenu(req.Enabled); err != nil {
		writeJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "enabled": classicMenuEnabled()})
}

func handleAssistExplorer(w http.ResponseWriter, r *http.Request) {
	if err := restartExplorer(); err != nil {
		writeJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// 系统关键文件/目录，禁止通过大文件列表删除
var protectedDirs = []string{
	`\windows\system32`, `\windows\syswow64`, `\windows\winsxs`, `\windows\assembly`,
	`\windows\servicing`, `\windows\boot`, `\windows\fonts`, `\windows\inf`,
}

var protectedNames = map[string]bool{
	"bootmgr": true, "bootnxt": true, "pagefile.sys": true, "swapfile.sys": true,
	"hiberfil.sys": true, "ntldr": true, "ntdetect.com": true, "boot.ini": true,
}

func handleDeleteFiles(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Paths []string `json:"paths"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, 400, map[string]any{"error": "参数错误"})
		return
	}
	if len(req.Paths) > 2000 {
		req.Paths = req.Paths[:2000]
	}
	var freed int64
	var deleted int
	failed := make([]map[string]string, 0)
	drive := strings.ToLower(strings.TrimRight(systemDrive(), `\`))
	for _, p := range req.Paths {
		full := filepath.Clean(envExpand(p))
		low := strings.ToLower(full)
		name := strings.ToLower(filepath.Base(full))
		if !strings.HasPrefix(low, drive+`\`) {
			failed = append(failed, map[string]string{"path": p, "error": "不在系统盘内"})
			continue
		}
		if protectedNames[name] {
			failed = append(failed, map[string]string{"path": p, "error": "受保护的系统文件"})
			continue
		}
		blocked := false
		for _, d := range protectedDirs {
			if strings.HasPrefix(low, drive+d) {
				blocked = true
				break
			}
		}
		if blocked {
			failed = append(failed, map[string]string{"path": p, "error": "系统目录，已拒绝"})
			continue
		}
		info, err := os.Lstat(full)
		if err != nil || !info.Mode().IsRegular() {
			failed = append(failed, map[string]string{"path": p, "error": "文件不存在"})
			continue
		}
		size := info.Size()
		if err := os.Remove(full); err != nil {
			clearReadOnly(full)
			err = os.Remove(full)
			if err != nil {
				failed = append(failed, map[string]string{"path": p, "error": "删除失败（可能被占用）"})
				continue
			}
		}
		freed += size
		deleted++
	}
	writeJSON(w, 200, map[string]any{"freed": freed, "deleted": deleted, "failed": failed})
}

func handleReveal(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path string `json:"path"`
		ID   string `json:"id"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)

	target := req.Path
	if target == "" && req.ID != "" {
		for _, c := range defCategories() {
			if c.ID != req.ID {
				continue
			}
			roots := resolvePaths(c.Paths)
			if len(roots) > 0 {
				target = roots[0]
			}
			break
		}
	}
	if target == "" {
		writeJSON(w, 400, map[string]any{"error": "没有可定位的目录"})
		return
	}
	p := filepath.Clean(envExpand(target))
	if !filepath.IsAbs(p) {
		p = filepath.Join(systemDrive(), p)
	}
	if _, err := os.Lstat(p); err != nil {
		writeJSON(w, 404, map[string]any{"error": "路径不存在：" + p})
		return
	}
	if err := revealPath(p); err != nil {
		writeJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "path": p})
}

func handleElevate(w http.ResponseWriter, r *http.Request) {
	exe, err := os.Executable()
	if err != nil {
		writeJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}
	if isAdmin() {
		writeJSON(w, 200, map[string]any{"ok": true, "already": true})
		return
	}
	ok := relaunchElevated(exe, []string{"--admin-child", "--new"})
	writeJSON(w, 200, map[string]any{"ok": ok})
	if ok {
		go func() {
			time.Sleep(600 * time.Millisecond)
			os.Exit(0)
		}()
	}
}

func handleExit(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{"ok": true})
	go func() {
		time.Sleep(200 * time.Millisecond)
		closeAppWindow()
		_ = os.Remove(instancePath())
		os.Exit(0)
	}()
}

// handleBye 窗口关闭时页面用 sendBeacon 通知；刷新页面会在 6 秒内重新心跳，因此不会误退
func handleBye(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{"ok": true})
	byeAt := time.Now().Unix()
	go func() {
		time.Sleep(6 * time.Second)
		if lastPing.Load() <= byeAt {
			log.Printf("窗口已关闭，自动退出")
			_ = os.Remove(instancePath())
			os.Exit(0)
		}
	}()
}
