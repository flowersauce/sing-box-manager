# Arch 和 AUR 打包

根目录 `PKGBUILD` 和 `.SRCINFO` 是源码发行包 `sing-box-manager` 的 AUR 文件。源码、卸载钩子、补全和许可证均从固定 GitHub 标签的归档取得。构建需要 Go 1.25 或更新版本；运行 SBM 无需 Go。`sing-box>=1.14` 是必需依赖，核心需要支持原生 API。包以 PIE 和立即绑定方式链接，声明 glibc 以提供 ELF 加载器。

## 验证发布配方

将 `PKGBUILD` 和 `.SRCINFO` 复制到空目录，以普通用户运行以下命令。这也验证了配方没有依赖仓库中其他文件。

```sh
makepkg --printsrcinfo | diff -u .SRCINFO -
makepkg -s
namcap PKGBUILD ./*.pkg.tar.zst
```

在 Arch 上安装 `devtools` 后，可用 `extra-x86_64-build` 进行干净 chroot 构建。CI 的干净 Arch 容器任务也会下载发布源码、校验、构建和运行包内测试，并使用仓库中的 sing-box 核心执行原生 API 验收。Go 模块缓存和编译缓存都保存在 makepkg 的 `srcdir` 内。

namcap 无法从 Go 二进制推断通过子进程调用的依赖，会提示这些依赖“可能不需要”。核对时保留 `sing-box`（配置和 API）、`systemd`（systemctl / journalctl / systemd-run）、`acl`（setfacl）、`curl`（代理验证）、`util-linux`（runuser）、`coreutils`（id）和 `sudo`（提权）。`glibc` 提供 PIE 二进制的 ELF 加载器，虽然没有动态库的 NEEDED 项，也必须保留。PIE 和 FULL RELRO 警告应当修复。

## 构建当前代码

在仓库根目录运行：

```sh
bash scripts/build-arch-package.sh
# 准备新版本安装包；新版本的 pkgrel 从 1 开始。
bash scripts/build-arch-package.sh 0.1.0
```

脚本包含 Git 跟踪的文件和未忽略的新文件，读取工作区中的实际内容。它在临时目录生成源码归档和校验和，保留发布配方。可用 `PKGDEST` 指定输出目录，也可在版本后传递 makepkg 参数。

用已有包和新包运行隔离生命周期验收：

```sh
bash scripts/test-arch-package.sh ./旧版.pkg.tar.zst ./新版.pkg.tar.zst
```

该脚本使用隔离的文件系统、进程和网络命名空间，验证升级保留接入、卸载失败阻止删除、恢复原入口以及保留方案库。

## 发布新版本

1. 完成回归测试及当前代码的双架构包构建。用 `vercmp` 确认新版本高于上一版，并运行包生命周期验收。
2. 为通过验证的源码提交创建 `v版本号` 标签。标签 CI 根据标签名构建相应版本的安装包，并核对二进制版本。
3. CI 通过后，将本次标签任务的两个架构包上传到对应 GitHub Release。正式版使用正式 Release，RC 使用预发布。
4. 下载该标签的源码归档，用 `sha256sum` 计算校验和；更新根目录 `PKGBUILD` 的 `_version`、`pkgrel` 和 `sha256sums`。新版本将 `pkgrel` 设为 1，同一版本修订打包时才递增。
5. 运行 `makepkg --printsrcinfo > .SRCINFO`，再次在空目录和干净 Arch 环境验证发布配方，然后提交元数据更新。
6. 将 `PKGBUILD` 和 `.SRCINFO` 同步到独立的 AUR Git 仓库并推送。AUR 仓库使用 `master` 分支，只提交打包文件。

源码标签与随后更新配方的提交分开：源码归档中的文件不能预先包含该归档自身的 SHA-256。应用代码的版本由标签构建时写入，AUR 构建由配方的 `_version` 写入。

## 首次提交 AUR

在 AUR 账户中配置自己的 SSH 公钥，然后克隆包仓库：

```sh
git clone ssh://aur@aur.archlinux.org/sing-box-manager.git
```

将验证过的 `PKGBUILD` 和 `.SRCINFO` 复制到这个仓库，在 `master` 分支提交并推送。提交成功后，用户可用 `yay -S sing-box-manager` 安装，后续用 `yay -Syu` 更新。

参考：[AUR 提交指南](https://wiki.archlinux.org/title/AUR_submission_guidelines)、[Go 打包指南](https://wiki.archlinux.org/title/Go_package_guidelines)、[干净 chroot 构建](https://wiki.archlinux.org/title/DeveloperWiki:Building_in_a_clean_chroot)。
