# ncm-decoder

> 网易云音乐 `.ncm` → 原始音频格式（FLAC / MP3 / WAV / M4A / Ogg / AIFF）解密工具

把本地合法持有的 `.ncm` 文件解密为其原始格式，并把标题、歌手、专辑与封面一并转写进输出文件标签。支持 GUI、命令行与“拖到 exe 上直接转换”三种用法。

[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)

> ⚠️ **使用前必读**：本项目涉及网易云 VIP 加密格式的分析与解密，仅供学习交流。请先阅读根目录的 [`DISCLAIMER.md`](DISCLAIMER.md) 免责声明，自行确认使用行为在当地法律与平台条款下合法。**请勿用于商业牟利、传播或规避付费权益。**

## 功能特性

- **转成原始格式**：输出扩展名由 NCM 内嵌元数据决定（`.flac` / `.mp3` / `.wav` / `.m4a` / `.ogg` / `.opus` / `.aiff` 等），不转码。
- **全量标签转写**：标题 / 歌手 / 专辑 / 封面写入标签（FLAC 的 Vorbis+PICTURE、MP3 的 ID3v2.4、WAV 的 LIST/INFO+ID3 块、M4A 的 ilst/covr、Ogg/Opus 注释包、AIFF 的 NAME/AUTH/ID3 块）。
- **三种入口**：图形界面（拖放 + 按钮添加）、命令行 `-c`、把文件/文件夹直接拖到 exe 上。
- **输出策略**：默认输出到歌曲同目录；可手动指定输出目录（自动持久化保存）；可勾选“在歌曲目录下生成 `converted/` 子文件夹”（手动目录优先）。
- **默认打开方式（Windows）**：支持在界面中勾选“将本程序设为系统 `.ncm` 默认打开方式”，勾选后立即生效；双击 `.ncm` 文件将静默转换并输出到音乐文件所在目录，不弹出窗口。
- **Windows 原生选择器**：文件/文件夹选择均为系统原生对话框（支持多选）。
- **高分屏适配**：Fyne 矢量渲染自动跟随系统 DPI；空态图标漂浮动画，进度补间动画。

## 快速开始

### 下载 exe（推荐普通用户）

