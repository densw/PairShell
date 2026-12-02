# PairShell 1.1.14

发布日期：2026-11-28。

## Agent 共享终端

- CLI 与 MCP 支持创建、列出、读取、输入、发送按键、调整尺寸和关闭持久远端终端。
- 最多同时运行 8 个共享终端；每个有独立 Shell、工作目录、环境和输出游标，`cd` 与交互程序状态持续保留。
- 协助方和被协助方界面均支持多终端标签页。被协助方实时观看真实 PTY 命令回显与输出，继续保留本机授权、暂停和结束控制。
- Agent 需要单独的 AI 授权。暂停时拒绝新输入并丢弃暂停前排队的旧输入，已有程序继续输出；结束会关闭全部终端。
- 修复切换标签时异步渲染可能重复显示输出、远端尺寸同步回环，以及 Windows ConPTY 自然退出后的清理问题。
- 复用现有配对、SSH、审计和 PTY 实现，无新增依赖；原有 SSH 人工终端和后台任务工具继续可用。

## CLI / MCP 接入

详见 [Agent 共享终端指南](agent-terminals.md)。Windows 后端位于安装目录的 `runtime/PairShellBackend.exe`；MCP 服务版本与 CLI 均为 1.1.14。两端均应使用本版本后端。

## 发布文件

- Windows x64 求助方、协助方独立安装程序与双角色便携 ZIP。
- macOS Intel / Apple Silicon 通用原生应用 DMG。
- Linux amd64、arm64 CLI 与协调服务 tar.gz。

所有最终文件位于 `dist/`，附 SHA-256 清单、发布摘要签名、源码摘要与验证记录。构建不自动发布到 GitHub。

Windows 尚无 Authenticode 签名；macOS 为 ad-hoc 签名，未做 Apple Developer ID 公证。摘要签名用于验证发布文件完整性，不替代平台信任认证。实际完成的验证与剩余边界以随包 verification.json 为准。
