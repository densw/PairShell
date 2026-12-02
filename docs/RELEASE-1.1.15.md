# PairShell 1.1.15 测试版

2026-12-01。本版将实时并行连接对比和 EasyTier Core No TUN 一起交付。

- Windows 安装版和便携版、macOS 双架构 App、Linux 客户端都附带官方 EasyTier Core 2.6.4。客户端自动使用运营方的东京发现/中继节点，用户无需填写环境变量、另装 EasyTier 或登录其账号。
- 点击窗口顶部的延迟/路径标签，查看 tailcat、WebRTC 直连、TURN UDP/TCP/TLS、EasyTier 六条独立测试通道，以及建连耗时、RTT P50/P95、校验速率、响应次数和数据量。
- 业务连接继续使用原默认策略。独立测试在核验与客户授权后运行，只发送校验数据；缺配置、不可达、采样过期或已停止状态单独显示。
- 正常结束会话会停止测试并回收 Core。Windows 使用挂起创建后分配 Job；macOS 使用进程组和父进程守护。崩溃后的私有配置残留边界参见 provider 文档。

建议两端都升级至 1.1.15，用新的配对码测试。Windows 两个安装包分别默认进入接受协助、发起协助；便携包含两个入口。macOS 为一个可切换角色的通用 App。

包内包含 Core 的许可证、来源/校验元数据，以及提交 `8428a89d2dabc94c97d370ec607c6ca142473626` 对应源码归档。源码未修改；macOS 将两种架构合成为 universal 并重新进行 ad-hoc 签名。

验收数据和未覆盖事项以同目录 `verification.json` 为准。Windows 没有 Authenticode，macOS 尚未进行 Apple Developer ID 公证；Intel Mac 实机运行及复杂公网 NAT 矩阵仍不能由本机/同网测试代替。
