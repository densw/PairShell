# PairShell 专用 EasyTier 发现/中继节点

2026-12-01 已在现有东京 PairShell 主机新增独立服务，供 1.1.15 客户端自动配置使用：

- `tcp://167.104.165.174:11010`
- `udp://167.104.165.174:11010`

它不替换现有协调服务或 TURN；安装期间未重启 `pairshelld`、`pairshell-turn`，部署后两者仍为 active。客户端业务默认传输不受此服务影响。

## 固定来源和边界

安装脚本为 `deploy/install-easytier-relay.sh`，只接受预先下载的官方 EasyTier `v2.6.4` Linux x86_64 ZIP，并在读取前检查固定 SHA-256：

```text
61b659eaedba658fa66fe47d17e1426cdd77e5d02fa15fed447bb4357c09dfd6
```

[官方发布下载](https://github.com/EasyTier/EasyTier/releases/download/v2.6.4/easytier-linux-x86_64-v2.6.4.zip)。实际程序版本为 `2.6.4-8428a89d`，提取后二进制 SHA-256 为：

```text
35b854e0c5853c02733870488c977200f6aa06d09c08d5dc7f9f9e150e7be8d5
```

服务名 `pairshell-easytier.service`，程序位于 `/opt/pairshell-easytier/easytier-core`，独立配置位于 `/etc/pairshell-easytier/relay.toml`。配置中的服务器本地网络密钥为新生成的随机值，仅供服务器独立网络身份使用，不作为客户端会话密钥，也不输出到部署日志。

运行账号为无登录权限的 `pairshell-easytier`。systemd 使用 `NoNewPrivileges`、空 capability 集、`PrivateDevices`、只读系统、受保护 home 和独立状态目录；内存上限 512 MiB。节点启用 No TUN/smoltcp，不创建 TUN、不开放出口/子网代理、不接管 DNS 或 UPnP。仅接受 `ps-*` 外部网络中继，外部中继带宽限制为 8 MiB/s；客户端各会话仍使用自己的随机网络名和密钥。

公开监听只包含 TCP/UDP 11010；管理 RPC 在 IPv4 loopback 11019，并使用 `--rpc-portal-whitelist ::1/128` 拒绝该 IPv4 listener 上的管理访问。客户端不需要管理接口。

## 部署与防覆盖

该脚本需要 root。它先检查专用服务、程序目录、配置目录和两个端口是否已经存在；若发现冲突会拒绝执行，而不是覆盖用户已有服务。它不安装 GUI 或系统网络驱动，不清空防火墙、不改 SSH 和现有服务端口。

本次服务器的 `systemctl is-active ufw` 为 active，但 `ufw status` 实际为 inactive。安装仅增加 11010 TCP/UDP 的有备注规则，保留 inactive 状态，没有擅自启用防火墙。

```sh
sh deploy/install-easytier-relay.sh /absolute/path/easytier-linux-x86_64-v2.6.4.zip
```

再次执行会在任何安装动作前拒绝已有服务，更新应采用单独审查过的升级流程。

## 本次验证

- 官方 ZIP 和实际 ELF 二进制摘要已核对。
- `sh -n` 和 `systemd-analyze verify` 通过。
- systemd 服务 active/running，实际 UID/GID 和保护选项符合上述配置。
- 公开 TCP/UDP 11010 和 loopback RPC 11019 监听符合预期。
- Windows 主机直接连接公网 TCP 11010 成功；这不等同于 UDP 路径或真实转发验证。
- 原有 PairShell 协调/TURN 服务保持 active。
- 私有配置目录为 `750 root:pairshell-easytier`，配置为 `640 root:pairshell-easytier`，程序为 `755 root:root`。

部署前监听、防火墙和既有服务状态保存在主机的 `/root/pairshell-easytier-stage-20261201/`；本机脱敏验证结果为 `.tools/easytier-relay-verification.txt`。真正的客户端穿透/中继字节验证由新版 provider 的公网验收另外记录，不以端口打开冒充成功。

## 回滚此新增节点

这些命令只针对本次独立节点，不应操作现有协调/TURN 服务：

```sh
systemctl disable --now pairshell-easytier.service
ufw delete allow 11010/tcp
ufw delete allow 11010/udp
```

需要清除安装时，先确认 `/etc/systemd/system/pairshell-easytier.service` 的 `ExecStart` 仍指向上述专用程序、服务已经停止，再删除该 unit 和 `/opt/pairshell-easytier`、`/etc/pairshell-easytier`、`/var/lib/pairshell-easytier` 三个专用目录，最后执行 `systemctl daemon-reload`。保留或者删除无登录服务账号不影响其他 PairShell 服务。删除之前应按运维需要保存脱敏审计记录；不要公开复制 `relay.toml` 中的独立网络密钥。
