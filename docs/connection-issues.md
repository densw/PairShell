# 连接问题记录

## 2026-11-29：tailcat 成功建链，持续报告 DERP 中继

状态：已确认现象，尚未定位 UDP 打洞失败的根因。

实际记录来自 Windows 协助端的诊断测试包，连接于北京时间 16:33 开始。tailcat 约 4.6 秒完成建链，随后 SSH 身份验证成功，没有 WebRTC 回退。到 16:36:30 的 94 条有效路径采样全部为 relay，RTT 范围 161–526 ms，没有 direct 样本。

本机只读检查：

- PairShellBackend 存在 IPv4、IPv6 UDP 监听 socket，不能据此证明公网 UDP 已打通。
- 独立的 Tailscale netcheck 报告 UDP=true、IPv4=true、MappingVariesByDestIP=false、IPv6=false、UPnP/PMP/PCP=false。这是另一 socket 的网络测试，不能当作当前 tailcat 隧道的确证，也不能证明对端具备可打洞条件。
- 系统代理已启用，Tailscale 网络检查使用本地 HTTP 代理；存在运行中的 Tailscale 网卡。尚无证据证明它们导致了本次直连失败。
- 活动以太网属于公用网络，防火墙启用；没有找到当前测试包后端路径对应的应用规则。没有命中的阻断事件，不能直接认定防火墙拦截。

代码核查：tailcat 默认自行交换 UDP 端点并尝试打洞；PairShell 每两秒调用 DiscoPing 推动发现，未发现缺少必要打洞调用。DiscoPing 的首响应有短暂路径观测歧义；持续多次只有中继仍说明未观察到稳定可信的 UDP 直连。

诊断缺口：当前记录没有对端 UDP/NAT 情况、双方端点交换及 UDP pong 结果，也未保存中继区域。上游网络日志被 quiet 回调丢弃，因此现有数据不能区分对端 NAT／防火墙、跨网 UDP 限制或端点发现异常。

后续定位应保留当前会话，在两端获取独立 UDP/NAT 测试结果；随后补充经过筛选的端点发现日志，以及求助端 tailcat.Server.Status 的实际 CurAddr／Relay 状态。日志不得包含 WireGuard 描述符、会话秘密和 TURN 凭据。没有证据前不更改系统代理、防火墙或路由，也不以关闭中继的方式冒充修复直连。
