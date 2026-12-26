# Cclear

**An easy tool for Windows that cleans up your C drive.**

Cclear is a lightweight, free and open-source disk cleaner written in Go and shipped as a single
portable exe — no installer, no runtime, no background service, no telemetry. Double-click to run;
close the window and the process is gone.

- Repository: <https://github.com/Ge-Peng/cclear>
- License: GNU General Public License v3.0 — free to use, modify and redistribute; any binary you distribute must come with the full source under the same license.

---

**一个轻量、免费开源的 C 盘清理工具。**

Go 编写的单文件绿色程序，双击即用，无需安装 Node / Python / .NET 运行时。
关掉窗口，进程几秒内自己走干净；删除 exe 即完全卸载。

- 仓库：<https://github.com/Ge-Peng/cclear>
- 可执行文件：`Cclear.exe`（约 7 MB，Windows 10/11 x64）
- 双击运行后会请求一次管理员权限（UAC），同意后才能清理系统级垃圾；拒绝也能用，只是系统类项目会被跳过
- **界面在自己的应用窗口里打开**（Edge/Chrome 的 `--app` 无地址栏窗口，独立配置目录 `%LOCALAPPDATA%\CClearGo\uiprofile`），不再混进你日常浏览器的标签页；关掉这个窗口就是退出程序（约 6 秒后进程结束）
- 页面本身仍是本机回环地址 + 随机端口 + 随机令牌，不监听外网

## What it does / 功能一览

- Clean 21 categories of junk, including the DISM component store, Windows.old, hibernation file and restore points.
- Analyze the whole drive and show where the space actually went.
- List files over 100 MB for one-click deletion (system paths are blocked by default).
- Repair broken app entries in Settings → Apps whose install path no longer exists, with an automatic `.reg` backup before deletion.
- Manage right-click context menus, including switching between the Windows 11 menu and the classic menu.

对应的中文说明见下文「四块功能」与「辅助功能怎么用」两节。

## 界面为什么不是浏览器标签页

界面本质还是一个本地网页（纯标准库 `go:embed` 内嵌，无外部依赖），但用 Edge/Chrome 的**应用窗口模式**打开：

```
msedge.exe --app=http://127.0.0.1:<端口>/?token=<令牌>
           --user-data-dir=%LOCALAPPDATA%\CClearGo\uiprofile
           --window-size=1280,900 --no-first-run --no-default-browser-check
```

效果：只有一条标题栏 + 最小化/最大化/关闭，没有地址栏、没有标签页、没有书签栏，任务栏图标独立，和普通桌面软件没区别。

配套行为：

- 窗口已存在时再次双击 exe，会把这个窗口提到前台，不会再开第二个
- 关窗口时页面用 `navigator.sendBeacon` 通知服务端，6 秒内没有新心跳就退出进程（刷新页面会重新心跳，不会误退）
- 找不到 Edge/Chrome 时自动退回系统默认浏览器打开
- 想用普通浏览器调试：设环境变量 `CCLEAR_NO_BROWSER=1` 启动，然后自己访问 `instance.json` 里的地址

不引入 WebView2/Fyne 是因为本项目坚持「纯标准库 + 无联网依赖」，WebView2 需要额外 SDK 绑定，Fyne 需要拉第三方模块；用系统自带浏览器的 app 模式是零依赖方案里最像原生窗口的。

## 为什么比旧版效果明显

旧版（server.js）只删 `%TEMP%`、`Windows\Temp`、更新下载缓存、缩略图、回收站、浏览器缓存、WER，而且多半是普通权限跑，实际到手往往几百 MB。

这一版换了三条思路：

| 维度 | 旧版 | Go 版 |
| --- | --- | --- |
| 权限 | 普通权限，大量文件跳过 | 启动自动提权，失败可手动「提权」 |
| 覆盖范围 | 7 类文件缓存 | 21 类：系统/浏览器/商店应用/显卡着色器/驱动包/日志/转储/休眠/还原点/WinSxS/旧系统残留… |
| 系统级大件 | 不碰 | DISM 组件清理、Windows.old、休眠文件、卷影副本、Package Cache |
| 看不到的地方 | 无 | 全盘空间分析（可逐层下钻）+ 100MB 以上大文件清单 |
| 结果核算 | 统计删除量 | 每项用「清理前后实际占用/可用空间」核算，并显示本次释放总量 |

