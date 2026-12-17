# LinkFusion

**中文** · [English](README.en.md)

**把电脑上的几条网络合在一起用，让下载更快。**

网线、Wi-Fi、手机热点、USB 共享的手机网络……电脑平时只会用其中一条。LinkFusion 让它们同时干活：Steam 下载游戏、浏览器下载大文件、网盘同步时开的那些连接，会被分到每一条网络上一起跑，总速度接近几条网络之和。

支持 **macOS 13+**（Apple 芯片和 Intel）和 **Windows 10 / 11**（x64 和 ARM）。

<p align="center">
  <img src="docs/images/home.jpg" width="720" alt="LinkFusion 首页：一个“加速”大按钮，下面列出正在使用的网络和各自速度">
</p>

## 它能做什么

- **一键加速**：首页只有一个大按钮。打开后，电脑上所有程序（Steam、浏览器、游戏、下载工具、命令行）都会同时用多条网络，程序里什么都不用设置。
- **看得懂的网络状态**：用“家里宽带”“iPhone 个人热点”这样的名字和图标列出每条网络能不能上网、各自跑了多快；只有一条网络时，直接告诉你怎么再连一条。
- **测一下**：先单独测每条网络，再用 LinkFusion 一起测，直接告诉你比只用最快的一条快了几倍；如果几条网络其实是同一条宽带、叠加不了，也会如实说。测速服务器自动挑当前最快的（阿里云、华为云、腾讯云镜像或 Cloudflare），国内国外都测得准。
- **加速下载**：浏览器下载大文件只用一个连接、一条网络。把下载链接粘贴到首页的“加速下载”，LinkFusion 会把文件拆成几段，同时从所有网络下载（快的网络多下，最后一段谁快谁接手），存到“下载”文件夹。命令行是 `linkfusion get 链接`。
- **跟着做的示例**：内置“让 Steam 下载更快”的四步向导，每一步自动检查你的电脑并打 ✓。
- **坏了自动绕开**：每条网络都在后台持续检查，哪条断了就不再往上分连接，恢复后自动加回来；网卡插拔、换 Wi-Fi 一两秒内就能发现（系统一有网络变化就通知），不用重启。
- **把问题说清楚**：两条网络出口是同一个公网地址（多半是同一条宽带）、Wi-Fi 要先在网页上登录（酒店、机场）、Wi-Fi 开着但没连上、网卡插着却没拿到地址，首页都会直接告诉你怎么办；要登录的网络在登录前不会被使用。
- **Windows 不再偷偷断 Wi-Fi**：Windows 默认插着网线时会断开自动连上的 Wi-Fi，导致两条网络叠加不了。LinkFusion 检测到时会提示，一键允许两条同时连接（可随时在设置里关掉，卸载时自动恢复）。
- **省流量**：首页显示手机热点这次用了多少流量，可以设上限，超过时提醒并一键“让手机网络少分一点”；也可以按网站、按程序指定走哪条网络（例如视频走宽带、只让下载用手机流量）。
- **新版本提醒**：有新版本时首页顶部会提示，点一下就下载。
- **卸载干净**：退出或卸载时还原它改过的系统代理、路由和 DNS，不留后台服务和残留文件。
- **给懂行的人**：SOCKS5 / HTTP 代理端口、分流规则、连接列表、网络体检、一键诊断报告、Clash / Mihomo 联动、命令行和本机控制接口，都在“高级”里。

<p align="center">
  <img src="docs/images/steam.jpg" width="720" alt="“示例：Steam 下载”页：四步都打了勾，下面实时显示宽带和手机热点各自的下载速度">
</p>
<p align="center"><sub>两张截图为界面示意，速度数字是演示数据。</sub></p>

## 能快多少？

快多少取决于你接的是什么网络：

| 你的网络 | 效果 |
|---|---|
| 家里宽带 + 手机 5G 热点 | 两条加起来，例如 30 + 15 ≈ 45 MB/s |
| 两条不同运营商的宽带 | 两条加起来 |
| 网线和 Wi-Fi 接的是**同一个路由器** | 没有效果：背后还是同一条宽带 |
| 只开一个连接的下载（单线程） | 一个连接只能走一条网络，不会更快。Steam、多线程下载工具会开多个连接；浏览器下载单个大文件只用一个连接，这时用首页的“加速下载” |

