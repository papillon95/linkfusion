# LinkFusion

[中文](README.md) · **English**

**Use several network connections at once to make downloads faster.**

Most computers use only one connection at a time, even when a network cable, Wi-Fi and a phone hotspot are all available. LinkFusion makes them work together: the many connections that Steam, browsers and download managers open are spread across every network, so the total speed comes close to the sum of them all.

Runs on **macOS 13+** (Apple silicon and Intel) and **Windows 10 / 11** (x64 and ARM). The app follows your system language (Chinese or English) and can be switched in Settings.

## What it does

- **One button**: press "Start boosting" and every program — Steam, browsers, games, download tools — uses all your networks. Nothing to set up in those programs.
- **Clear network status**: each network is shown with a plain name and icon ("Wi-Fi", "iPhone hotspot"), whether it works and how fast it is running. With only one network, it tells you how to add another.
- **Test speed**: downloads over each network by itself, then over all of them together, and shows how many times faster the combination really is (or that it isn't, e.g. when two networks share one broadband line). It picks the fastest test servers from where you are (Cloudflare, or Alibaba / Huawei / Tencent Cloud mirrors in China).
- **Steam example**: a four-step walkthrough that checks each step for you.
- **Self-healing**: a network that drops out is skipped and added back when it recovers.
- **Phone data**: shows how much of your phone's data has been used, warns you at a limit you choose, and can make the phone share less.
- **Update notice**: tells you when a new version is out.
- **Clean uninstall**: puts back the system proxy, routes and DNS settings it changed and leaves nothing behind.
- **For experts**: SOCKS5 / HTTP proxy ports, routing rules, a connection list, network check, diagnostic reports, Clash / Mihomo integration and a command line tool.

## How much faster?

| Your networks | Result |
|---|---|
| Home broadband + phone 5G hotspot | The two added up, e.g. 30 + 15 ≈ 45 MB/s |
| Two broadband lines from different providers | The two added up |
| Cable and Wi-Fi to **the same router** | No gain: it is still one broadband line |
| A download that uses a single connection | One connection uses one network; Steam, browsers and download managers open many |

It is not a VPN, does not lower latency and does not make games less laggy; it adds up bandwidth, which helps downloads and big transfers.

## Download

The installers are on the [Releases page](https://github.com/papillon95/linkfusion/releases) (Mac `.pkg`, Windows x64 and ARM `Setup.exe`); the download links in the [Chinese README](README.md#下载) are a fast mirror in China.

The installers are not signed with paid Apple / Microsoft certificates, so the system asks once:

- **Mac**: if it says the developer cannot be verified, open System Settings → Privacy & Security, scroll down and click "Open Anyway".
- **Windows**: on "Windows protected your PC", click "More info" → "Run anyway". LinkFusion needs administrator rights to create its virtual network adapter and change routes.

## Getting started (Steam as the example)

1. Connect two **different** networks, e.g. cable + phone hotspot (iPhone "Personal Hotspot" or Android "USB tethering"). Cable and Wi-Fi to the same router will not add up.
2. Install: double-click the .pkg (Mac) or Setup.exe (Windows).
3. Click **Start boosting** in the app and download in Steam as usual.

## Uninstall

- **Mac**: `sudo linkfusion uninstall` (or `sudo /Applications/LinkFusion.app/Contents/Helpers/linkfusion uninstall`).
- **Windows**: Settings → Apps → Installed apps → LinkFusion → Uninstall.

Everything it changed is put back. See the [Chinese README](README.md) for the full documentation.

## License

MIT. Windows builds include [Wintun](https://www.wintun.net/) (signed by WireGuard LLC), under its own license.