## 四块功能

1. **垃圾清理**：扫描 → 勾选 → 清理。默认只勾安全项；「一键深度清理」会跑完所有「安全清理」组（含驱动包缓存、应用缓存、Prefetch、系统日志）。
2. **空间分析**：遍历整个 C 盘（约 140 万文件 / 30 秒），给出根目录与二级目录占用排行，点路径可以继续往下钻，直接看到 85 GB 到底在哪。
3. **大文件**：列出 100MB 以上文件，勾选后可直接删除（会二次确认，不进回收站）。
4. **辅助功能**：管理右键菜单、清理应用列表残留、切换 Win11 右键菜单样式、还原注册表备份。

## 辅助功能怎么用

### 1）管理右键菜单

扫描 `HKCR` 下的经典菜单注册点：`*\shell`、`*\shellex\ContextMenuHandlers`、`Directory`、`Directory\Background`、`Folder`、`Drive`、`AllFilesystemObjects`、`DesktopBackground`（各含 `shell` 与 `shellex` 两种）。

每一项都会判定状态：

| 状态 | 含义 |
| --- | --- |
| 失效 | 菜单项的 exe/dll 已经不在了（软件卸载后没清干净），这类也会拖慢右键弹出速度 |
| 可疑 | 找不到执行命令，或委托的处理器查不到实现 |
| 正常 | 实现文件存在 |

删除逻辑：先 `reg export` 备份到 `%LOCALAPPDATA%\CClearGo\backup\时间戳-序号-名字.reg`，成功才 `reg delete`；备份失败就中止该项，不会出现「删了没备份」。标「系统自带」的（open/find/cmd/print/固定到开始菜单等）排在最后，删除前请确认。

删除后菜单不会立刻变化，点「其他维护 → 重启资源管理器」即可生效。

### 2）删除应用列表里已不存在的应用

扫描三处卸载信息：`HKLM\...\Uninstall`、`HKLM\WOW6432Node\...\Uninstall`、`HKCU\...\Uninstall`，也就是「设置 → 应用」和「控制面板 → 程序和功能」显示的那份列表。

会自动跳过补丁项（`SystemComponent=1`、有 `ParentKeyName`、`ReleaseType` 含 Update/Hotfix），然后按 `UninstallString` 里的 exe 与 `InstallLocation` 判断：

- 两者都不存在 → **失效**（软件已卸载/所在盘符已移除，只剩条目）
- 只缺其中一个 → **可疑**
- MSI 安装（`WindowsInstaller=1`）→ 交给 Windows Installer 自理，不判失效

「只看失效」默认勾上，点「清理全部失效项」一次删完，同样先备份可还原。**只删注册表条目，不删任何程序文件。**

### 3）其他维护

- **Win11 右键菜单样式**：写入/删除 `HKCU\Software\Classes\CLSID\{86ca1aa0-...}` 在经典（展开式）与新式之间切换，切换后需重启资源管理器
- **重启资源管理器**：`taskkill /f /im explorer.exe` 后重新拉起，桌面任务栏闪一下，已打开窗口不受影响
- **注册表备份**：列出 backup 目录下所有 .reg，点「还原」用 `reg import` 写回

### 安全边界（辅助功能）

- 删除只允许两个范围：`SOFTWARE\Classes\*`（右键菜单）与 `SOFTWARE\{WOW6432Node\}Microsoft\Windows\CurrentVersion\Uninstall\*`（应用列表），其他键一律拒绝
- 注册表根只认 HKLM / HKCU；HKLM 项需要管理员权限，否则明确报「需要管理员权限」而不是静默失败
- 每项删除独立备份、独立报错，一项失败不影响其他项

## 清理项与风险

安全清理（默认勾选，删的都是可再生成的缓存）：

