package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
)

// Category 一个清理分类
type Category struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Desc    string   `json:"desc"`
	Group   string   `json:"group"` // safe 安全 / adv 进阶 / view 仅查看
	Risk    int      `json:"risk"`  // 0 安全 1 注意 2 谨慎
	Admin   bool     `json:"admin"`
	Default bool     `json:"default"`
	Kind    string   `json:"kind"` // files 直接删文件 / op 特殊操作 / report 仅统计
	Op      string   `json:"op,omitempty"`
	Mode    string   `json:"mode,omitempty"`
	Paths   []string `json:"-"`
}

// CatResult 扫描结果
type CatResult struct {
	Type      string `json:"type"`
	ID        string `json:"id,omitempty"`
	Name      string `json:"name,omitempty"`
	Size      int64  `json:"size"`
	Count     int64  `json:"count"`
	Available bool   `json:"available"`
	Unknown   bool   `json:"unknown"`
	Error     string `json:"error,omitempty"`
}

var envRe = regexp.MustCompile(`%([^%]+)%`)
var envBraceRe = regexp.MustCompile(`\$\{([^}]+)\}`)
var thumbRe = regexp.MustCompile(`(?i)^(thumbcache|iconcache).*\.db$`)

// envExpand 只展开 %VAR% 与 ${VAR}，避免把 C:\$Recycle.Bin 这类路径当变量吃掉
func envExpand(p string) string {
	p = envRe.ReplaceAllStringFunc(p, func(m string) string {
		k := m[1 : len(m)-1]
		if v, ok := os.LookupEnv(k); ok {
			return v
		}
		return m
	})
	p = envBraceRe.ReplaceAllStringFunc(p, func(m string) string {
		k := m[2 : len(m)-1]
		if v, ok := os.LookupEnv(k); ok {
			return v
		}
		return m
	})
	return p
}

