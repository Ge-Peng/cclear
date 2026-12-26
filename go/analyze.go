package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type DirSize struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
	Dir  bool   `json:"dir"`
}

type BigFile struct {
	Path  string `json:"path"`
	Size  int64  `json:"size"`
	MTime int64  `json:"mtime"`
}

const bigFileThreshold = 100 << 20 // 100MB
const bigFileKeep = 400

// rootFilesKey 根目录散落文件的合成条目名（不是真实目录）
const rootFilesKey = "(根目录散落文件)"

type analyzer struct {
	root  string
	mu    sync.Mutex
	d1    map[string]int64
	d2    map[string]int64
	big   []BigFile
	files atomic.Int64
	bytes atomic.Int64
}

func (a *analyzer) addDir1(p string, size int64) {
	a.mu.Lock()
	a.d1[p] += size
	a.mu.Unlock()
}

func (a *analyzer) walkShard(root string) {
	key := filepath.Base(root)
	var l1 int64
	l2 := map[string]int64{}
	var big []BigFile
	var files int64
	var bytes int64

	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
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
		info, err := d.Info()
		if err != nil {
			return nil
		}
		size := info.Size()
		l1 += size
		files++
		bytes += size

		rest := strings.TrimPrefix(p, root)
		rest = strings.TrimPrefix(rest, string(os.PathSeparator))
		if rest != p && rest != "" {
			sub := rest
			if i := strings.IndexAny(sub, `\/`); i >= 0 {
				sub = sub[:i]
			}
			l2[key+`\`+sub] += size
		}

		if size >= bigFileThreshold && len(big) < bigFileKeep*2 {
			big = append(big, BigFile{Path: p, Size: size, MTime: info.ModTime().Unix()})
		}
		return nil
	})

	a.files.Add(files)
	a.bytes.Add(bytes)

	a.mu.Lock()
	a.d1[key] += l1
	for k, v := range l2 {
		a.d2[k] += v
	}
	a.big = append(a.big, big...)
	a.mu.Unlock()
}

// dirStats 递归统计目录大小与文件数
func dirStats(root string) (int64, int64) {
	var size, count int64
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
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
		if info, err := d.Info(); err == nil {
			size += info.Size()
			count++
		}
		return nil
	})
	return size, count
}

type lsItem struct {
	Name  string `json:"name"`
	Path  string `json:"path"`
	Size  int64  `json:"size"`
	Dir   bool   `json:"dir"`
	Count int64  `json:"count"`
}

// listDir 列出一级子项占用（每个子目录递归统计）
func listDir(root string) ([]lsItem, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	items := make([]lsItem, len(entries))
	sem := make(chan struct{}, 8)
	var wg sync.WaitGroup
	for i, e := range entries {
		p := filepath.Join(root, e.Name())
		it := lsItem{Name: e.Name(), Path: p}
		if e.IsDir() {
			it.Dir = true
		} else if info, err := e.Info(); err == nil {
			it.Size = info.Size()
			it.Count = 1
		}
		items[i] = it
		if !it.Dir {
			continue
		}
		wg.Add(1)
		go func(idx int, path string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			size, count := dirStats(path)
			items[idx].Size = size
			items[idx].Count = count
		}(i, p)
	}
	wg.Wait()

	sort.Slice(items, func(i, j int) bool { return items[i].Size > items[j].Size })
	if len(items) > 300 {
		items = items[:300]
	}
	return items, nil
}

// analyzeDrive 全盘扫描，返回目录占用与大文件
func analyzeDrive(root string, emit func(map[string]any)) {
	a := &analyzer{root: root, d1: map[string]int64{}, d2: map[string]int64{}}
	entries, err := os.ReadDir(root)
	if err != nil {
		emit(map[string]any{"type": "error", "error": err.Error()})
		return
	}

	start := time.Now()
	stop := make(chan struct{})
	var wg sync.WaitGroup

	go func() {
		t := time.NewTicker(500 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				emit(map[string]any{
					"type":  "progress",
					"files": a.files.Load(),
					"bytes": a.bytes.Load(),
					"took":  time.Since(start).Milliseconds(),
				})
			}
		}
	}()

	sem := make(chan struct{}, 10)
	var rootFiles int64
	for _, e := range entries {
		p := filepath.Join(root, e.Name())
		if !e.IsDir() {
			if e.Type().IsRegular() {
				if info, err := e.Info(); err == nil {
					rootFiles += info.Size()
				}
			}
			continue
		}
		if e.Type()&fs.ModeSymlink != 0 {
			continue
		}
		wg.Add(1)
		go func(p string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			a.walkShard(p)
		}(p)
	}
	wg.Wait()
	close(stop)

	a.mu.Lock()
	if rootFiles > 0 {
		a.d1[rootFilesKey] += rootFiles
	}
	d1list := make([]DirSize, 0, len(a.d1))
	for k, v := range a.d1 {
		if k == rootFilesKey {
			// 根目录下散落的文件，不是目录，不能下钻也不能定位
			d1list = append(d1list, DirSize{Path: rootFilesKey, Size: v, Dir: false})
			continue
		}
		// k 只是一级目录名（如 Windows），必须补回盘符与路径，否则前端拿到的是相对路径
		d1list = append(d1list, DirSize{Path: filepath.Join(root, k), Size: v, Dir: true})
	}
	d2list := make([]DirSize, 0, len(a.d2))
	for k, v := range a.d2 {
		d2list = append(d2list, DirSize{Path: filepath.Join(root, k), Size: v, Dir: true})
	}
	big := a.big
	a.mu.Unlock()

	sort.Slice(d1list, func(i, j int) bool { return d1list[i].Size > d1list[j].Size })
	sort.Slice(d2list, func(i, j int) bool { return d2list[i].Size > d2list[j].Size })
	sort.Slice(big, func(i, j int) bool { return big[i].Size > big[j].Size })
	if len(big) > bigFileKeep {
		big = big[:bigFileKeep]
	}

	total, free, _ := diskInfo(root)
	emit(map[string]any{
		"type":  "done",
		"top":   d2list,
		"root":  d1list,
		"big":   big,
		"files": a.files.Load(),
		"bytes": a.bytes.Load(),
		"took":  time.Since(start).Milliseconds(),
		"disk":  map[string]any{"total": total, "free": free},
	})
}
