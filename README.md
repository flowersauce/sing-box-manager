# sing-box-manager

SBM 是面向 Linux 系统级 systemd 的轻量级 sing-box 命令行管理器。它使用用户安装的 sing-box 核心，管理系统级 sing-box.service，按需运行。打开或退出 SBM 都不会改变代理的运行状态。

项目定位、命令边界、终端交互约定及验收交接见 [设计指南](DESIGN.md)。

## 开始使用

使用 Go 1.25 或更新版本在仓库根目录构建。1.25 是最低版本要求；实际使用系统中的 Go 编译器，新版本 Go 可以直接使用。

```sh
# Arch Linux
go build -trimpath -o ./dist/sbm ./cmd/sbm
./dist/sbm init
```

以下示例用 `sbm` 表示构建好的程序。交互提示使用方向键移动、Enter 确认、Esc 取消。

常规界面使用终端的标准 ANSI 主题色。流量图在真彩色终端使用固定的 OneDark 渐变，低色深终端使用对应的降级配色。设置 `NO_COLOR=1` 可关闭配色。重定向和 JSON 输出使用纯文本。

### 显示语言

运行 `sbm settings language`，可在「跟随系统」「简体中文」和「English」中选择。设置按用户保存，首次接入前即可使用。脚本也可以直接指定语言。

```sh
sbm settings language en
sbm settings language zh-CN
sbm settings language auto
sbm settings language --json
```

默认跟随系统，按 `LC_ALL`、`LC_MESSAGES`、`LANG` 的顺序取第一个非空值。中文区域使用简体中文，英文、`C` 和暂未支持的区域使用英文。偏好保存在 `$XDG_CONFIG_HOME/sbm/settings.json`，默认是 `~/.config/sbm/settings.json`。

### Arch Linux 安装和卸载