func systemDrive() string {
	d := os.Getenv("SystemDrive")
	if d == "" {
		d = "C:"
	}
	return d + `\`
}

// isDangerousRoot 防止配置写错时误删整盘或系统主目录
func isDangerousRoot(p string) bool {
	p = filepath.Clean(p)
	if len(p) <= 3 { // C:\ 之类
		return true
	}
	switch strings.ToLower(p) {
	case `c:\windows`, `c:\users`, `c:\programdata`,
		`c:\program files`, `c:\program files (x86)`, `c:\system volume information`:
		return true
	}
	// 用户主目录本身（C:\Users\xxx）
	parts := strings.Split(strings.TrimRight(p, `\`), `\`)
	if len(parts) == 3 && strings.EqualFold(parts[1], "Users") {
		return true
	}
	return false
}

// resolvePaths 展开环境变量与通配符，去重，剔除被父路径包含的子路径
func resolvePaths(patterns []string) []string {
	var raw []string
	seen := map[string]bool{}
	add := func(p string) {
		p = filepath.Clean(p)
		k := strings.ToLower(p)
		if seen[k] {
			return
		}
		seen[k] = true
		raw = append(raw, p)
	}
	for _, pat := range patterns {
		p := envExpand(pat)
		if p == "" {
			continue
		}
		if strings.ContainsAny(p, "*?") {
			ms, err := filepath.Glob(p)
			if err != nil {
				continue
			}
			for _, m := range ms {
				if isDangerousRoot(m) {
					continue
				}
				if _, err := os.Lstat(m); err == nil {
					add(m)
				}
			}
			continue
		}
		if isDangerousRoot(p) {
			continue
		}
		if _, err := os.Lstat(p); err == nil {
			add(p)
		}
	}
	// 去掉嵌套路径，避免重复统计（例如 Cache 与 Cache\Cache_Data）
	var out []string
	for i, p := range raw {
		nested := false
		pl := strings.ToLower(p)
		for j, q := range raw {
			if i == j {
				continue
			}
			ql := strings.ToLower(filepath.Clean(q))
			if pl != ql && strings.HasPrefix(pl, ql+`\`) {
				nested = true
				break
			}
		}
		if !nested {
			out = append(out, p)
		}
	}
	return out
}

// walkFiles 遍历根目录下的普通文件，跳过符号链接/交接点
func walkFiles(root string, filter func(string) bool, fn func(path string, size int64)) {
	info, err := os.Lstat(root)
	if err != nil {
		return
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		return
	}
	if !info.IsDir() {
		if info.Mode().IsRegular() && (filter == nil || filter(root)) {
			fn(root, info.Size())
		}
		return
	}
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if d != nil && d.IsDir() && p != root {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if d.Type()&fs.ModeSymlink != 0 {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		if filter != nil && !filter(p) {
			return nil
		}
		i, err := d.Info()
		if err != nil {
			return nil
		}
		fn(p, i.Size())
		return nil
	})
}

func catFilter(c *Category) func(string) bool {
	if c.Mode == "thumbs" {
		return func(p string) bool {
			return thumbRe.MatchString(filepath.Base(p))
		}
	}
	return nil
}

// scanCat 统计一个分类的占用
func scanCat(c *Category, excl []string) CatResult {
	res := CatResult{Type: "cat", ID: c.ID, Name: c.Name}
	if c.Kind == "op" && len(c.Paths) == 0 {
		res.Available = true
		res.Unknown = true
		return res
	}
	roots := resolvePaths(c.Paths)
	if len(roots) == 0 {
		return res
	}
	res.Available = true
	filter := catFilter(c)
	for _, root := range roots {
		walkFiles(root, filter, func(p string, size int64) {
			if isExcluded(p, excl) {
				return
			}
			res.Size += size
			res.Count++
		})
	}
	return res
}

// scanAll 并发扫描，边完成边回调
func scanAll(cats []*Category, excl []string, emit func(CatResult)) int64 {
	limit := 4
	sem := make(chan struct{}, limit)
	var wg sync.WaitGroup
	var mu sync.Mutex
	var total int64
	for _, c := range cats {
		wg.Add(1)
		sem <- struct{}{}
		go func(c *Category) {
			defer func() { <-sem; wg.Done() }()
			r := scanCat(c, excl)
			mu.Lock()
			total += r.Size
			mu.Unlock()
			emit(r)
		}(c)
	}
	wg.Wait()
	return total
}

// ---------------- 分类定义 ----------------

func browserPaths(local, roaming string) []string {
	bases := []string{
		local + `\Google\Chrome\User Data`,
		local + `\Microsoft\Edge\User Data`,
		local + `\BraveSoftware\Brave-Browser\User Data`,
		local + `\Vivaldi\User Data`,
		local + `\360Chrome\Chrome\User Data`,
		roaming + `\360se6\User Data`,
		local + `\Tencent\QQBrowser\User Data`,
		roaming + `\SogouExplorer\WebKit`,
		local + `\Microsoft\EdgeWebView`,
	}
	subs := []string{
		`Cache\Cache_Data`, `Cache`, `Code Cache`, `GPUCache`, `ShaderCache`,
		`GrShaderCache`, `DawnCache`, `GraphiteDawnCache`,
		`Service Worker\CacheStorage`, `Service Worker\ScriptCache`,
	}
	var out []string
	for _, b := range bases {
		for _, s := range subs {
			out = append(out, b+`\*`+`\`+s)
		}
	}
	// Edge WebView2 常见嵌套结构
	out = append(out, local+`\Microsoft\EdgeWebView\*\EBWebView\Default\Cache\Cache_Data`)
	// Firefox
	out = append(out,
		local+`\Mozilla\Firefox\Profiles\*\cache2`,
		local+`\Mozilla\Firefox\Profiles\*\startupCache`,
		local+`\Mozilla\Firefox\Profiles\*\shader-cache`,
	)
	return out
}

func appPaths(local, roaming string) []string {
	return []string{
		roaming + `\Microsoft\Teams\Cache`,
		roaming + `\Microsoft\Teams\Code Cache`,
		roaming + `\Microsoft\Teams\GPUCache`,
		roaming + `\Slack\Cache`,
		roaming + `\Slack\Code Cache`,
		roaming + `\Slack\GPUCache`,
		roaming + `\discord\Cache`,
		roaming + `\discord\Code Cache`,
		roaming + `\discord\GPUCache`,
		local + `\Spotify\Storage`,
		roaming + `\Spotify\Data`,
		roaming + `\Adobe\Common\Media Cache`,
		roaming + `\Adobe\Common\Media Cache Files`,
		roaming + `\Adobe\Common\PTX Cache`,
		roaming + `\Code\Cache`,
		roaming + `\Code\CachedData`,
		roaming + `\Code\CachedExtensionVSIXs`,
	}
}

func defCategories() []*Category {
	local := os.Getenv("LOCALAPPDATA")
	roaming := os.Getenv("APPDATA")
	win := os.Getenv("SystemRoot")
	if win == "" {
		win = `C:\Windows`
	}
	pd := os.Getenv("ProgramData")
	if pd == "" {
		pd = `C:\ProgramData`
	}
	up := os.Getenv("USERPROFILE")
	if up == "" {
		up = `C:\Users\Administrator`
	}
	sys := strings.TrimRight(systemDrive(), `\`)

	return []*Category{
		{ID: "user_temp", Name: "用户临时文件", Desc: "%TEMP% 与 Local\\Temp 下的临时文件，被占用的会自动跳过", Group: "safe", Default: true, Kind: "files",
			Paths: []string{"%TEMP%", local + `\Temp`, win + `\ServiceProfiles\LocalService\AppData\Local\Temp`, win + `\ServiceProfiles\NetworkService\AppData\Local\Temp`}},
		{ID: "win_temp", Name: "系统临时文件", Desc: "C:\\Windows\\Temp、SystemTemp，装驱动/更新留下的残留", Group: "safe", Admin: true, Default: true, Kind: "files",
			Paths: []string{win + `\Temp`, win + `\SystemTemp`}},
		{ID: "update_cache", Name: "Windows 更新缓存", Desc: "已下载的更新包与传递优化缓存，清理时短暂停止更新服务", Group: "safe", Risk: 1, Admin: true, Default: true, Kind: "op", Op: "winupdate",
			Paths: []string{win + `\SoftwareDistribution\Download`, win + `\SoftwareDistribution\DeliveryOptimization`, win + `\ServiceProfiles\NetworkService\AppData\Local\Microsoft\Windows\DeliveryOptimization\Cache`, win + `\SoftwareDistribution\DataStore\Logs`}},
		{ID: "recycle", Name: "回收站", Desc: "清空所有用户的回收站内容", Group: "safe", Risk: 1, Admin: true, Default: true, Kind: "op", Op: "recycle",
			Paths: []string{sys + `\$Recycle.Bin`}},
		{ID: "thumbs", Name: "缩略图 / 图标缓存", Desc: "thumbcache、iconcache 数据库，系统会自动重建", Group: "safe", Default: true, Kind: "files", Mode: "thumbs",
			Paths: []string{local + `\Microsoft\Windows\Explorer`}},
		{ID: "browser", Name: "浏览器缓存", Desc: "Chrome / Edge / 360 / QQ / 搜狗 / Firefox 的网页缓存", Group: "safe", Default: true, Kind: "files",
			Paths: browserPaths(local, roaming)},
		{ID: "crash", Name: "崩溃转储与错误报告", Desc: "WER 报告、CrashDumps、MEMORY.DMP、Minidump", Group: "safe", Admin: true, Default: true, Kind: "files",
			Paths: []string{pd + `\Microsoft\Windows\WER\ReportArchive`, pd + `\Microsoft\Windows\WER\ReportQueue`, local + `\CrashDumps`, local + `\Microsoft\Windows\WER\ReportArchive`, local + `\Microsoft\Windows\WER\ReportQueue`, win + `\MEMORY.DMP`, win + `\Minidump`}},
		{ID: "syslog", Name: "系统与升级日志", Desc: "Windows\\Logs、Panther 升级日志、CBS/DISM 日志", Group: "safe", Risk: 1, Admin: true, Default: false, Kind: "files",
			Paths: []string{win + `\Logs\CBS`, win + `\Logs\DISM`, win + `\Logs\WindowsUpdate`, win + `\Panther`, win + `\inf\setupapi.dev.log`}},
		{ID: "uwp", Name: "商店应用缓存", Desc: "UWP / 商店应用的 LocalCache、TempState 等缓存", Group: "safe", Default: true, Kind: "files",
			Paths: []string{local + `\Packages\*\LocalCache`, local + `\Packages\*\TempState`, local + `\Packages\*\AC\Temp`, local + `\Packages\*\AC\INetCache`}},
		{ID: "gpu", Name: "显卡着色器缓存", Desc: "NVIDIA / AMD / Intel 的 DX、GL 着色器缓存", Group: "safe", Default: true, Kind: "files",
			Paths: []string{local + `\NVIDIA\DXCache`, local + `\NVIDIA\GLCache`, local + `\NVIDIA Corporation\NV_Cache`, local + `\D3DSCache`, local + `\AMD\DxCache`, local + `\AMD\DxcCache`, local + `\AMD\GLCache`, local + `\Intel\ShaderCache`}},
		{ID: "prefetch", Name: "预读取文件", Desc: "Prefetch 预读缓存，清理后首次启动略慢", Group: "safe", Risk: 1, Admin: true, Default: false, Kind: "files",
			Paths: []string{win + `\Prefetch`}},
		{ID: "app_cache", Name: "应用缓存（Teams/Discord 等）", Desc: "常见桌面应用缓存，不影响聊天记录与账号", Group: "safe", Risk: 1, Default: false, Kind: "files",
			Paths: appPaths(local, roaming)},

		{ID: "winold", Name: "旧系统与升级残留", Desc: "Windows.old、$WINDOWS.~BT 等升级残留，常占 10GB 以上，删除需接管权限", Group: "adv", Risk: 2, Admin: true, Kind: "op", Op: "winold",
			Paths: []string{sys + `\Windows.old`, sys + `\$WINDOWS.~BT`, sys + `\$WINDOWS.~WS`, sys + `\$SysReset`, sys + `\$GetCurrent`}},
		{ID: "dism", Name: "WinSxS 组件库深度清理", Desc: "DISM /ResetBase 压缩组件存储，通常释放 1-5GB；执行后无法卸载已安装更新", Group: "adv", Risk: 2, Admin: true, Kind: "op", Op: "dism"},
		{ID: "shadows", Name: "系统还原点 / 卷影副本", Desc: "删除所有还原点与卷影副本，释放量按实际计算", Group: "adv", Risk: 2, Admin: true, Kind: "op", Op: "shadows"},
		{ID: "hiber", Name: "休眠文件 hiberfil.sys", Desc: "关闭休眠并删除休眠文件，会同时关闭快速启动", Group: "adv", Risk: 1, Admin: true, Kind: "op", Op: "hiber",
			Paths: []string{sys + `\hiberfil.sys`}},
		{ID: "pkgcache", Name: "安装包缓存 Package Cache", Desc: "VS / VC++ 等安装缓存，可释放数 GB；个别程序修复安装时需重新下载", Group: "adv", Risk: 1, Admin: true, Kind: "files",
			Paths: []string{pd + `\Package Cache`}},
		{ID: "driver_cache", Name: "驱动安装包缓存", Desc: "NVIDIA / AMD 下载并解压的驱动安装包，装完显卡驱动后可直接删除", Group: "safe", Risk: 1, Admin: true, Default: false, Kind: "files",
			Paths: []string{pd + `\NVIDIA Corporation\NVIDIA App\UpdateFramework\ota-artifacts`, pd + `\NVIDIA Corporation\Downloader`, sys + `\NVIDIA`, sys + `\AMD`}},
		{ID: "devcache", Name: "开发工具缓存", Desc: "npm / pnpm / yarn / pip / Go / NuGet / Electron 缓存，下次构建会重新下载", Group: "adv", Risk: 1, Default: false, Kind: "files",
			Paths: []string{local + `\npm-cache`, roaming + `\npm-cache`, local + `\pnpm\store`, local + `\Yarn\Cache`, local + `\pip\Cache`, local + `\go-build`, local + `\NuGet\v3-cache`, local + `\NuGet\plugins-cache`, local + `\electron\Cache`, local + `\electron-builder\Cache`, up + `\go\pkg\mod\cache`, local + `\Temp\go-build*`}},

		{ID: "docker", Name: "Docker / WSL 虚拟磁盘", Desc: "虚拟磁盘极大，建议用 docker system prune、wsl --manage 收缩，工具只统计不删除", Group: "view", Risk: 2, Kind: "report",
			Paths: []string{local + `\Docker`, local + `\Packages\*\LocalState\ext4.vhdx`, local + `\Docker\wsl\*`}},
		{ID: "im", Name: "微信 / QQ 文件", Desc: "聊天文件与图片属于个人数据，只统计不删除，可点“定位”自行整理", Group: "view", Kind: "report",
			Paths: []string{up + `\Documents\WeChat Files`, up + `\Documents\xwechat_files`, up + `\Documents\Tencent Files`, up + `\Documents\WXWork`}},
	}
}