**它不是什么**：不是 VPN、不是翻墙工具，也不会让延迟变低、让游戏不卡；它只把多条网络的带宽合在一起，最适合下载和大文件传输。

## 下载

当前版本 **0.8.1**（测试版，没有 Apple / 微软签名，个人和内部团队使用）：

| 系统 | 下载 | 大小 |
|---|---|---|
| Mac（Apple 芯片和 Intel 通用，macOS 13+） | [LinkFusion-0.8.1.pkg](https://mamahug-1256157831.cos.ap-guangzhou.myqcloud.com/linkfusion/releases/v0.8.1/LinkFusion-0.8.1.pkg) | 21 MB |
| Windows 10 / 11（普通电脑，x64） | [LinkFusion-Setup-0.8.1-windows-amd64.exe](https://mamahug-1256157831.cos.ap-guangzhou.myqcloud.com/linkfusion/releases/v0.8.1/LinkFusion-Setup-0.8.1-windows-amd64.exe) | 32 MB |
| Windows 11 ARM（骁龙笔记本等） | [LinkFusion-Setup-0.8.1-windows-arm64.exe](https://mamahug-1256157831.cos.ap-guangzhou.myqcloud.com/linkfusion/releases/v0.8.1/LinkFusion-Setup-0.8.1-windows-arm64.exe) | 29 MB |

不确定 Windows 选哪个就选 x64。SHA-256 校验值：

```
2b7432d32f03d40f340fd4cf5671180c7b28612d63b3a7323a1d80a632881d81  LinkFusion-0.8.1.pkg
318a855434497b32a1a0c38c33de9cd1c51f788b82a5a7824f14a70f680ef2fa  LinkFusion-Setup-0.8.1-windows-amd64.exe
3c3345516040cb474206256961a50b10d9a8f15fc5dcd15666c572d7f8e8171f  LinkFusion-Setup-0.8.1-windows-arm64.exe
```

### 三步用起来（以让 Steam 下载更快为例）

1. **让电脑同时连上两条不同的网络**：例如插网线的同时连 Wi-Fi，或者用数据线连手机、打开手机的“个人热点”（iPhone）/“USB 网络共享”（安卓）。两条必须是真正不同的线路（宽带 + 手机流量），接同一个路由器的网线和 Wi-Fi 叠加不了。
2. **安装**：Mac 双击 .pkg，一路“继续”，输入开机密码；Windows 双击 Setup.exe，点“是”（出现“Windows 已保护你的电脑”时点“更多信息 → 仍要运行”）。
3. **点首页中间的“开始加速”**，然后照常用 Steam 下载。Steam 里不用做任何设置。左边“示例：Steam 下载”页会一步步检查并实时显示每条网络的速度。

### 第一次打开时系统拦着怎么办

安装包没有 Apple / 微软的付费签名，系统第一次会拦一下，放行一次以后就不会再问：

- **Mac**：双击 .pkg 提示“无法打开，因为无法验证开发者”时，点“好”，然后打开“系统设置 → 隐私与安全性”，往下翻到“已阻止打开 LinkFusion…”，点“仍要打开”，输入开机密码。（也可以在 Finder 里按住 Control 点安装包 → 打开。）
- **Windows**：出现蓝色的“Windows 已保护你的电脑”时，点“更多信息”，再点“仍要运行”。杀毒软件如果提示，选择“允许”。LinkFusion 需要管理员权限，是因为加速时要创建虚拟网卡、修改路由。

想确认下载的文件没被改过，可以对比上面“下载”一节的 SHA-256：Mac 在“终端”里运行 `shasum -a 256 文件名`，Windows 在 PowerShell 里运行 `Get-FileHash 文件名`。

## 安装与卸载

**Mac**：双击 `LinkFusion-0.8.1.pkg`（没有 Apple 开发者签名：第一次要在 Finder 里右键 → 打开，或在“系统设置 → 隐私与安全性”里点“仍要打开”）。它会：

- 把 `LinkFusion.app` 装到“应用程序”，命令行工具在 app 里（`Contents/Helpers/linkfusion`），并在 `/usr/local/bin` 存在时链接为 `linkfusion`；
- 写入默认配置 `/Library/Application Support/LinkFusion/config.json`（已有的保留），装好并启动后台服务（`/Library/LaunchDaemons/com.linkfusion.daemon.plist`）；
- 打开菜单栏图标。重装或升级时先停掉旧版本，设置保留。同时支持 Apple 芯片和 Intel。

卸载：`sudo linkfusion uninstall`（没有链接时用 `sudo /Applications/LinkFusion.app/Contents/Helpers/linkfusion uninstall`）。

**Windows**：双击 `LinkFusion-Setup-0.8.1-windows-amd64.exe`（ARM 电脑用 `-arm64`），它会弹出管理员确认，然后：

- 把界面 `LinkFusion.exe`、命令行 `linkfusion-cli.exe` 和 Wintun 官方签名的 `wintun.dll` 装到 `C:\Program Files\LinkFusion`；
- 写入默认配置 `%ProgramData%\LinkFusion\config.json`，装好并启动 LinkFusion 服务；
- 添加“开始”菜单快捷方式，在“设置 → 应用 → 已安装的应用”里登记。安装程序本身没有签名，SmartScreen 提示时点“更多信息 → 仍要运行”。

卸载：在“已安装的应用”里卸载，或运行 `"C:\Program Files\LinkFusion\LinkFusion-Setup.exe" /uninstall`。加 `/quiet` 不再询问。

**卸载会还原一切**：先让界面和服务正常退出（它们退出时会还原自己改过的系统代理、路由和 DNS），再处理异常退出遗留的记录，然后删除程序、服务、日志、快捷方式、安装记录（Mac 的 pkg 收据、Windows 的注册表项）、Windows 上的 Wintun 驱动，以及机器和当前用户的配置目录。想保留设置以便重装，加 `-keep-config`（Windows 是 `/keep-config`）。

## 图形界面

Mac 双击 `LinkFusion.app`（第一次打开要在“系统设置 → 隐私与安全性”里点“仍要打开”，因为没有 Apple 开发者签名）；Windows 双击 `LinkFusion-App-windows-amd64.exe`。打开后菜单栏或托盘里会出现 LinkFusion 图标：

- **菜单**：当前总速度和可用线路数、开启 / 停止聚合、接管系统代理、打开主窗口、退出。Mac 菜单栏图标旁边会直接显示下载速度。
- **加速（首页）**：一个“开始加速”大按钮（就是虚拟网卡模式，打开后 Steam、浏览器、游戏等所有程序都走多条网络）；用 Wi-Fi / 网线 / 手机图标和名字列出每条网络是否能上网；只有一条网络时提示怎么再连一条；“测一下”先单独测每条网络、再一起测，给出实测快了几倍。
- **示例：Steam 下载**：四步（连两条网络 → 安装 → 开始加速 → 在 Steam 里下载），每一步自动检查电脑当前状态并打 ✓，最后一步实时显示每条网络的下载速度；附“速度没变快？”的常见原因。
- **高级 → 线路与接入**：总下载 / 上传速度、连接数、最近 10 分钟每条线路的速度曲线；每张网卡一行，可以用开关决定它是否参与聚合，直接改权重；三种接入方式（系统代理、虚拟网卡、手动填代理地址）。
- **连接**：正在进行的每条连接：哪个程序、连到哪里、走哪条线路、命中哪条规则、实时速度；可以按线路筛选、搜索。
- **规则**：增删改规则，拖动或用箭头调整顺序，导入 / 导出 JSON。保存后新连接立即生效，不用重启。
- **设置**：端口、系统代理例外、按速度分配、同网站固定线路、DNS 方式、日志级别。

关闭主窗口不会退出，LinkFusion 会继续在菜单栏 / 托盘里运行；要退出请用菜单里的“退出”，退出时会还原系统代理。

界面会自动判断该控制谁：

| 情况 | 界面左下角显示 | 说明 |
| --- | --- | --- |
| 装了后台服务（`linkfusion service install`） | 后台服务模式 | 界面只是遥控器，退出界面不影响服务 |
| 终端里正在运行 `linkfusion` | 命令行模式 | 控制那个进程 |
| 都没有 | 内置模式 | 界面自己运行 LinkFusion，退出界面即停止 |

修改端口、网卡或 DNS 会让聚合重启一次（已有连接不受影响）；规则、权重、按速度分配、同网站固定线路、系统代理开关都是立即生效、不重启。

### 控制接口

界面和命令行通过本机套接字上的 HTTP 接口通信，其他脚本也可以用：后台服务是 `/var/run/linkfusion.sock`（只有 root 和管理员组能连），否则是配置目录下的 `control.sock`（只有当前用户能连）。

```bash
curl --unix-socket ~/Library/Application\ Support/LinkFusion/control.sock http://x/v1/status
```

| 接口 | 作用 |
| --- | --- |
| `GET /v1/status` | 运行状态、每条线路的速度 |
| `GET /v1/connections` | 当前连接 |
| `GET /v1/interfaces` | 所有可用网卡 |
| `GET` / `PUT /v1/config` | 读取 / 修改并保存配置 |
| `POST /v1/start`、`/v1/stop` | 开启 / 停止 |
| `POST /v1/system-proxy` | `{"enabled": true}` 接管或还原系统代理 |
| `GET /v1/diagnose` | 网络体检，`?bind=0` 不测网卡绑定（5–30 秒） |
| `GET /v1/report` | 诊断报告（zip） |
| `GET /v1/clash` | Clash / Mihomo 联动配置 |
| `POST /v1/tun` | `{"enabled": true}` 开启或关闭虚拟网卡模式（核心会重启；开不了时自动回到代理模式） |

## 快速开始

```bash
./linkfusion list            # 有哪些网卡可用，各自的 DNS
./linkfusion check           # 每张网卡能否出网，出口 IP 和延迟
./linkfusion                 # 启动：SOCKS5 127.0.0.1:10800，HTTP 127.0.0.1:10801
./linkfusion -system-proxy   # 启动并把系统代理指向 LinkFusion，退出时还原
```

不开 `-system-proxy` 时，把下载工具的代理设成 `socks5://127.0.0.1:10800` 或 `http://127.0.0.1:10801`。终端每 2 秒打印一次每条线路的速率，按 Ctrl+C 退出时打印总流量。

## 命令

| 命令 | 作用 |
| --- | --- |
| `run`（默认） | 前台运行 |
| `list` | 列出可用网卡和各自的 DNS 服务器 |
| `check` | 检查每张网卡的出口 IP 和延迟 |
| `restore` | 还原上次异常退出时留下的系统代理、路由和 DNS 设置 |
| `config init` / `config path` | 生成默认配置文件 / 显示配置文件位置 |
| `service install` / `uninstall` / `status` | 安装为开机自启的后台服务（需要 sudo 或管理员） |
| `doctor` | 网络体检：每条线路的延迟、丢包、抖动、DNS、网关、出口 IP，以及网卡绑定是否生效。`-quick` 跳过绑定测试，`-json` 输出 JSON；有严重问题时退出码为 2 |
| `report` | 生成诊断报告 zip（`-o` 指定位置） |
| `get` | 加速下载一个文件：拆成几段同时从所有网络下载。`linkfusion get 链接 [-o 保存位置] [-if en0,en4]`；网站不支持分段时退回单条网络 |
| `clash` | 打印 Clash / Mihomo 联动配置 |
| `ctl` | 控制正在运行的 LinkFusion：`status [-json]`、`start`、`stop`、`tun on\|off`、`proxy on\|off`；默认找后台服务，`-user` 指定当前用户的界面或 `run` |
| `uninstall` | 彻底卸载并还原所有设置（需要 sudo 或管理员；`-yes` 不询问，`-keep-config` 保留配置） |
| `version` | 版本号 |

`run` 的参数（写了就覆盖配置文件里的值）：

| 参数 | 作用 | 例子 |
| --- | --- | --- |
| `-config` | 配置文件路径 | `-config ./my.json` |
| `-if` | 只用指定的网卡 | `-if en0,en4`（Windows 写网卡名，如 `-if "以太网,WLAN"`） |
| `-weights` | 手动权重，和自动测速相乘 | `-weights en4=3,en0=1` |
| `-sticky` | 同一网站在一段时间内固定走一条线路（默认关闭） | `-sticky 60s` |
| `-system-proxy` | 接管系统代理 | |
| `-tun` | 虚拟网卡模式（需要 sudo / 管理员） | `tun` |
| `-socks` / `-http` | 监听地址，`off` 表示关闭 | `-http off` |
| `-stats` | 状态打印间隔，0 不打印 | `-stats 5s` |
| `-v` | 调试日志，会打印每条连接命中了哪条规则 | |

## 配置文件

默认位置：macOS `~/Library/Application Support/LinkFusion/config.json`，Windows `%AppData%\LinkFusion\config.json`。作为服务运行时：macOS `/Library/Application Support/LinkFusion/config.json`，Windows `%ProgramData%\LinkFusion\config.json`。文件不存在时使用默认值。

```json
{
  "socks": "127.0.0.1:10800",
  "http": "127.0.0.1:10801",
  "interfaces": [],
  "weights": {"en4": 2},
  "adaptive": true,
  "sticky": "0s",
  "systemProxy": false,
  "dns": {"mode": "link"},
  "rules": [
    {"match": "process:WeChat",                 "action": "interface:en4"},
    {"match": "domain-suffix:corp.example.com", "action": "direct"},
    {"match": "domain-keyword:tracker",         "action": "reject"},
    {"match": "ip-cidr:10.0.0.0/8",             "action": "direct"},
    {"match": "port:22",                        "action": "interface:en4"}
  ]
}
```

拼错字段名、规则写错时，程序会拒绝启动并指出哪一条有问题。

### 分流规则

从上到下匹配，**第一条命中的规则生效**，都不命中就聚合。

| 匹配方式 | 说明 |
| --- | --- |
| `process:名字` | 发起连接的程序（不区分大小写，Windows 可省略 `.exe`） |
| `domain:` / `domain-suffix:` / `domain-keyword:` | 完整域名 / 域名后缀（按整段匹配）/ 包含关键词 |
| `ip-cidr:` | IP 段，也可写单个 IP |
| `port:` | 端口或范围，如 `port:6000-7000` |

| 动作 | 说明 |
| --- | --- |
| `aggregate` | 聚合，分配到各线路（默认） |
| `direct` | 不经过 LinkFusion 选线，走系统默认路由 |
| `interface:网卡名` | 固定走某张网卡；网卡不在时连接失败，不会悄悄换线路 |
| `reject` | 拒绝（HTTP 返回 403，SOCKS5 返回“规则不允许”） |

内置规则排在你的规则之后（`"builtinRules": false` 关闭）：局域网和私有地址直连；视频会议（Zoom、Teams、飞书、钉钉、腾讯会议等）直连；其他代理和加速器（Clash、v2rayN、sing-box、UU、迅游、雷神等）直连，避免套娃。

### DNS

| `dns.mode` | 说明 |
| --- | --- |
| `link`（默认） | 每条线路用自己网卡的 DNS 解析，解析出的地址最适合这条线路；网卡没有 DNS 时用 `fallback` |
| `doh` | 每条线路各自用 DoH（默认 `https://223.5.5.5/dns-query` 和 `https://1.1.1.1/dns-query`）解析，失败不会退回明文 |
| `system` | 用系统 DNS |

## 系统代理与恢复

开启 `systemProxy` 后，LinkFusion 会先把当前设置保存到配置目录下的 `sysproxy-state.json`，再修改系统代理；正常退出时按原样还原（包括原来的 PAC 地址和例外列表）。如果进程被强行结束或电脑断电，下次启动时会先还原，也可以手动运行 `linkfusion restore`。

- macOS：用 `networksetup` 修改所有已启用网络服务的 HTTP、HTTPS、SOCKS 代理，**需要管理员权限**，请用 `sudo` 运行或安装为服务。
- Windows：修改当前用户的 Internet 设置，不需要管理员。作为 Windows 服务运行时不修改系统代理（服务账户改不到用户的设置），见“已知限制”。

## 虚拟网卡模式

开启后（命令行 `-tun`、配置 `"tun": true`、界面首页或托盘里的“虚拟网卡模式”开关），LinkFusion 会：

1. 新建一块虚拟网卡（Mac 是 `utunN`，Windows 是名为 LinkFusion 的 Wintun 网卡），地址 198.18.0.1。
2. 加两条路由 `0.0.0.0/1` 和 `128.0.0.0/1` 指向它（机器有 IPv6 时再加 `::/1`、`8000::/1`）。它们比默认路由更具体，所以所有流量都进虚拟网卡；原来的默认路由不动，局域网网段仍走原网卡。
3. 把系统 DNS 改成 198.18.0.2。这个 DNS 给每个域名分配一个 198.18.0.0/15 里的假地址并记住对应关系；程序连假地址时，LinkFusion 还原出域名，按规则选线路，再在那条线路上解析真实地址。所以按域名的分流规则对所有程序都有效，DNS 也不会从别的网卡漏出去。发往任何地址 53 端口的 DNS 查询都会被接管。Windows 会同时向所有网卡的 DNS 发查询，所以在 Windows 上还会用系统防火墙（WFP）挡住其他程序直接发往实体网卡 DNS 的查询；这些拦截规则跟着 LinkFusion 进程走，进程退出（包括崩溃）时由系统自动撤销。
4. 进程规则照常生效（通过连接的端口查出程序）。

“直连”的流量会绑定到原来的默认网卡，不会再绕回虚拟网卡。`.local`、单段主机名、MX/TXT 等记录用原网卡的 DNS 真实解析。

开启前会先检查：如果已经有别的 VPN 或虚拟网卡占着默认路由（`utun`、`ipsec`、`ppp` 等），LinkFusion 拒绝开启，请先关掉那个 VPN。

**恢复**：修改前把原 DNS 设置保存到配置目录下的 `tun-state.json`。正常停止时还原 DNS、删掉路由和虚拟网卡；被强行结束时，虚拟网卡和路由随进程消失，DNS 在下次启动时自动还原，或手动运行 `sudo linkfusion restore`。Windows 上的地址、路由都用 `store=active` 设置，重启电脑也会清掉。

需要管理员权限：Mac 上用 `sudo` 运行或装成后台服务；Windows 上以管理员运行或装成服务。Windows 安装程序已附带 `wintun.dll`；单独使用命令行版时，要把它（`third_party/wintun/<架构>/wintun.dll`，和程序架构一致）放在程序旁边。

## Windows 验收包

`./scripts/build-windows-acceptance.sh` 生成 `dist/LinkFusion-Windows-Acceptance-<版本>.zip`。在 Windows 上解压后双击 `Run-Acceptance.cmd`，它会自动完成以下步骤（约 5 分钟）：

1. 记录安装前的系统状态，然后安装；
2. 检查服务、代理端口、多线路分流、体检、诊断报告、Clash 配置；
3. 测试系统代理：开启、关闭后还原、被强行结束后用 restore 还原；
4. 测试虚拟网卡模式：DNS 接管（含不能绕过 LinkFusion 直接问实体网卡的 DNS）、不设代理的程序走聚合、服务崩溃后自动重启、关闭后还原；
5. 打开界面，请你按提示点“开始加速”、“测一下”，看一眼 Steam 示例页，并照抄测速结果；
6. 卸载，再记录一次，和安装前逐项对比。

结果打包为桌面上的 `LinkFusion-验收-<时间>.zip`。脚本在 `packaging/windows/acceptance/`。

## 网络体检与诊断报告

主窗口的“体检”页（或 `linkfusion doctor`）逐条线路检查：

- **延迟、丢包、抖动**：通过这条线路向 `1.1.1.1:443`、`223.5.5.5:443` 各做 5 次 TCP 握手；
- **DNS**：用这条线路自己的 DNS 解析两个域名；**网关**：路由表里这张网卡的默认网关；**出口 IP**：通过这条线路访问 Cloudflare 的 trace 页面；
- **网卡绑定**：通过这条线路下载约 2 MB，再看这张网卡的接收计数是否增加了相应的量。没增加说明流量其实从别的网卡出去了（绑定没生效）。

另外检查：只有一条线路、多条线路出口 IP 相同（可能是同一条宽带）、异常退出遗留的系统代理或路由/DNS、和其他 VPN 的冲突。

**诊断报告**（体检页的“一键生成”，保存到桌面；或 `linkfusion report`）是一个 zip：体检结果、本机网卡/路由/DNS/代理设置、配置文件、还原记录和服务日志末尾。**不包含**访问过哪些网站（连接列表），**包含**本机 IP 地址和网卡名，发给别人前请留意。

## Clash / Mihomo 联动

Clash 开着 TUN 或系统代理时，所有流量都先进 Clash，再由 Clash 连到代理节点。只要让 Clash 连节点的这一步经过 LinkFusion，就能多条网络一起用。体检页下方（或 `linkfusion clash`）会按当前端口生成配置：

```yaml
proxies:
  - name: LinkFusion
    type: socks5
    server: 127.0.0.1
    port: 10800
    udp: true
# 在每个节点下加：dialer-proxy: LinkFusion
# 订阅的节点在 proxy-providers 下加：override: { dialer-proxy: LinkFusion }
```

需要 Mihomo（Clash Meta）内核。内置规则里“Clash 等代理软件直连”只对虚拟网卡接管的流量生效，所以 Clash 主动连到 LinkFusion SOCKS5 端口的流量照常聚合。一个节点连接只走一条线路，同时开多个连接才能叠加。

## 后台服务

```bash
sudo ./linkfusion service install     # macOS：写入 /Library/LaunchDaemons 并启动，开机自启
sudo ./linkfusion service status
sudo ./linkfusion service uninstall
```

Windows 在“以管理员身份运行”的终端里执行同样的命令（不需要 sudo）。服务意外退出后会自动重启。macOS 的日志在 `/Library/Logs/LinkFusion.log`。安装前请先把程序放到固定位置，服务记录的是程序的绝对路径。

## 原理

| 平台 | 把连接固定到某张网卡 | 识别发起连接的程序 |
| --- | --- | --- |
| macOS | `IP_BOUND_IF` / `IPV6_BOUND_IF`，并绑定源地址 | libproc 查找持有该连接的进程 |
| Windows | `IP_UNICAST_IF` / `IPV6_UNICAST_IF`，并绑定源地址 | `GetExtendedTcpTable` 查进程号 |

调度：按“活动连接数 ÷（手动权重 × 实测能力）”挑最空闲的线路。实测能力取每条线路近期的峰值下载速度，每秒衰减 3%；还没测到速度的线路按平均值算；最慢的线路至少保留最快线路 20% 的份额，以便继续测速。

故障切换：每 2 秒对 `1.1.1.1:443` 和 `223.5.5.5:443` 做 TCP 握手探测，连续 2 次失败（约 4 秒）就停用这条线路，新连接改走其他线路；恢复后以一半权重试用 30 秒。断开的线路上还卡着的连接（包括游戏等 UDP），3 秒没收到数据就主动断开，让程序马上重连到别的线路。一条线路 6 秒连不上某个网站就换下一条，不会让程序干等。某个网站在一条线路上连续失败 3 次，30 分钟内不再用这条线路连它。每 3 秒重新扫描网卡，插上或拔掉网卡会自动加入或移除。

## 构建

需要 Go 1.27 或以上。依赖 `golang.org/x/sys` 和界面框架 Wails v3（都是宽松许可证）。macOS 版需要 Xcode 命令行工具（cgo）。界面是纯 HTML / CSS / JS，不需要 npm。

```bash
go test ./...
./scripts/build-mac-app.sh                       # 生成 dist/LinkFusion.app（通用二进制，ad-hoc 签名）
./scripts/build-mac-pkg.sh                       # 生成 dist/LinkFusion-<版本>.pkg
./scripts/build-windows-setup.sh                 # 生成 dist/LinkFusion-Setup-<版本>-windows-{amd64,arm64}.exe
./scripts/build-windows-acceptance.sh            # 生成 Windows 验收包 zip
go build -o bin/linkfusion ./cmd/linkfusion      # 命令行
GOOS=windows GOARCH=amd64 go build -ldflags "-H windowsgui" -o dist/LinkFusion-App-windows-amd64.exe ./cmd/linkfusion-app
GOOS=windows GOARCH=amd64 go build -o dist/linkfusion-windows-amd64.exe ./cmd/linkfusion
```

调试界面时可以不开窗口，用浏览器打开：`linkfusion-app -web 127.0.0.1:18900 -dir /tmp/lf-test -assets cmd/linkfusion-app/frontend`（`-dir` 让它使用单独的配置目录，`-assets` 直接读磁盘上的页面，改完刷新即可）。地址后加 `?os=windows` 可预览 Windows 外观。

## 目录

```
cmd/linkfusion      命令行入口
cmd/linkfusion-app  图形界面（Wails，页面在 frontend/ 里）
cmd/linkfusion-setup  Windows 安装 / 卸载程序
packaging/macos     pkg 的安装前后脚本
packaging/windows   Windows 一键验收脚本
third_party/wintun  Wintun 0.14.1 官方签名的 wintun.dll 和许可证
scripts/upload-cos.mjs  把安装包传到腾讯云 COS 并打印下载地址
internal/nic        网卡发现、绑定、读取每张网卡的 DNS
internal/dns        按线路的 DNS / DoH 解析器
internal/engine     调度器、健康检查、自动测速、流量统计
internal/rules      分流规则与内置规则
internal/procinfo   识别发起连接的程序
internal/proxy      SOCKS5（含 UDP）与 HTTP 代理
internal/core       把以上部分组装起来；网卡热插拔、连接列表、运行中改配置
internal/control    本机控制接口（界面和命令行共用）
internal/config     配置文件
internal/sysproxy   系统代理接管与还原
internal/tunstack   虚拟网卡上的用户态网络栈（gVisor），把 IP 包还原成 TCP/UDP 连接
internal/fakeip     假地址 DNS
internal/tunmode    路由与系统 DNS 的接管、冲突检测与还原
internal/service    launchd / Windows 服务
internal/diag       网络体检与诊断报告
internal/install    卸载还原、Windows 安装
```

## 已知限制

- 虚拟网卡模式下 `ping` 的回应来自 LinkFusion 本身，不代表目标真的可达（ICMP 不经过线路）。
- 网页浏览、视频流这类单个加密连接没法拆开，只能走一条网络；“加速下载”只对能直接下载的链接有效（需要网站支持分段下载，绝大多数下载站和网盘直链都支持）。
- 虚拟网卡模式下 UDP 同时最多 2048 个会话，超过时关掉最久没动的那个（BT 的 DHT 这类会话关掉没有影响）。
- 两条网络“出口相同”的提示看的是公网地址：有些公司网络会让不同线路从同一个出口出去，这时叠加效果确实有限。
- SOCKS5 UDP 不支持分片（几乎没有客户端用到）。
- Windows 版每次改动都会在 GitHub 的 Windows 云主机上自动验收（安装、代理、虚拟网卡、DNS 拦截、卸载不留残留），但云主机只有一条网络：两条网络叠加、“允许网线和 Wi-Fi 同时连接”的实际效果，要按 [docs/真机测试.md](docs/真机测试.md) 在真机上确认。
- Windows 安装程序是控制台窗口，不是图形向导。
- 网卡绑定测试用的下载地址是 Cloudflare（`speed.cloudflare.com`），在访问不到它的网络里会显示“无法判断”。
- Windows 作为服务运行时，系统代理开关不生效（服务账户改不到用户设置）；请在内置模式下使用系统代理，或手动设置。
- Mac 上“接管系统代理”需要管理员权限：内置模式下（普通用户）会失败并提示，装成后台服务后可用。
- 应用没有 Apple 开发者签名和公证，只适合内部使用。

## 开发历程

第 1、2 期是命令行版本。第 3 期加上了图形界面：Mac 菜单栏 / Windows 托盘图标加一个主窗口，日常操作不用再开终端。第 4 期加上了虚拟网卡模式：不认代理设置的程序（游戏、`curl --noproxy`、各种命令行工具）也会被聚合。第 5 期加上了安装包和卸载、网络体检、一键诊断报告和 Clash / Mihomo 联动，并重新设计了界面、加入使用指南。第 6 期是 Windows 真机验收：一键验收包和供脚本使用的 `ctl` 命令；并把界面简化成普通人能用的“一个加速按钮”，加了“让 Steam 下载更快”的示例页。

## 许可证

MIT，见 [LICENSE](LICENSE)。`third_party/wintun` 里的 wintun.dll 按它自己的许可证（[third_party/wintun/LICENSE.txt](third_party/wintun/LICENSE.txt)）原样分发。