Arch 包提供 `x86_64` 和 `aarch64` 两种构建。从 [GitHub Releases](https://github.com/flowersauce/sing-box-manager/releases) 下载与 `uname -m` 一致的包，用 `sudo pacman -U <包文件>` 安装。

仓库根目录的 `PKGBUILD` 下载固定版本源码并校验 SHA-256，适用于独立的 makepkg / AUR 构建。使用普通用户运行：

```sh
makepkg -si
```

构建当前工作区的修改时，使用以下脚本。它将当前代码打包为临时源码快照，复用同一份配方，默认将包输出到 `dist/`。

```sh
bash scripts/build-arch-package.sh
```

发布及 AUR 维护流程见 [打包说明](packaging/README.md)。

安装后运行 `sbm init` 接入服务。发行包依赖 `sing-box>=1.14`，使用 yay 或 `makepkg -si` 安装时会一并处理缺少的核心包。核心需要支持原生 API；手动用 Go 构建 SBM 时也需自行准备核心。

用 `sudo pacman -R sing-box-manager` 卸载。对于原有单元，卸载钩子校验原配置，移除启动覆盖并恢复原配置入口。运行中的服务会短暂重启，并通过原入口验证连通性。停止的服务保持停止。对于 SBM 创建的单元，卸载时关闭自启、停止服务并移除单元。升级保留当前接入。

收尾失败时 pacman 中止卸载，保留 SBM 供修复和重试。若存在未完成事务，先按提示运行 `sbm init --undo`；若运行中的原配置有多个可用入口，可用 `sbm init --undo --proxy URL` 明确指定恢复后的入口。卸载保留 `/etc/sbm/profiles/` 下的方案和订阅来源，以及用户目录中的绑定设置。重新安装并初始化后，可用 `sbm profile list` 查看保留的方案。

### 接入系统服务

`sbm init` 检查系统级 `sing-box.service`，已有标准单元时预览启动命令覆盖，缺失时预览完整单元。无法识别的同名单元会报告冲突。用户确认后才写入。以日常账户运行 `init`。以下示例假设服务的本机代理入口为 7890。

```sh
./dist/sbm init --service sing-box.service --preview
./dist/sbm init --service sing-box.service
./dist/sbm sing-box status
./dist/sbm sing-box node list
./dist/sbm init --undo --service sing-box.service --proxy socks5h://127.0.0.1:7890
```

首次接入时，交互确认默认取消。脚本使用 `--yes` 明确同意。非交互授权需要已有的 sudo 授权或管理员身份。应用前会在锁内重新核对预览。运行中的服务会短暂重启，然后通过指定代理请求 `--url`（默认 https://example.com/）。已停止的服务保持停止并标记为运行待验证。

当前用户已经绑定并接入该服务后，直接运行 `sbm init` 即可核对配置入口、服务状态和运行中的原生 API，一行显示结果。这个检查以当前用户权限执行。加上 `--proxy` 会同时验证代理连通性。需要查看完整接入信息时使用 `sbm init --preview`。

当前支持系统级、无已有 drop-in 和额外启动钩子、直接使用 `/绝对路径/sing-box -D 工作目录 -C 配置目录 run` 的单元。先检查完整配置，再写入专属的 `90-sbm.conf`。初始化通过核心的 merge 将原目录转为单文件方案，固定入口 `/etc/sbm/active` 指向活动方案。原始单元签名登记在 `/etc/sbm/systemd.json`；上游文件发生变化时，状态查询会提示核对。每台机器只接入一个系统目标。撤销会移除 SBM 的覆盖并重新加载原单元。

初始化会在首次修改前保存事务记录。普通错误触发回滚；若进程被强制终止，重新运行会提示使用同一单元的 `init --undo` 恢复事务开始前的状态。运行中服务的恢复同样使用 `--proxy` 验证。

### 原生 API

接入系统服务需要带有原生 API 的 sing-box 1.14 或更新版本。SBM 通过所选核心的 `merge` 和 `api group list` 读取有效配置并验证控制连接。提权操作只执行位于管理员控制路径中的客户端；其他安装位置使用系统的 `/usr/bin/sing-box` 客户端。已经设置的 API 沿用原地址及密钥。配置缺少接口时，预览会显示拟用的回环地址（从 9090 至 9189 选择可用端口）。确认后，SBM 生成独立的 `/etc/sbm/control.json`，用额外的 `-c` 参数随活动方案一起加载。原配置目录保留原样。

SBM 生成 32 字节随机密钥。片段允许服务组读取，通过 sudo 初始化时使用 `setfacl` 给发起初始化的用户只读权限（需要 `acl` 包和支持 ACL 的文件系统）。密钥不会写入预览、接入记录或命令行参数。撤销接入会删除 SBM 生成的片段。已停止的服务保持停止，随后通过 `sbm sing-box start` 启动时验证 API；没有选择组也是有效的认证结果。

### 首次创建服务

若系统还没有该单元，`sbm init` 使用已安装的 `/usr/bin/sing-box` 和原配置目录 `/etc/sing-box` 生成 `sing-box.service`。其他安装位置可用 `--bin` 和 `--config-dir` 指定。官方模板需要系统已有 `sing-box` 服务账户且可以读取配置。确认创建后保持停止和未启用自启，启动或启用自启分别使用 `sbm sing-box start` 和 `sbm sing-box autostart on`。

### 配置方案

首次接入时，SBM 从原配置目录生成一份完整的 config.json，作为本地文件方案导入，默认名为 `original`。重复运行 `sbm init` 验证当前接入。首次导入中断时，按提示先撤销，再重新初始化。运行 `sbm profile list` 可查看方案，✓ 标出当前活动项。

```sh
sbm profile import                 # 选择本地文件或远程链接
sbm profile import ./work.json --name work
sbm profile list
sbm profile select work
sbm profile select original
```

每次导入一份完整的 sing-box 配置，保存到 `/etc/sbm/profiles/<单元名>/<方案名>/config.json`。选“远程链接”后粘贴订阅链接即可，可直接核对输入的链接。默认名称取本地文件名或下载主机名，也可用 `--name` 命名。用 `sbm profile edit NAME` 修改名称，然后从本地文件和远程链接中选择来源。修改来源只更新记录，已导入的配置副本继续生效。

运行 `sbm profile update [NAME]` 从原来源更新。文件内容相同会提示“已是最新”。活动方案有变化时会确认重启，在新版仍含同名手动组和节点时恢复选择，并验证服务和原生 API。更新闲置方案仅校验并替换副本。新版移除已选节点时采用核心选出的节点。平时重启和跨方案切换由核心缓存恢复选择，使用同一缓存文件的方案可通过独立的 `experimental.cache_file.cache_id` 分别保存同名组的选择。

证书、规则集等外部资源仍须能从核心的工作目录或配置指定的绝对路径访问。导入以服务账户执行 `sing-box check`，同时核对原生 API 配置，成功后才保存副本。已存在的名称会提示冲突。导入和切换通过 sudo 写入系统目录，列出方案和重复选择当前项只需普通用户权限。

通过 `init` 生成的控制片段会随每个方案加载，此时导入的方案应省略重复的原生 API 服务。若接入时沿用了用户原有的 API，新方案缺少 API 时会在副本内继承当前的接口定义。自带 API 的新方案须沿用接入时的端点。

用 `sbm profile remove NAME` 删除闲置的导入方案。只有当前使用的方案需要先切走才能删除。

运行 `sbm profile select` 可以交互选择已导入的方案。切换使用本地副本。服务运行时，SBM 校验目标配置，重启后检查服务和原生 API。重启或本地验收失败时恢复原方案；服务已停止时，下次启动加载新方案。脚本可用 `--yes` 确认重启。事务中断后可运行 `sbm init --undo` 恢复。

需要验证代理连通性时，可运行 `sbm profile select home --check`。SBM 在方案生效后通过其本机代理入口请求 HTTPS 地址。可用 `--proxy` 指定入口，或用 `--url` 指定目标；单独使用其中任一选项也会发起探测。探测失败时命令返回非零，方案仍然生效，可用 `sbm sing-box node select` 更换节点。刷新运行中的活动方案可用 `sbm profile update home --check`。从 RC2 升级时，旧脚本应移除 `--previous-proxy`。远程来源下载失败时保留已有副本。

### 日常操作

直接运行 `sbm` 或 `sbm sing-box status` 查看同一份完整状态。运行中的服务通过原生 API 读取当前节点，按独立出站组逐行显示选择链，例如 `PROXY → 订阅组 → 日本 1`。API 暂时不可用时仍显示服务状态，停服时省略节点行。节点选择器支持直接键入关键词，Esc 取消。用 `sbm help profile edit` 查看单个动作的用法和示例。

| 命令 | 行为 |
|---|---|
| `sbm sing-box autostart [on\|off]` | 查询或设置绑定系统服务的开机自启，当前运行状态保持不变。 |
| `sbm sing-box status` | 显示服务状态、活动方案、当前节点、自启、配置入口与启动命令。 |
| `sbm sing-box logs` | 查看绑定单元最近 50 条 journal 记录。`-n 100` 查看最近 100 条，`-f` 持续跟踪，`-n 0 -f` 仅看新记录。按 Ctrl+C 结束跟踪。`--json` 每条记录输出一行 JSON。 |
| `sbm sing-box node list` | 读取出站组、组内节点和最近延迟，用 ✓ 标出当前选中项。`--json` 输出包含组名、类型、当前选择和成员的数组。 |
| `sbm sing-box node select` | 节点名、类型与最近延迟按列对齐。按 Ctrl+T 后各行显示 `…`，观察到新的延迟读数便逐行显示毫秒数。等待结束仍无变化的显示「未确认」。期间可继续筛选、移动或确认。切换后从原生 API 读回确认。脚本使用 `sbm sing-box node select --group GROUP --node NODE --json`。 |
| `sbm sing-box node test` | 选择出站组，通过原生 API 请求核心测量 URL 延迟。脚本使用 `sbm sing-box node test --group GROUP --json`。 |
| `sbm sing-box start` | 启动绑定目标并返回终端。目标已经运行时返回当前状态。 |
| `sbm sing-box stop` | 停止已接入的系统服务。 |
| `sbm sing-box status --json` | 向 stdout 输出结构化状态。运行时的 `current_nodes.available` 表示读取是否成功，`paths` 按组列出选择链。无法查询时返回 `unknown` 和非零退出码，原因写入 stderr。 |

手动选节点适用于 `selector` 组。重启后恢复上次选择依赖核心配置中的 `experimental.cache_file.enabled` 和可写的缓存文件。

`sbm sing-box logs` 查询已接入系统服务的 journal。服务停止或原生 API 无法连接时，仍可查看当前账户有权读取的历史记录。配置中单独指定的日志文件可直接按其路径查看。

测速由核心在后台执行。SBM 默认最多等待 20 秒，在同一次命令中显示组内最近延迟。所有节点的读数都观察到变化时提前返回。`--wait` 可调整等待时间，`--wait 0s` 会在核心接受请求后立即返回发起前的快照。测速输出中的 `history_changed` 表示等待期间是否观察到变化。连续两次测得相同毫秒数时，核心命令行无法区分两次读数。测速保留手动组的选择，`urltest` 自动组仍按核心配置选路。

节点表格默认将 `·` 等宽度不固定的字符按一格排版。终端设置为将这类字符显示为两格时，可设置 `RUNEWIDTH_EASTASIAN=1`。

节点选择、列表和测速结果使用同一延迟色阶。150 ms 及以下为绿，151 至 300 ms 为黄，300 ms 以上为红。没有延迟记录的节点显示“暂无记录”，其 JSON 对象省略 `delay_ms`。

交互式服务启停按系统权限策略授权。脚本中使用 `--no-input` 可禁用交互和授权提示。

### 补全与实时流量

Arch 包自带 Bash、Zsh 和 Fish 补全。启用相应 Shell 的标准补全后，按 Tab 可补全命令、选项和固定值。

```sh
sbm --watch
sbm sing-box status --watch
sbm sing-box connection list
sbm sing-box connection list --watch
```

**整体流量。** `sbm --watch` 和 `sbm sing-box status --watch` 打开同一视图，标题下方列出活动方案和当前节点。左侧显示实时速率与累计流量。右侧的上传柱向上、下载柱向下，共用纵轴，最新采样在左边。图表随窗口大小调整，每个字符容纳两个采样。偶发尖峰可能封顶，左侧仍显示实际读数。

**活动连接。** `sbm sing-box connection list` 显示一次快照。加上 `--watch` 可查看每条连接的上传和下载速率，按双向合计速率排序。按 `y` 可将当前快照复制为制表符分隔的文本，包含屏外连接和完整目标地址。终端需允许 OSC 52 写入剪贴板。

两个实时视图均可用空格暂停或继续，滚轮或 ↑/↓ 逐行滚动，PgUp/PgDn 翻页，Ctrl+C 退出。`--watch --json` 每行输出一份快照。流量使用 KiB、MiB、GiB 等 IEC 单位，速率加 `/s`。这些数值由核心 CLI 已舍入的读数换算而来。

## 本地文件

当前用户的绑定设置位于 `$XDG_CONFIG_HOME/sbm/binding.json`，默认位于 `~/.config/sbm/binding.json`。系统接入记录和方案库位于 `/etc/sbm/`。

## 验证

`go test ./...` 使用临时用户目录、独立测试进程和模拟的 systemd 单元。测试覆盖系统级服务的状态、启停、自启、日志，以及手动验收脚本的恢复路径。

Arch 上已有**系统级**服务时，可以手动运行 [systemd 验收脚本](scripts/test-systemd.sh)。先绑定该单元，把以下端口和 URL 换成已知可用的代理探测参数。执行脚本需要 Bash、jq 和探测命令使用的程序。

```sh
./scripts/test-systemd.sh --sbm ./dist/sbm --unit sing-box.service -- \
  curl --disable --noproxy '' --proxy socks5h://127.0.0.1:1080 \
    --fail --silent --show-error --output /dev/null https://example.com/
```

默认仅比对绑定、运行状态和代理请求。在 `--unit` 前加入 `--run` 才会短暂停服。实测以普通用户运行 SBM，通过 sudo 预先注册 90 秒的系统级恢复定时器，并在确认定时器就绪后开始。启停失败或脚本中断时，恢复路径直接调用 systemd。只有 SBM 自己完成启停且代理探测成功，测试才通过。重启服务会中断已有连接，请在实测前确认磁盘上的服务配置仍可启动。

### Arch 包验收测试

在装有 bubblewrap、pacman、openssl 和 sing-box 的 Arch 机器上，用两个不同 pkgrel 的本地包运行：

```sh
./scripts/test-arch-package.sh ./第一版.pkg.tar.zst ./升级版.pkg.tar.zst
```

脚本创建独立的用户、文件系统、进程和网络命名空间，使用真实 pacman、sing-box 和本地 HTTPS 服务。systemd 操作由测试脚本模拟。测试覆盖升级保留接入、原配置损坏时阻止卸载、恢复原代理端口、删除新建服务，以及保留方案库。

### Linux 原生 API 验收测试

本机需有带原生 API 的 sing-box 1.14 或更新版本，并允许绑定本机回环端口。测试在临时目录运行独立核心，用模拟 systemd 和代理探测检查初始化事务。无需 sudo。

```sh
go test -tags nativeapi -count=1 -v -run 'Test(Core|Init)NativeAPI' ./internal/unitsetup
```

`TestCoreNativeAPI` 验证认证、零选择组和真实节点切换。`TestInitNativeAPI` 开头的用例是引导接入的验收条件，涵盖复用已有接口、停止时配置、密钥错误时中止以及重启后 API 不可达时回滚。运行中首次接入须同时通过代理请求和原生 API 认证。常规回归测试使用 `go test -race ./...`。
