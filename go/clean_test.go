package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestEnvExpandKeepsDollarDirs(t *testing.T) {
	os.Setenv("CCLEAR_TESTVAR", "VAL")
	cases := map[string]string{
		`C:\$Recycle.Bin`:                 `C:\$Recycle.Bin`,
		`C:\$WINDOWS.~BT`:                 `C:\$WINDOWS.~BT`,
		`%CCLEAR_TESTVAR%\x`:              `VAL\x`,
		`${CCLEAR_TESTVAR}\y`:             `VAL\y`,
		`C:\Windows\SoftwareDistribution`: `C:\Windows\SoftwareDistribution`,
	}
	for in, want := range cases {
		if got := envExpand(in); got != want {
			t.Errorf("envExpand(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestAnalyzeEmitsDirFlag 校验空间分析结果带 dir 标记，否则前端无法点击下钻
func TestAnalyzeEmitsDirFlag(t *testing.T) {
	root := t.TempDir()
	sub := filepath.Join(root, "big")
	if err := os.MkdirAll(filepath.Join(sub, "inner"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "inner", "a.bin"), make([]byte, 4096), 0o644); err != nil {
		t.Fatal(err)
	}

	var done map[string]any
	analyzeDrive(root, func(v map[string]any) {
		if v["type"] == "done" {
			done = v
		}
	})
	if done == nil {
		t.Fatal("没有收到 done 事件")
	}

	check := func(key string) {
		list, ok := done[key].([]DirSize)
		if !ok || len(list) == 0 {
			t.Fatalf("%s 为空", key)
		}
		anyDir := false
		for _, d := range list {
			if d.Dir {
				anyDir = true
				if !filepath.IsAbs(d.Path) {
					t.Errorf("%s 里的目录路径不是绝对路径：%q", key, d.Path)
				}
				if _, err := os.Stat(d.Path); err != nil {
					t.Errorf("%s 里的目录不存在：%q", key, d.Path)
				}
			}
		}
		if !anyDir {
			t.Errorf("%s 里没有任何 dir=true 的条目：%+v", key, list)
		}
	}
	check("root")
	check("top")
}

func TestIsDangerousRoot(t *testing.T) {
	bad := []string{`C:\`, `c:\Windows`, `C:\Users`, `C:\Users\Administrator`, `C:\Program Files`}
	for _, p := range bad {
		if !isDangerousRoot(p) {
			t.Errorf("%q 应被判为危险根目录", p)
		}
	}
	good := []string{`C:\Windows\Temp`, `C:\Users\Administrator\AppData\Local\Temp`, `C:\ProgramData\Package Cache`}
	for _, p := range good {
		if isDangerousRoot(p) {
			t.Errorf("%q 不应被判为危险根目录", p)
		}
	}
}

func TestResolvePathsDedupesNested(t *testing.T) {
	base := t.TempDir()
	sub := filepath.Join(base, "Cache")
	_ = os.MkdirAll(filepath.Join(sub, "Cache_Data"), 0o755)
	got := resolvePaths([]string{base + `\*`, sub, filepath.Join(sub, "Cache_Data")})
	if len(got) != 1 || got[0] != sub {
		t.Fatalf("嵌套子路径应合并为 %q，实际 %v", sub, got)
	}
}

func TestScanAndCleanFiles(t *testing.T) {
	base := t.TempDir()
	files := map[string]int{
		"a.tmp":          1024,
		"b.tmp":          2048,
		"sub/c.tmp":      4096,
		"sub/deep/d.log": 512,
	}
	for name, size := range files {
		p := filepath.Join(base, filepath.FromSlash(name))
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, make([]byte, size), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// 只读文件也应能删除
	ro := filepath.Join(base, "readonly.tmp")
	_ = os.WriteFile(ro, make([]byte, 100), 0o444)

	cat := &Category{ID: "t", Name: "测试", Kind: "files", Paths: []string{base}}
	res := scanCat(cat, nil)
	wantSize := int64(1024 + 2048 + 4096 + 512 + 100)
	if res.Size != wantSize {
		t.Fatalf("扫描大小 = %d, want %d", res.Size, wantSize)
	}
	if res.Count != 5 {
		t.Fatalf("扫描文件数 = %d, want 5", res.Count)
	}

	emit := func(CleanEvent) {}
	freed, count, skipped := cleanFiles(cat, nil, emit)
	if freed != wantSize || count != 5 || skipped != 0 {
		t.Fatalf("清理结果 freed=%d count=%d skipped=%d, want %d/5/0", freed, count, skipped, wantSize)
	}
	if _, err := os.Lstat(base); err != nil {
		t.Fatalf("根目录不应被删除: %v", err)
	}
	if res2 := scanCat(cat, nil); res2.Size != 0 || res2.Count != 0 {
		t.Fatalf("清理后仍有残留: %+v", res2)
	}
}

func TestCleanRespectsExclusion(t *testing.T) {
	base := t.TempDir()
	keepDir := filepath.Join(base, "keep")
	_ = os.MkdirAll(keepDir, 0o755)
	_ = os.WriteFile(filepath.Join(keepDir, "x.tmp"), make([]byte, 10), 0o644)
	_ = os.WriteFile(filepath.Join(base, "y.tmp"), make([]byte, 10), 0o644)

	cat := &Category{ID: "t", Kind: "files", Paths: []string{base}}
	freed, count, _ := cleanFiles(cat, []string{keepDir}, func(CleanEvent) {})
	if freed != 10 || count != 1 {
		t.Fatalf("排除目录未生效：freed=%d count=%d", freed, count)
	}
	if _, err := os.Lstat(filepath.Join(keepDir, "x.tmp")); err != nil {
		t.Fatal("排除目录下的文件被删除了")
	}
}

func TestScanCatUnknownOp(t *testing.T) {
	res := scanCat(&Category{ID: "dism", Kind: "op", Op: "dism"}, nil)
	if !res.Unknown || !res.Available {
		t.Fatalf("未知大小的特殊操作应标记 unknown: %+v", res)
	}
}

func TestRemoveTree(t *testing.T) {
	base := t.TempDir()
	deep := filepath.Join(base, "a", "b", "c")
	_ = os.MkdirAll(deep, 0o755)
	_ = os.WriteFile(filepath.Join(deep, "f.bin"), make([]byte, 32), 0o644)
	if err := removeTree(filepath.Join(base, "a"), func(CleanEvent) {}); err != nil {
		t.Fatalf("removeTree 失败: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(base, "a")); err == nil {
		t.Fatal("目录应已删除")
	}
}

func TestHumanBytes(t *testing.T) {
	if got := humanBytes(1536); got != "1.50 KB" {
		t.Errorf("humanBytes(1536) = %q", got)
	}
	if got := humanBytes(0); got != "0 B" {
		t.Errorf("humanBytes(0) = %q", got)
	}
}
