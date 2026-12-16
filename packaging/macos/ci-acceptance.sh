#!/bin/bash
# Mac acceptance run for CI (GitHub's macOS machines): install the pkg,
# check the service, the proxy and TUN mode, uninstall, and check nothing
# is left behind. Prints a result line per check; exits 1 if any failed.
#   sudo bash packaging/macos/ci-acceptance.sh dist/LinkFusion-<version>.pkg
set -uo pipefail
PKG=$1
CLI=/Applications/LinkFusion.app/Contents/Helpers/linkfusion
OUT=${OUT:-results-mac}
mkdir -p "$OUT"
fails=0
check() { # check ID NAME CONDITION-EXIT-CODE DETAIL
  if [ "$3" = 0 ]; then echo "[通过] $1 $2  $4"; else echo "[失败] $1 $2  $4"; fails=$((fails + 1)); fi
  echo -e "$1\t$2\t$([ "$3" = 0 ] && echo 通过 || echo 失败)\t$4" >> "$OUT/results.tsv"
}
wait_for() { # wait_for SECONDS COMMAND...
  local end=$((SECONDS + $1)); shift
  until "$@" >/dev/null 2>&1; do [ $SECONDS -ge $end ] && return 1; sleep 1; done
}
snap() {
  netstat -rn -f inet | awk 'NR>4{print $1, $2, $4}' | grep -v '^224\|^255' | sort -u > "$OUT/routes-$1.txt"
  scutil --dns | grep 'nameserver\[' | sort -u > "$OUT/dns-$1.txt"
  networksetup -listallnetworkservices | tail -n +2 | while read -r s; do
    echo "$s: $(networksetup -getsocksfirewallproxy "$s" | head -1) $(networksetup -getwebproxy "$s" | head -1)"; done > "$OUT/proxy-$1.txt"
  ls -d /Applications/LinkFusion.app "/Library/Application Support/LinkFusion" /Library/LaunchDaemons/com.linkfusion.daemon.plist /usr/local/bin/linkfusion 2>/dev/null > "$OUT/files-$1.txt"
}
http_code() { curl -s -o /dev/null -m 20 -w '%{http_code}' "$@" https://www.apple.com/; }

echo "== 0. 环境"; sw_vers; uname -m
snap before

echo "== 1. 安装"
installer -pkg "$PKG" -target / > "$OUT/install.txt" 2>&1
check 1.1 安装程序成功 $? "$(tail -1 "$OUT/install.txt")"
[ -x "$CLI" ]; check 1.2 装好了命令行工具 $? "$CLI"
wait_for 20 "$CLI" ctl status; check 1.3 后台服务在运行 $? "$(launchctl print system/com.linkfusion.daemon 2>/dev/null | grep -m1 'state =')"

echo "== 2. 代理"
st=$("$CLI" ctl status -json 2>&1); echo "$st" > "$OUT/status.json"
socks=$(echo "$st" | python3 -c 'import sys,json;print(json.load(sys.stdin).get("socks",""))' 2>/dev/null)
http=$(echo "$st" | python3 -c 'import sys,json;print(json.load(sys.stdin).get("http",""))' 2>/dev/null)
c=$(http_code -x "socks5h://${socks:-127.0.0.1:10800}"); [[ $c =~ ^(200|301|302)$ ]]; check 2.1 经SOCKS5代理上网 $? "HTTP $c"
c=$(http_code -x "http://${http:-127.0.0.1:10801}"); [[ $c =~ ^(200|301|302)$ ]]; check 2.2 经HTTP代理上网 $? "HTTP $c"
"$CLI" doctor -json > "$OUT/doctor.json" 2>/dev/null; [ -s "$OUT/doctor.json" ]; check 2.3 体检能运行 $? ""

echo "== 3. 虚拟网卡"
"$CLI" ctl tun on > "$OUT/tun-on.txt" 2>&1
wait_for 30 sh -c "'$CLI' ctl status -json | grep -q '\"tun\": \"utun'"; check 3.1 开启虚拟网卡模式 $? "$(cat "$OUT/tun-on.txt")"
ip=$(dscacheutil -q host -a name www.apple.com | awk '/ip_address/{print $2; exit}')
[[ $ip =~ ^198\.(18|19)\. ]]; check 3.2 DNS由LinkFusion接管 $? "www.apple.com → $ip"
c=$(http_code --noproxy '*'); [[ $c =~ ^(200|301|302)$ ]]; check 3.3 不设代理的程序也能上网 $? "HTTP $c"
if [ "$c" != 200 ] && [ "$c" != 301 ] && [ "$c" != 302 ]; then
  { netstat -rn; ifconfig; scutil --dns; "$CLI" ctl status -json; tail -100 /Library/Logs/LinkFusion.log; } > "$OUT/tun-diag.txt" 2>&1
fi
"$CLI" ctl tun off > /dev/null 2>&1
wait_for 30 sh -c "! '$CLI' ctl status -json | grep -q '\"tun\": \"utun'"; check 3.4 关闭虚拟网卡模式 $? ""
c=$(http_code --noproxy '*'); [[ $c =~ ^(200|301|302)$ ]]; check 3.5 关闭后直接上网正常 $? "HTTP $c"
cp /Library/Logs/LinkFusion.log "$OUT/service.log" 2>/dev/null

echo "== 4. 卸载"
"$CLI" uninstall -yes > "$OUT/uninstall.txt" 2>&1; check 4.1 卸载成功 $? "$(tail -1 "$OUT/uninstall.txt")"
sleep 2
[ ! -e /Applications/LinkFusion.app ]; check 4.2 程序已删除 $? ""
! launchctl print system/com.linkfusion.daemon >/dev/null 2>&1; check 4.3 后台服务已删除 $? ""
snap after
d=$(for f in routes dns proxy files; do diff "$OUT/$f-before.txt" "$OUT/$f-after.txt" | sed "s/^/[$f] /"; done | grep '^\[.*\] [<>]')
[ -z "$d" ]; check 4.4 卸载后与安装前一致 $? "$(echo "$d" | head -5 | tr '\n' ' ')"

echo "== 结果：失败 $fails 项"
[ $fails -eq 0 ]