- 用户临时文件、系统临时文件、Windows 更新缓存、回收站、缩略图/图标缓存、浏览器缓存（Chrome/Edge/360/QQ/搜狗/Firefox）、崩溃转储与错误报告、商店应用缓存、显卡着色器缓存
- 驱动安装包缓存（NVIDIA/AMD 下载的驱动包）、系统与升级日志、预读取文件、应用缓存（Teams/Discord/Slack/Spotify/Adobe/VSCode）

进阶清理（默认不勾，副作用写在说明里）：

- 旧系统与升级残留 `Windows.old`、`$WINDOWS.~BT`（需要接管权限，常占 10GB 以上）
- WinSxS 组件库清理（DISM `/ResetBase`，1-5 分钟；**之后无法卸载已安装的更新**）
- 系统还原点 / 卷影副本（删除所有还原点）
- 休眠文件 `hiberfil.sys`（会同时关闭快速启动）
- 安装包缓存 `Package Cache`（个别程序修复安装时需重新下载）
- 开发工具缓存（npm/pnpm/yarn/pip/Go/NuGet/Electron）

仅查看（只统计，不删除）：

- Docker / WSL 虚拟磁盘、微信 / QQ 聊天文件——这类是个人数据，工具只显示占用并支持「定位」，清理请用官方方式（`docker system prune`、`wsl --manage` 收缩、微信设置里清理缓存）

## 安全边界

- 所有可删路径都是代码里写死的白名单，不扫描、不动用户目录以外的内容
- 遍历时跳过符号链接/目录交接点，不会顺着链子删到别的地方
- 解析路径时拒绝盘符根目录、`C:\Windows`、`C:\Users`、`C:\Users\<用户>`、`C:\Program Files` 等危险根
- 大文件删除额外拦截 `System32`、`SysWOW64`、`WinSxS` 等系统目录和白名单系统文件（`pagefile.sys`、`bootmgr` 等）
- 支持「排除目录」：每行一个路径，扫描、清理、大文件列表都会跳过
- 被占用的文件（浏览器开着、服务占用）自动跳过并计数，不会报错中断

## 数据位置