从 [Releases](https://github.com/1deaaa/ncm-decoder/releases) 下载最新 `ncm-decoder.exe`，双击打开即可使用，无需安装运行库。

- **拖放转换**：把一个或多个 `.ncm` 文件（或文件夹）拖到 `ncm-decoder.exe` 图标上，松手即自动转换到歌曲同目录。
- **图形界面**：双击打开后把文件拖进窗口，或点「添加文件…」「添加文件夹…」，再点「开始转换」。
- **命令行**：

```powershell
ncm-decoder.exe -c .\song.ncm .\album\
ncm-decoder.exe -h
```

### 从源码构建（需要 Go 1.27+）

```powershell
git clone https://github.com/1deaaa/ncm-decoder.git
cd ncm-decoder
.\build.ps1   # 自动嵌入图标资源并构建到 dist\ncm-decoder.exe
```

> 构建脚本默认使用国内镜像 `GOPROXY=https://goproxy.cn,direct`、`GOSUMDB=sum.golang.cn` 加速拉取；如在海外网络可自行改回官方源。

## 使用说明

### 图形界面

界面按单列逻辑流排版：拖放区（空态）→ 任务列表 → 输出目录设置 → 添加按钮行 → 进度（含百分比）→ 状态行 → 开始转换。

- 把 `.ncm` 文件/文件夹拖入窗口即添加（文件夹递归收集，自动过滤非 `.ncm` 文件，重复添加自动去重）。
- 输出目录三档：留空 = 每首歌同目录；填手动目录 = 全部输出到那里；勾选子文件夹 = 每首歌同目录下新建 `converted/`。
- 转换完成后列表里可直接看到每首歌的最终输出路径，状态点（待转换/转换中/完成/失败）与文字双通道提示。

### 命令行

| 参数 | 说明 |
|---|---|
| （无参双击） | 打开图形界面 |
| `-v` / `--view` | 打开图形界面 |
| `-c` / `--convert <路径...>` | 直接转换（输出到歌曲同目录），支持文件与文件夹（递归） |
| `-o` / `--open <路径...>` | 静默转换并输出到音乐文件所在目录（不弹窗，供默认打开方式双击使用） |
| `-h` / `--help` | 显示帮助 |
| 拖到 exe 上（带路径参数） | 等同 `-c`，转换后退出，不打开窗口 |

失败的单个文件会跳过并继续处理其余文件，全部完成后汇报成功/失败计数；任一失败则退出码为 1。

## 致谢与上游来源

本项目的格式分析与解密逻辑主要参考上游工作，在此郑重致谢：

- **[taurusxin/ncmdump](https://github.com/taurusxin/ncmdump)**（最早的 C++ 实现，MIT 许可证）—— NCM 容器结构、两个 AES 密钥的用途、魔改 RC4 流解密等基本事实由此确立；本项目的头部解析顺序与该实现一致。
- **[charlotte-xiao/NCM2MP3](https://github.com/charlotte-xiao/NCM2MP3)**（Java 版，2023 年归档，README 声明“仅供学习用途，请勿使用其盈利”）—— Java 版 `Converter.java` 对各头部段落的处理顺序、`AES.java` 的 ECB 密钥、`CR4.java` 的 KSA/PRGA，以及 `combineFile` 写标题/歌手/专辑/封面的行为，本 Go 版逐项对齐复核后独立重写实现。感谢原作者的格式分析与笔记（`密码学.md`）。

> 说明：本仓库 Go 代码（Go + Fyne）为独立重写，未逐行翻译上游 Java/C++ 源码；保留本节声明是为明晰来源、致谢前辈工作。完整血统见根目录 [`NOTICE`](NOTICE)。

## 原理速览

NCM 文件顺序结构：Magic Header（10 字节，跳过）→ RC4 密钥段 → 元数据段 → CRC(4)+Gap(5，跳过）→ 专辑图片 → 加密音频。

- **RC4 密钥**：异或 `0x64` → AES-128/ECB/PKCS5 解密 → 去前 17 字节 `neteasecloudmusic`。
- **元数据**：异或 `0x63` → 去前 22 字节占位串 → Base64 解码 → AES-128/ECB 解密（MATA_KEY）→ 去前 6 字节 `music:` → JSON（`musicName`/`artist`/`album`/`format`）。
- **音频**：魔改 RC4。KSA 为标准；PRGA 按全局字节偏移直接计算 `i=(k+1)&0xff`、`j=(S[i]+i)&0xff`，异或 `S[(S[i]+S[j])&0xff]`，S 盒只读不交换——与标准 RC4 的滚动状态不同。细节见 [`算法分析.md`](算法分析.md)。

## 项目结构

```
main.go                  命令行入口（拖放 exe / -c / -o / -v / -h）
gui.go                   图形界面（Fyne，单列逻辑流）
config.go                持久化配置与关联记录存储
assoc_windows.go         Windows .ncm 默认打开方式注册与检测
assoc_other.go           非 Windows 平台关联占位实现
nativedialog_windows.go  Windows 原生文件选择器（IFileOpenDialog / MessageBoxW）
internal/ncm/
  crypto.go              AES-128 ECB + 魔改 RC4（KSA/PRGA）
  ncm.go                 头部解析 + 流式解密 + 转换总控
  mata.go                元数据宽容解析（兼容数字型歌手 ID）
  format.go              标签容器嗅探与分派
  tag*.go                FLAC / MP3 / WAV / M4A / Ogg / AIFF 标签转写
assets/                  图标与程序清单（构建时嵌入 exe）
build.ps1                一键构建脚本
verify.go / verify.ps1   真实文件验收工具（与上游 Java 版交叉比对）
```

## 开源协议

本项目代码以 **MIT 许可证** 开源，见 [`LICENSE`](LICENSE)；同时必须遵守 [`DISCLAIMER.md`](DISCLAIMER.md) 免责声明（尤其：仅供学习交流、禁止商业牟利、自行承担法律风险）。第三方组件见 [`NOTICE`](NOTICE)。
