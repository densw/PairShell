# 实时并行传输测试

桌面会话完成客户授权、身份核验和业务 SSH 建立后，诊断观察器同时启动六条独立测试：tailcat、WebRTC 直连、TURN UDP、TURN TCP、TURN TLS、EasyTier Core + No TUN。业务继续使用原协商传输，测试不会切换业务连接、执行系统命令或重放终端输入。

每条测试先建立一个已核验业务 SSH 上的 `pairshell-transport-probe` 通道，作为加密且绑定当前会话的独立信令通道。测试数据走另建的传输连接。它们不使用业务协调器的信令队列，因此不会与配对或双方诊断消息竞争接收。每种模式每会话最多启动一次，另有六个诊断通道额度，原十六个业务 SSH 通道额度不变。嵌套 SSH 不开放测试入口；旧端拒绝新通道时显示不可用，业务继续。

测试协议只允许合成 echo：每帧最多 16 KiB，启动时测量 64 KiB 往返载荷速率，之后每两秒校验 64 字节并测 RTT；保留最近六十次 RTT 计算 p50/p95。字节数仅计测试有效载荷，包含一次启动载荷，不是整个业务隧道的网卡统计。超时仅统计真正的网络超时，不等于丢包率。启动吞吐是短小样本，会与同时进行的其他测试竞争资源，不是持续带宽压测。

建链预算四十五秒，每次测试读写最长五秒，服务端 idle 最长十秒，测试最长两小时，单通道累计载荷上限 256 MiB。SSH 结束、客户撤权或父会话取消都会停止测试；服务器在测试尚未完成建链时也绑定 SSH 生命周期取消。没有重连循环或业务命令回放。

## 配置

tailcat 使用既有的 `PAIRSHELL_DERP_MAP_URL`，WebRTC/TURN 使用原有协调服务下发的 ICE 配置。缺少相应带凭据 TURN URL 时，该模式显示“未配置”，不改走其他模式冒充成功。

从 1.1.15 起，发行包已内置 EasyTier Core 2.6.4 及运营方东京发现/中继节点，用户无需额外安装或手动配置。以下仅供运维覆盖默认值：

- `PAIRSHELL_EASYTIER_CORE`：受信任的 Core 二进制绝对路径；不设置时查找 PairShell 可执行文件旁的 `easytier-core.exe`（Unix 为 `easytier-core`）。
- `PAIRSHELL_EASYTIER_PEERS`：逗号分隔的受信任发现/中继地址，例如 `tcp://relay.example:11010,udp://relay.example:11010`。路径由本机配置提供，不能由未验证页面参数指定。

打包流程从官方固定版本下载并校验 Core、许可证及准确提交的源码归档，随包携带；运行时不下载程序。任一端包不完整、显式配置无效或节点无法连接时按实际结果报告，不会创建 TUN、安装客户端服务或改默认业务传输。

EasyTier 有独立网络名和密钥，描述仅通过上述已核验 SSH 信令发送，不进日志或进程参数。Core 配置临时保存，所有业务/转发入口只绑定 loopback。Windows Core 在 suspended 状态创建，先分配 kill-on-close Job 再继续运行；正常回收会等待进程退出并清除配置。崩溃文件回收及 Unix 进程生命周期边界参见 EasyTier provider 文档。

## 数据语义

每条通道发送 `probe.state`（连接/失败/停止）及 `probe.sample`（已校验样本）事件。`probe_mode` 是测试模式；`path` 是该独立测试流可确认的发送路径。tailcat 的 DiscoPing 路径单独保存在 `probe_path` 且 `path_evidence=probe_response`，不能把它当成业务流量路径证明；EasyTier 尚未取 Core 的真实路由状态，所以路径明确为未知。

## 本机回归

```powershell
go test ./internal/remote ./internal/sshbridge -run 'TestTransportProbe|TestLiveProbe' -count=3 -timeout=90s
$env:PAIRSHELL_TEST_EASYTIER_CORE = (Resolve-Path .tools/easytier-validation/bin/easytier-windows-x86_64/easytier-core.exe).Path
go test ./internal/remote -run '^TestLiveProbesWithRealEasyTierCore$' -count=1 -timeout=90s
Remove-Item Env:PAIRSHELL_TEST_EASYTIER_CORE
```

常规端到端回归在同一会话同时验证 tailcat、WebRTC、独立本机 TURN UDP/TCP，TLS 和 EasyTier 未配置时准确报告不可用。可选 Core 回归再启动独立本机 EasyTier 共享节点，并在真实 No TUN 双端 Core 上校验测试数据、SSH 关闭回收和业务传输不变。所有命令处理均为合成 handler，没有启动用户 shell。这些回归不证明跨公网 NAT 成功率或生产 TURN TLS 证书/部署可用性。
