# Agent 操作共享终端

协助端本机 Agent 经 CLI 或 MCP 操作被协助端的持久终端。每个终端有独立 Shell、初始工作目录、环境和屏幕。Shell 内的 `cd`、变量及运行中的程序会保留。双方界面以标签页选择相同的终端，被协助端只能观看和复制，不能从观看接口输入。

现有 SSH 人工终端仍保留为「人工终端」标签。Agent 创建的共享终端会自动出现在双方标签栏；协助端也可点击「新建终端」创建共享终端。最多同时运行 8 个共享终端，保留最近 32 个终端记录。关闭后仍能查看保留的画面；会话结束关闭所有终端。已完成的命令不会回滚。

## 配对与接入

以下 `pairshell` 指本次源码构建的后端可执行文件。Windows 发布目录中的后端名为 `runtime/PairShellBackend.exe`，旧版安装包不含新工具，需要使用本次新构建的后端。

Windows 默认安装路径下，可先在各自的 PowerShell 窗口设置别名（自定义安装目录时相应修改）：

```powershell
Set-Alias pairshell "$env:LOCALAPPDATA\Programs\PairShell\runtime\PairShellBackend.exe"
```

被协助端运行：

```powershell
pairshell host --allow-ai
```

协助端运行（父目录需先创建，参数放在配对码前）：

```powershell
pairshell connect --headless --session C:/Users/Den/.pairshell/remote-session.json 对方配对码
```

双方通过已有电话或聊天核对完整会话校验码，并按本机提示输入。被协助端明确授权后才能操作。维持连接的进程须保持运行。自建协调服务时，两边都加 `--server https://你的服务域名`。图形客户端的客户授权中需开启「终端协助」和「AI 接入」。普通终端授权不能自动授予 Agent 权限。

使用 `host` 的被协助者在授权后打开命令行打印的「本机控制与终端观看」链接，即可在浏览器中实时观看各标签页、暂停或结束协助；该链接仅在对方本机使用。使用图形客户端时直接在客户端观看。

Codex 配置示例（替换成协助端 1.1.14 后端的实际绝对路径，STDIO 由 Codex 启动）：

```toml
[mcp_servers.pairshell]
command = 'C:\Users\Den\AppData\Local\Programs\PairShell\runtime\PairShellBackend.exe'
args = ['mcp', '--session', 'C:\Users\Den\.pairshell\remote-session.json']
startup_timeout_sec = 20
tool_timeout_sec = 60
enabled = true
```

配对成功后重新启动 Codex MCP 连接。不要把会话文件中的内部 HTTP URL 配成 MCP URL。会话引用带有本机认证信息，不应提交到仓库。

## CLI

所有命令输出 JSON；输入为 UTF-8 原文，输出事件中的 `data` 为 Base64 编码的 PTY 字节。`--session` 是协助端本机的引用文件，`--terminal` 是 open 返回的 `terminal_id`。

```powershell
$ref = 'C:/Users/Den/.pairshell/remote-session.json'
$a = pairshell terminal open --session $ref --cwd 'C:/Projects' | ConvertFrom-Json
$b = pairshell terminal open --session $ref --cwd 'C:/Logs' | ConvertFrom-Json

pairshell terminal write --session $ref --terminal $a.terminal_id --data 'Get-Location'
pairshell terminal send-key --session $ref --terminal $a.terminal_id --key Enter
pairshell terminal read --session $ref --terminal $a.terminal_id --after 0
pairshell terminal list --session $ref
pairshell terminal resize --session $ref --terminal $a.terminal_id --cols 100 --rows 30
pairshell terminal send-key --session $ref --terminal $a.terminal_id --key 'Ctrl+C'
pairshell terminal close --session $ref --terminal $a.terminal_id
```

`--cwd` 使用远端路径，省略时使用会话初始目录，绝对路径按远端账号权限访问；相对路径相对于会话初始目录。`list` 的 `cwd` 记录的是初始目录，Shell 内后续 `cd` 后的当前目录应通过终端命令查询。`--shell` 可选，省略时使用远端默认 Shell。

`write` 不自动补 Enter、不解释反斜杠转义。可写入文本后调用 `send-key Enter`，或显式包含回车字符。支持 Enter、Tab、Backspace、Escape、Ctrl+C、Ctrl+D、Ctrl+Z、Ctrl+L、Up、Down、Left、Right、Home、End、Delete。

## MCP 与 Agent 工作流

新增工具：`terminal_open`、`terminal_list`、`terminal_read`、`terminal_write`、`terminal_send_key`、`terminal_resize`、`terminal_close`。原有 task/file 工具继续保留；task_start 是独立后台任务，不等于共享交互终端。

给 Agent 的示例指令：

> 通过 PairShell MCP 读取 session_info，确认远端 OS、终端权限和 AI 授权。创建两个持久终端，一个运行服务、另一个查看日志。保存各自 terminal_id，用 terminal_write 输入命令、terminal_send_key Enter 执行，并持续 terminal_read。所有操作只在指定远端终端完成，断线或超时后不要重新发送可能已经执行的输入。

每次 read 保存返回的 `cursor`，下次作为 `after`，避免重复读取。`truncated=true` 表示画面缓冲过期，需重置本地屏幕再应用返回事件。输出内容可能是提示符、交互问题或持续日志，不能仅凭返回一批输出推断命令执行完毕；PTY 操作也不提供逐条命令退出码。终端关闭时 list 可提供整个 Shell 的退出码。

输入和输出经过同一 PTY：正常命令按 Shell 回显实时可见；密码输入等关闭回显的内容不人为显示。单次输入最多 16 KiB，每个终端画面缓冲最多 512 KiB / 1024 事件。较早内容可从本机审计的 events.jsonl 按 request_id（即 terminal_id）区分；传统 session 级 replay/cast 仍是各终端按时间合并的记录。

暂停拒绝新输入和新建操作，已运行程序继续输出，双方可继续读画面。暂停前排队的输入不会在恢复后补发。结束、授权撤销或审计失败会关闭终端。客户端不自动重发输入；失败时必须先检查会话、终端和屏幕状态。