- 设置（排除目录）、日志、单实例标记：`%LOCALAPPDATA%\CClearGo\`
  - `settings.json`、`cclear.log`、`instance.json`
  - `backup\*.reg`：辅助功能删除时的注册表备份，删掉即丢弃还原点
  - `uiprofile\`：应用窗口专用的浏览器配置目录，删掉只会丢窗口记忆（大小/缩放）
- 程序自身不写注册表、不装服务，删除 exe 即完全卸载（辅助功能里的开关是你主动点的例外）

## 自己编译

需要 Go 1.22+（本机 1.27.4），源码在 `go/` 目录，纯标准库、无第三方依赖：

```powershell
cd H:\工具\Cclear\go
go test ./...
go build -trimpath -ldflags "-H windowsgui -s -w" -o ..\Cclear.exe .
```

`build.ps1` 封装了同样的命令。

## 已知限制

- 程序未做代码签名，首次运行可能触发 SmartScreen「更多信息 → 仍要运行」
- 缩略图缓存被资源管理器占用时只能删掉一部分，重启资源管理器后再次清理可删干净
- 加固过的系统盘（BitLocker + 权限收紧）下，`Windows.old` 的 takeown 可能仍然失败，会如实报错
- WinSxS 清理走的是 DISM 官方命令，耗时较长，界面会一直显示进行中
- 右键菜单只覆盖经典（注册表）菜单项；Win11 新式菜单里由打包应用（`PackagedCom`）注册的项能识别但不能删，需要走应用自身设置
- 应用列表的「失效」按卸载程序与安装目录是否存在判断，个别软件把卸载器放在临时目录会误判为失效，删前看下命令行再确认

## 更新记录

### v1.1.0

- **新增：下钻也显示运行耗时和日志**。点进一个目录统计时，列表区显示「正在统计 C:\xxx … 已用 3.7s」，每 0.1 秒刷新一次；完成后标题行给出「项数 · 合计大小 · 统计耗时」，状态条给出「下钻完成：路径 · N 项 · 统计耗时 X.XXs」，日志面板同步写入发起与完成记录（命中缓存也会写明）。
- 后端 `/api/ls` 返回真实服务端统计耗时（`took`，毫秒）与合计大小（`total`），前端显示的是服务端真正花的时间，不是网络往返的估算。
- 实测参考：`C:\Users\Administrator` 121 项 / 80.55 GB / 25.4s，`C:\Windows\WinSxS` 300 项 / 5.32 GB / 18.2s——这类大目录以前只有一句「正在统计…」，看不出是不是卡住了。

### v1.0.2

- **修复：分析结果里的路径是相对的，导致下钻与定位报 400**。一级目录此前只存了目录名（`Windows`、`Users`），前端拿去请求 `/api/ls` 时 `Lstat` 找不到，因为它是相对当前工作目录解析的。现在统一用 `filepath.Join(root, k)` 补成绝对路径；`/api/ls` 与 `/api/reveal` 也加了兜底：收到相对路径时自动拼上系统盘。
- 报错信息带上具体路径（`目录不存在：C:\xxx`），不再只说「目录不存在」。
- 根目录散落文件那一行是合成条目，不是真目录，已去掉它的下钻与「定位」按钮。

### v1.0.1

- **修复：空间分析无法下钻**。分析结果里补上 `dir` 标记（此前只有「路径 + 大小」，前端拿不到目录类型，路径点不动），一级、二级目录以及根目录行现在都能点击进入下一级；整行可点，只点在按钮/复选框上不触发。
- **修复：「定位」会打开浏览器**。原来走 `ShellExecute("open", path)`，系统偶尔把路径当 URL 交给默认浏览器；改为直接调用 `explorer.exe`——目录直接进入，文件用 `/select,` 打开所在目录并选中。
- **新增：exe 图标**。几何绘制的多尺寸 ICO（16/24/32/48/64/128/256），构建后用 `patch-exe.ps1` 通过 Win32 `UpdateResource` 写入，不依赖 windres / rsrc 等外部工具；同时更新了界面 favicon，任务栏窗口图标与 exe 保持一致。

## 源码结构

| 文件 | 作用 |
| --- | --- |
| `main.go` | 路由、SSE 进度推送、单实例、UAC 提权、启动应用窗口 |
| `scan.go` | 21 类清理项的扫描与体积核算 |
| `clean.go` | 清理执行、可删白名单与危险路径拦截 |
| `analyze.go` | 全盘空间分析、100MB 以上大文件清单 |
| `assist.go`、`regwin.go` | 辅助功能：右键菜单、应用列表残留、注册表备份与还原 |
| `appwin.go`、`syswin.go` | 应用窗口的查找/聚焦/关闭、系统调用、资源管理器定位 |
| `cclear.ico`、`make-icon.ps1` | 图标及其生成脚本（纯 System.Drawing 几何绘制） |
| `patch-exe.ps1` | 构建后把图标写入 exe 的资源段 |
| `clean_test.go` | 单元测试 |

## License

GNU General Public License v3.0 © 2026 TinyCat · <https://github.com/Ge-Peng/cclear>

**可以做的事**：自由使用、修改、再分发，也可以收费分发（GPL 从不禁止卖钱），个人和企业都能用。

**分发时的义务**：只要你把程序（改过或没改过）交给别人，就必须一并提供**完整源码**，
继续使用 GPLv3，保留版权声明，并在修改过的文件里注明改动与日期。

**这意味着什么**：本项目不能被并入闭源产品——一旦分发，衍生作品必须同样开源。
这是选择 GPL 的代价，也是它的目的：谁都可以用，但没人能把公共成果圈起来变成自己的私有工具。

GPLv3 第 7 条不授予商标使用权：`iycbl`、`Cclear`、`一轻` 这些名称与标识不随代码一起授权，
只能在合理描述来源时提及。二次分发请换用自己的名字，不要暗示与本项目存在官方关联。

程序按「原样」提供，不附带任何担保（GPLv3 §15–17）；清理工具涉及文件删除，请自行确认后再操作。

完整协议文本见仓库根目录 `LICENSE`。
