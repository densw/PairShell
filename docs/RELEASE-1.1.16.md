# PairShell 1.1.16 Windows 测试版

本版处理 Windows 安装提权和应用网络权限。发布附件提供两个角色的安装包、便携版和 SHA-256 清单。

- 安装器、两个角色入口及原生窗口均内嵌 `requireAdministrator` 清单。Windows 启动时请求 UAC 授权；取消授权不会以普通权限继续运行。窗口还检查实际管理员令牌，后台通过子进程继承该令牌。
- 安装版默认安装到 Program Files，并登记为机器级安装。安装时为该目录中的 PairShellBackend 和 EasyTier Core 配置 TCP/UDP 入站应用规则，覆盖域、专用及公用网络。无需用户切换网络类别或关闭防火墙。
- 网络权限写入失败或发现显式阻断冲突时，安装器显示失败原因，不能将其报告为配置成功。卸载仅清理本安装目录拥有的规则。
- 便携入口也请求管理员权限，但自动网络规则配置由安装器执行。需要自动配置时使用安装版。

管理员授权不保证 NAT 打洞成功。企业策略、第三方防火墙、对端网络及中继配置仍可能影响连接。Windows 的 UAC 同意或管理员凭据必须由用户本人提供，软件不能永久绕过该步骤。

## 本机实测边界

2026-12-02 现有会话切换为专用网络后，持续业务采样仍为中继，没有观察到直连。双方 UDP/STUN 有响应，均能连接 EasyTier 节点 TCP 11010；这些观测不能证明实际点对点路径或 EasyTier 数据通道可用。WebRTC、TURN UDP、EasyTier 的本轮独立测试已经终止，切换网络类别不会自动重试。

新安装包的权限修复需要安装后新建会话验证；不能将旧进程的观测视为新包验收。旧版配置与历史保留。若普通用户在 UAC 中输入另一个管理员账号，程序将按该管理员账号运行，并使用该账号的配置目录。

## 变更文件与验证

权限入口：`native/windows/admin.manifest`、`native/windows/Program.cs`、`native/windows/PairShell.Customer.csproj`。安装与网络授权：`native/windows/installer.nsi`、`native/windows/InstallNetworkPermissions.cs`。发布入口和版本：`native/windows/Launcher.cs`、`cmd/pairshell/main.go`、`scripts/package-windows-window.ps1`、`scripts/package-windows-installer.ps1`。

回归脚本：`scripts/test-windows-elevation.py`、`scripts/test-install-network-permissions.py`、`scripts/test-install-process-guard.py`、`scripts/test-installer-preflight.py`、`scripts/test-windows-installers.py`。更新了 README 和实现计划。复用现有安装与构建流程，没有新增依赖；网络规则的添加、验证、回滚及移除集中在一个助手中。

已通过：Go 全量测试、`go vet ./...`、`go build ./cmd/...`；两个真实安装包的提权清单、角色和载荷校验；规则生成、策略拒绝、幂等升级、回滚、卸载、非管理员拒绝、Windows Firewall COM 只读枚举；机器级/旧版路径迁移、显式目录覆盖、文件锁与进程退出预检、便携卸载测试。独立代码复查通过。

未验证：真实目标机的管理员安装/卸载，以及两端升级后的新跨网会话；本轮未改变系统防火墙。权限请求方式依据 [Windows 应用清单](https://learn.microsoft.com/en-us/windows/win32/sbscs/application-manifests)及[管理员令牌继承机制](https://learn.microsoft.com/en-us/windows/security/application-security/application-control/user-account-control/how-it-works)。
