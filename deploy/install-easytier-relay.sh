#!/bin/sh
# Install only the dedicated EasyTier relay. Existing PairShell services are untouched.
set -eu

test "$(id -u)" -eq 0
test "$#" -eq 1 || { printf '%s\n' 'Usage: install-easytier-relay.sh /absolute/path/easytier-linux-x86_64-v2.6.4.zip' >&2; exit 2; }
case "$1" in /*) ;; *) exit 2 ;; esac
archive=$1
test -f "$archive" && test ! -L "$archive"
expected=61b659eaedba658fa66fe47d17e1426cdd77e5d02fa15fed447bb4357c09dfd6
service=/etc/systemd/system/pairshell-easytier.service
test ! -e "$service" || { printf '%s\n' 'Dedicated relay already exists; refusing to overwrite it' >&2; exit 3; }
test ! -e /opt/pairshell-easytier && test ! -e /etc/pairshell-easytier
if ss -H -lntu | awk '{print $5}' | grep -Eq ':(11010|11019)$'; then
  printf '%s\n' 'Required EasyTier relay port is already in use' >&2
  exit 3
fi
printf '%s  %s\n' "$expected" "$archive" | sha256sum --check --strict --status
command -v python3 >/dev/null
command -v ufw >/dev/null
umask 077
work=$(mktemp -d /var/tmp/pairshell-easytier-install.XXXXXXXX)
cleanup() {
  case "$work" in /var/tmp/pairshell-easytier-install.*) rm -rf -- "$work" ;; *) exit 4 ;; esac
}
trap cleanup EXIT HUP INT TERM
python3 - "$archive" "$work/easytier-core" <<'PY'
import pathlib, sys, zipfile
with zipfile.ZipFile(sys.argv[1]) as z:
    names = [n for n in z.namelist() if pathlib.PurePosixPath(n).name == 'easytier-core']
    if len(names) != 1:
        raise SystemExit('Archive does not contain one unambiguous Core binary')
    data = z.read(names[0])
    if data[:4] != b'\x7fELF':
        raise SystemExit('Core is not an ELF binary')
    pathlib.Path(sys.argv[2]).write_bytes(data)
PY
chmod 755 "$work/easytier-core"
"$work/easytier-core" --version | grep -F '2.6.4-8428a89d'
id pairshell-easytier >/dev/null 2>&1 || useradd --system --home /var/lib/pairshell-easytier --shell /usr/sbin/nologin pairshell-easytier
install -d -m 755 -o root -g root /opt/pairshell-easytier
install -d -m 750 -o root -g pairshell-easytier /etc/pairshell-easytier
install -m 755 -o root -g root "$work/easytier-core" /opt/pairshell-easytier/easytier-core
python3 - <<'PY'
import os, secrets
config = '''instance_name = "pairshell-shared-relay"
hostname = "PairShell-Tokyo-Relay"
listeners = ["tcp://0.0.0.0:11010", "udp://0.0.0.0:11010"]
stun_servers = []
stun_servers_v6 = []
[network_identity]
network_name = "PairShell-Discovery-Relay"
network_secret = "SECRET_PLACEHOLDER"
[flags]
no_tun = true
use_smoltcp = true
bind_device = false
enable_ipv6 = false
accept_dns = false
disable_upnp = true
enable_exit_node = false
enable_udp_broadcast_relay = false
relay_network_whitelist = "ps-*"
foreign_relay_bps_limit = 8388608
disable_tcp_hole_punching = true
disable_udp_hole_punching = true
[console_logger]
level = "warn"
'''.replace('SECRET_PLACEHOLDER', secrets.token_hex(32))
with open('/etc/pairshell-easytier/relay.toml', 'x', encoding='utf-8') as f:
    f.write(config)
os.chmod('/etc/pairshell-easytier/relay.toml', 0o640)
PY
chown root:pairshell-easytier /etc/pairshell-easytier/relay.toml
cat > "$service" <<'UNIT'
[Unit]
Description=PairShell EasyTier discovery and shared relay
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=pairshell-easytier
Group=pairshell-easytier
StateDirectory=pairshell-easytier
WorkingDirectory=/var/lib/pairshell-easytier
ExecStart=/opt/pairshell-easytier/easytier-core -c /etc/pairshell-easytier/relay.toml -r 127.0.0.1:11019 --rpc-portal-whitelist ::1/128 --disable-env-parsing
Restart=on-failure
RestartSec=3
NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true
PrivateDevices=true
ProtectKernelTunables=true
ProtectKernelModules=true
ProtectControlGroups=true
RestrictSUIDSGID=true
RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX AF_NETLINK
CapabilityBoundingSet=
AmbientCapabilities=
MemoryMax=512M
TasksMax=128
LimitNOFILE=8192

[Install]
WantedBy=multi-user.target
UNIT
systemd-analyze verify "$service"
ufw allow 11010/tcp comment 'PairShell EasyTier TCP'
ufw allow 11010/udp comment 'PairShell EasyTier UDP'
systemctl daemon-reload
systemctl enable --now pairshell-easytier.service
systemctl is-active --quiet pairshell-easytier.service
python3 - <<'PY'
import socket, time
deadline=time.monotonic()+10
while True:
    try:
        with socket.create_connection(('127.0.0.1',11010),timeout=.5):
            break
    except OSError:
        if time.monotonic()>deadline:
            raise SystemExit('Core did not start listening within budget')
        time.sleep(.1)
PY
printf '%s\n' 'RELAY_READY tcp://167.104.165.174:11010 udp://167.104.165.174:11010'
sha256sum /opt/pairshell-easytier/easytier-core
