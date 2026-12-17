# LinkFusion Windows 验收脚本（第 6 期）
# 由 Run-Acceptance.cmd 启动。全程自动：记录系统状态 → 安装 → 逐项检查 →
# 卸载 → 再记录一次并对比。结果写到桌面的 LinkFusion-验收-<时间>.zip。
# 只修改 LinkFusion 自己的东西；系统代理、路由、DNS 在测试中被改动后都会还原并核对。
# 兼容 Windows PowerShell 5.1（Windows 10/11 自带）。
# -CI：无人值守（GitHub Actions 用）：跳过人工界面检查，不等回车，有失败项时退出码为 1。
# -OutDir：结果放到这个目录，默认是桌面。
param([switch]$CI, [string]$OutDir)

$ErrorActionPreference = 'Continue'
$ProgressPreference = 'SilentlyContinue'
# LinkFusion 的程序输出 UTF-8；不设置的话中文 Windows 会按 GBK 解码成乱码
[Console]::OutputEncoding = [Text.Encoding]::UTF8
$OutputEncoding = [Text.Encoding]::UTF8
$here = Split-Path -Parent $MyInvocation.MyCommand.Path

# ---------- 管理员权限 ----------
$id = [Security.Principal.WindowsIdentity]::GetCurrent()
if (-not ([Security.Principal.WindowsPrincipal]$id).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
    if ($CI) { Write-Host '需要管理员权限'; exit 1 }
    Write-Host '需要管理员权限，正在请求…'
    Start-Process powershell.exe -Verb RunAs -ArgumentList @('-NoProfile', '-ExecutionPolicy', 'Bypass', '-File', "`"$PSCommandPath`"")
    exit
}

$stamp = Get-Date -Format 'yyyyMMdd-HHmmss'
$desktop = if ($OutDir) { New-Item -ItemType Directory -Path $OutDir -Force | Out-Null; (Resolve-Path $OutDir).Path } else { [Environment]::GetFolderPath('Desktop') }
$out = Join-Path $desktop "LinkFusion-验收-$stamp"
New-Item -ItemType Directory -Path $out -Force | Out-Null
Start-Transcript -Path (Join-Path $out 'log.txt') | Out-Null

$arch = if ($env:PROCESSOR_ARCHITECTURE -eq 'ARM64') { 'arm64' } else { 'amd64' }
$setup = Get-ChildItem -Path $here -Filter "LinkFusion-Setup-*-windows-$arch.exe" | Select-Object -First 1
$dir = Join-Path $env:ProgramFiles 'LinkFusion'
$cli = Join-Path $dir 'linkfusion-cli.exe'
$machineCfg = Join-Path $env:ProgramData 'LinkFusion'
$userCfg = Join-Path $env:APPDATA 'LinkFusion'
$shortcut = Join-Path $env:ProgramData 'Microsoft\Windows\Start Menu\Programs\LinkFusion.lnk'
$uninstKey = 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\LinkFusion'
$inetKey = 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Internet Settings'
$curl = Join-Path $env:SystemRoot 'System32\curl.exe'
$bigFile = 'https://speed.cloudflare.com/__down?bytes=25000000'

$results = New-Object System.Collections.Generic.List[object]
function Check([string]$id, [string]$name, [bool]$ok, [string]$detail = '') {
    $r = if ($ok) { '通过' } else { '失败' }
    $results.Add([pscustomobject]@{ 编号 = $id; 项目 = $name; 结果 = $r; 说明 = $detail })
    $color = if ($ok) { 'Green' } else { 'Red' }
    Write-Host ("[{0}] {1} {2}  {3}" -f $r, $id, $name, $detail) -ForegroundColor $color
}
function Note([string]$id, [string]$name, [string]$detail) {
    $results.Add([pscustomobject]@{ 编号 = $id; 项目 = $name; 结果 = '信息'; 说明 = $detail })
    Write-Host ("[信息] {0} {1}  {2}" -f $id, $name, $detail) -ForegroundColor Cyan
}
function Step([string]$t) { Write-Host ''; Write-Host "===== $t =====" -ForegroundColor Yellow }

function Wait-Until([scriptblock]$cond, [int]$seconds) {
    $deadline = (Get-Date).AddSeconds($seconds)
    while ((Get-Date) -lt $deadline) {
        if (& $cond) { return $true }
        Start-Sleep -Milliseconds 500
    }
    return [bool](& $cond)
}

function Get-LFStatus([switch]$User) {
    $a = @('ctl')
    if ($User) { $a += '-user' }
    $a += @('status', '-json')
    $json = & $cli @a 2>$null
    if ($LASTEXITCODE -ne 0 -or -not $json) { return $null }
    try { return ($json -join "`n") | ConvertFrom-Json } catch { return $null }
}

function Http-Code([string[]]$extra, [string]$url = 'https://www.apple.com/') {
    $code = & $curl -s -o NUL -m 20 -w '%{http_code}' @extra $url 2>$null
    return "$code"
}

# 同时开 8 个下载，每秒记录每条线路的连接数和速度，返回 名字 → 最大连接数/最大速度
function Test-Spread([string[]]$curlArgs, [string]$label) {
    $procs = @()
    for ($i = 0; $i -lt 8; $i++) {
        $a = @('-s', '-o', 'NUL', '-m', '25') + $curlArgs + @("$bigFile&n=$i")
        $procs += Start-Process -FilePath $curl -ArgumentList $a -PassThru -WindowStyle Hidden
    }
    $seen = @{}
    for ($t = 0; $t -lt 15; $t++) {
        Start-Sleep -Seconds 1
        $st = Get-LFStatus
        if (-not $st) { continue }
        foreach ($l in $st.links) {
            if (-not $seen.ContainsKey($l.Name)) { $seen[$l.Name] = @{ Active = 0; Rx = 0.0 } }
            if ($l.Active -gt $seen[$l.Name].Active) { $seen[$l.Name].Active = $l.Active }
            if ($l.RxRate -gt $seen[$l.Name].Rx) { $seen[$l.Name].Rx = [double]$l.RxRate }
        }
    }
    $procs | ForEach-Object { if (-not $_.HasExited) { Stop-Process -Id $_.Id -Force -ErrorAction SilentlyContinue } }
    $parts = $seen.Keys | Sort-Object | ForEach-Object { '{0}: 最多 {1} 个连接, 峰值 {2:N1} MB/s' -f $_, $seen[$_].Active, ($seen[$_].Rx / 1MB) }
    return @{ Seen = $seen; Text = ($parts -join '；') }
}

# ---------- 系统状态快照 ----------
function Snap([string]$name) {
    $d = Join-Path $out "snap-$name"
    New-Item -ItemType Directory -Path $d -Force | Out-Null
    Get-NetRoute -AddressFamily IPv4 -ErrorAction SilentlyContinue |
        Where-Object { $_.DestinationPrefix -notmatch '^(224\.|255\.255\.255\.255)' } |
        ForEach-Object { '{0} via {1} on {2}' -f $_.DestinationPrefix, $_.NextHop, $_.InterfaceAlias } |
        Sort-Object -Unique | Set-Content -Encoding UTF8 (Join-Path $d 'routes.txt')
    Get-DnsClientServerAddress -AddressFamily IPv4 -ErrorAction SilentlyContinue |
        ForEach-Object { '{0}: {1}' -f $_.InterfaceAlias, ($_.ServerAddresses -join ',') } |
        Sort-Object | Set-Content -Encoding UTF8 (Join-Path $d 'dns.txt')
    $p = Get-ItemProperty -Path $inetKey -ErrorAction SilentlyContinue
    @("ProxyEnable=$($p.ProxyEnable)", "ProxyServer=$($p.ProxyServer)", "ProxyOverride=$($p.ProxyOverride)", "AutoConfigURL=$($p.AutoConfigURL)") |
        Set-Content -Encoding UTF8 (Join-Path $d 'proxy.txt')
    (netsh winhttp show proxy) -join "`n" | Set-Content -Encoding UTF8 (Join-Path $d 'winhttp.txt')
    Get-NetAdapter -IncludeHidden -ErrorAction SilentlyContinue | ForEach-Object { '{0} | {1}' -f $_.Name, $_.InterfaceDescription } |
        Sort-Object | Set-Content -Encoding UTF8 (Join-Path $d 'adapters.txt')
    Get-NetIPInterface -AddressFamily IPv4 -ErrorAction SilentlyContinue | ForEach-Object { '{0} metric={1}' -f $_.InterfaceAlias, $_.InterfaceMetric } |
        Sort-Object | Set-Content -Encoding UTF8 (Join-Path $d 'metrics.txt')
    $things = @()
    foreach ($pth in @($dir, $machineCfg, $userCfg, $shortcut, (Join-Path $env:APPDATA 'LinkFusion.exe'), (Join-Path $env:LOCALAPPDATA 'LinkFusion'))) { $things += ('{0} exists={1}' -f $pth, (Test-Path $pth)) }
    $things += ('uninstall key exists={0}' -f (Test-Path $uninstKey))
    $things += ('service: {0}' -f ((Get-Service -Name LinkFusion -ErrorAction SilentlyContinue | ForEach-Object { $_.Status }) -join ''))
    $things += ('wintun driver packages: {0}' -f ((pnputil /enum-drivers | Select-String -SimpleMatch 'wintun.inf').Count))
    $things += ('processes: {0}' -f ((Get-Process -Name LinkFusion, linkfusion-cli -ErrorAction SilentlyContinue | ForEach-Object { $_.Name }) -join ','))
    $things | Set-Content -Encoding UTF8 (Join-Path $d 'files.txt')
}

function Compare-Snap([string]$a, [string]$b) {
    $diffs = @()
    foreach ($f in @('routes', 'dns', 'proxy', 'winhttp', 'adapters', 'metrics', 'files')) {
        $x = Get-Content (Join-Path $out "snap-$a\$f.txt") -ErrorAction SilentlyContinue
        $y = Get-Content (Join-Path $out "snap-$b\$f.txt") -ErrorAction SilentlyContinue
        if ($null -eq $x) { $x = @() }
        if ($null -eq $y) { $y = @() }
        $c = Compare-Object -ReferenceObject $x -DifferenceObject $y
        if ($c) {
            $lines = $c | ForEach-Object { if ($_.SideIndicator -eq '<=') { "  - $($_.InputObject)" } else { "  + $($_.InputObject)" } }
            $diffs += "[$f]"
            $diffs += $lines
        }
    }
    return $diffs
}

# =====================================================================
Step '0. 环境'
$os = Get-CimInstance Win32_OperatingSystem
Note '0.1' '系统' ('{0} {1} build {2}，{3}' -f $os.Caption, $os.OSArchitecture, $os.BuildNumber, $arch)
$ups = Get-NetAdapter -ErrorAction SilentlyContinue | Where-Object { $_.Status -eq 'Up' -and $_.HardwareInterface }
Note '0.2' '已连接的物理网卡' (($ups | ForEach-Object { "$($_.Name) ($($_.InterfaceDescription))" }) -join '；')
Check '0.3' '找到安装程序' ([bool]$setup) $(if ($setup) { $setup.Name } else { "目录里没有 LinkFusion-Setup-*-windows-$arch.exe" })
Check '0.4' '系统自带 curl.exe' (Test-Path $curl) $curl
$hadInstall = Test-Path $dir
if ($hadInstall) { Note '0.5' '已有旧版本' "$dir 已存在：安装会覆盖它，卸载后对比可能不完全一致" }
if (-not $setup) { Stop-Transcript | Out-Null; if (-not $CI) { Read-Host '缺少安装程序，按回车退出' }; exit 1 }
Snap 'before'
$proxyBefore = Get-Content (Join-Path $out 'snap-before\proxy.txt')
$dnsBefore = Get-Content (Join-Path $out 'snap-before\dns.txt')

# =====================================================================
Step '1. 安装'
& $setup.FullName /quiet 2>&1 | Tee-Object -FilePath (Join-Path $out 'install.txt') | Out-Host
Check '1.1' '安装程序退出码为 0' ($LASTEXITCODE -eq 0) "退出码 $LASTEXITCODE"
foreach ($f in @('LinkFusion.exe', 'linkfusion-cli.exe', 'wintun.dll', 'LinkFusion-Setup.exe')) {
    Check '1.2' "安装了 $f" (Test-Path (Join-Path $dir $f))
}
Check '1.3' '默认配置已写入' (Test-Path (Join-Path $machineCfg 'config.json')) $machineCfg
$svcUp = Wait-Until { (Get-Service LinkFusion -ErrorAction SilentlyContinue).Status -eq 'Running' } 20
Check '1.4' 'LinkFusion 服务在运行' $svcUp ((Get-Service LinkFusion -ErrorAction SilentlyContinue | Select-Object -ExpandProperty StartType) -as [string])
Check '1.5' '开始菜单有快捷方式' (Test-Path $shortcut)
$reg = Get-ItemProperty $uninstKey -ErrorAction SilentlyContinue
Check '1.6' '“已安装的应用”里有登记' ([bool]$reg) $(if ($reg) { "$($reg.DisplayName) $($reg.DisplayVersion)" } else { '' })

# =====================================================================
if ($CI) {
    # 无人值守：服务改用详细日志，出问题时 service.log 里能看到每个连接
    $cfgPath = Join-Path $machineCfg 'config.json'
    $txt = [IO.File]::ReadAllText($cfgPath)
    if ($txt -notmatch '"logLevel"') {
        $i = $txt.IndexOf('{')
        [IO.File]::WriteAllText($cfgPath, $txt.Insert($i + 1, '"logLevel":"debug",'))
    }
    Restart-Service LinkFusion
    Wait-Until { (Get-Service LinkFusion).Status -eq 'Running' } 20 | Out-Null
}
$svcLog = Join-Path $machineCfg 'service.log'

Step '2. 后台服务与代理'
$st = $null
$ok = Wait-Until { $script:st = Get-LFStatus; $script:st -and $script:st.running } 20
Check '2.1' 'ctl status 能连上服务且在聚合' $ok $(if ($st) { "socks $($st.socks) http $($st.http)" } else { (& $cli ctl status 2>&1) -join ' ' })
$healthy = @()
if ($st) { $healthy = @($st.links | Where-Object { $_.Healthy }) }
Check '2.2' '至少 1 条线路正常' ($healthy.Count -ge 1) (($st.links | ForEach-Object { '{0} healthy={1}' -f $_.Name, $_.Healthy }) -join '；')
if ($healthy.Count -lt 2) { Note '2.3' '线路数' '只有 1 条正常线路：叠加测试只能确认流量能通，看不出分流效果。建议同时接网线和 Wi-Fi（或手机 USB 共享）再跑一次' }
$socks = if ($st -and $st.socks) { $st.socks } else { '127.0.0.1:10800' }
$http = if ($st -and $st.http) { $st.http } else { '127.0.0.1:10801' }
$c = Http-Code @('-x', "socks5h://$socks")
Check '2.4' '经 SOCKS5 代理访问 apple.com' ($c -match '^(200|301|302)$') "HTTP $c"
$c = Http-Code @('-x', "http://$http")
Check '2.5' '经 HTTP 代理访问 apple.com' ($c -match '^(200|301|302)$') "HTTP $c"
$sp = Test-Spread @('-x', "socks5h://$socks") 'proxy'
$used = @($sp.Seen.Keys | Where-Object { $sp.Seen[$_].Active -gt 0 -or $sp.Seen[$_].Rx -gt 100KB })
Check '2.6' '8 个并行下载分到了多条线路' ($used.Count -ge [Math]::Min(2, $healthy.Count)) $sp.Text
# 窗口程序不带管理员权限运行，必须能连上服务（否则会悄悄自己起一个引擎，和服务抢端口）
$sock = Join-Path $machineCfg 'control.sock'
$acl = (Get-Acl -LiteralPath $sock -ErrorAction SilentlyContinue).Access | Where-Object { "$($_.IdentityReference)" -match 'INTERACTIVE' -and "$($_.FileSystemRights)" -match 'Write|FullControl|Modify' }
Check '2.7' '普通用户（不提权）有权连接服务' ([bool]$acl) ((((Get-Acl -LiteralPath $sock -ErrorAction SilentlyContinue).Access) | ForEach-Object { '{0}:{1}' -f $_.IdentityReference, $_.FileSystemRights }) -join '；')
if ($CI) {
    # 云电脑上临时建一个普通用户，用它真的连一次服务（随机密码，用完即删）
    $u = 'lfstd' + (Get-Random -Maximum 99999)
    $pw = (-join ((65..90) + (97..122) + (48..57) | Get-Random -Count 24 | ForEach-Object { [char]$_ })) + 'a1!'
    $sec = ConvertTo-SecureString $pw -AsPlainText -Force
    try {
        New-LocalUser -Name $u -Password $sec -AccountNeverExpires -ErrorAction Stop | Out-Null
        $o = 'C:\Users\Public\lf-ctl.txt'
        Remove-Item $o, "$o.err" -ErrorAction SilentlyContinue
        $p = Start-Process -FilePath $cli -ArgumentList @('ctl', 'status', '-json') -Credential (New-Object PSCredential($u, $sec)) `
            -WorkingDirectory 'C:\Users\Public' -RedirectStandardOutput $o -RedirectStandardError "$o.err" -PassThru -Wait -ErrorAction Stop
        $txt = (Get-Content $o -Raw -ErrorAction SilentlyContinue)
        Check '2.8' '以普通用户身份连上服务' ($p.ExitCode -eq 0 -and $txt -match '"running"') ("退出码 {0} {1}" -f $p.ExitCode, ((Get-Content "$o.err" -Raw -ErrorAction SilentlyContinue) -replace '\s+', ' '))
    } catch {
        Note '2.8' '以普通用户身份连上服务' "无法以普通用户启动程序，跳过：$($_.Exception.Message)"
    } finally {
        Remove-LocalUser -Name $u -ErrorAction SilentlyContinue
        Get-CimInstance Win32_UserProfile -ErrorAction SilentlyContinue | Where-Object { $_.LocalPath -like "*\$u" } | Remove-CimInstance -ErrorAction SilentlyContinue
    }
}

# =====================================================================
Step '3. 体检、诊断报告、Clash 配置'
$docJson = & $cli doctor -json 2>$null
$docExit = $LASTEXITCODE
$docJson | Set-Content -Encoding UTF8 (Join-Path $out 'doctor.json')
& $cli doctor 2>&1 | Set-Content -Encoding UTF8 (Join-Path $out 'doctor.txt')
$doc = $null
try { $doc = ($docJson -join "`n") | ConvertFrom-Json } catch { }
Check '3.1' '体检能运行' ([bool]$doc) "总结论 $($doc.verdict)，退出码 $docExit"
if ($doc) {
    foreach ($l in $doc.links) {
        $issues = ($l.issues | ForEach-Object { $_.code }) -join ','
        Check '3.2' "体检：$($l.name) 网卡绑定" ($l.bind -eq 'ok') ("绑定 {0}，延迟 {1:N0} ms，丢包 {2}%，DNS {3}，网关 {4}，出口 {5} {6}" -f $l.bind, $l.rttAvg, $l.loss, $l.dnsOk, $l.gateway, $l.exitIp, $issues)
    }
}
$rep = Join-Path $out 'linkfusion-report.zip'
& $cli report -o $rep 2>&1 | Out-Null
Check '3.3' '生成诊断报告' ((Test-Path $rep) -and ((Get-Item $rep).Length -gt 1000)) $rep
$clash = (& $cli clash 2>&1) -join "`n"
Check '3.4' '生成 Clash 联动配置' ($clash -match 'dialer-proxy') ''

# =====================================================================
Step '4. 系统代理（以当前用户运行，测试正常关闭和崩溃后还原）'
$tmpCfg = Join-Path $out 'user-config.json'
'{"socks":"127.0.0.1:18820","http":"127.0.0.1:18821"}' | Set-Content -Encoding ASCII $tmpCfg
$run = Start-Process -FilePath $cli -ArgumentList @('run', '-config', "`"$tmpCfg`"", '-system-proxy', '-stats', '0') -PassThru -NoNewWindow `
    -RedirectStandardOutput (Join-Path $out 'run-sysproxy.out') -RedirectStandardError (Join-Path $out 'run-sysproxy.log')
$set = Wait-Until { (Get-ItemProperty $inetKey).ProxyEnable -eq 1 -and "$((Get-ItemProperty $inetKey).ProxyServer)" -match '18821' } 15
Check '4.1' '开启后系统代理指向 LinkFusion' $set ("ProxyEnable={0} ProxyServer={1}" -f (Get-ItemProperty $inetKey).ProxyEnable, (Get-ItemProperty $inetKey).ProxyServer)
$sys = [System.Net.WebRequest]::GetSystemWebProxy().GetProxy([Uri]'https://www.apple.com/')
Check '4.2' '系统代理对程序生效' ("$sys" -match '18821') "https://www.apple.com 的代理：$sys"
& $cli ctl -user proxy off 2>&1 | Out-Null
$back = Wait-Until { $null -eq (Compare-Object $proxyBefore (@("ProxyEnable=$((Get-ItemProperty $inetKey).ProxyEnable)", "ProxyServer=$((Get-ItemProperty $inetKey).ProxyServer)", "ProxyOverride=$((Get-ItemProperty $inetKey).ProxyOverride)", "AutoConfigURL=$((Get-ItemProperty $inetKey).AutoConfigURL)"))) } 10
Check '4.3' '关闭后系统代理完全还原' $back ''
& $cli ctl -user proxy on 2>&1 | Out-Null
Start-Sleep -Seconds 2
Stop-Process -Id $run.Id -Force -ErrorAction SilentlyContinue
Start-Sleep -Seconds 1
Check '4.4' '模拟崩溃：进程被强行结束后代理设置仍在（预期）' ((Get-ItemProperty $inetKey).ProxyEnable -eq 1) ''
& $cli restore -config $tmpCfg 2>&1 | Out-Host
$now = @("ProxyEnable=$((Get-ItemProperty $inetKey).ProxyEnable)", "ProxyServer=$((Get-ItemProperty $inetKey).ProxyServer)", "ProxyOverride=$((Get-ItemProperty $inetKey).ProxyOverride)", "AutoConfigURL=$((Get-ItemProperty $inetKey).AutoConfigURL)")
Check '4.5' '崩溃后用 restore 还原系统代理' ($null -eq (Compare-Object $proxyBefore $now)) ($now -join ' ')

# =====================================================================
Step '5. 虚拟网卡模式（由服务开启）'
# 实体网卡的 DNS 服务器（开启后不应再能直接问它）
$physDns = (Get-DnsClientServerAddress -AddressFamily IPv4 -ErrorAction SilentlyContinue | Where-Object { $_.ServerAddresses -and $_.InterfaceAlias -notmatch 'LinkFusion|Loopback' } | Select-Object -First 1).ServerAddresses | Select-Object -First 1
& $cli ctl tun on 2>&1 | Tee-Object -Variable tunOut | Out-Host
$st = $null
$on = Wait-Until { $script:st = Get-LFStatus; $script:st -and $script:st.tun } 30
Check '5.1' '开启虚拟网卡模式' $on $(if ($on) { "网卡 $($st.tun)" } else { "$tunOut" })
if ($on) {
    $ad = Get-NetAdapter -Name $st.tun -ErrorAction SilentlyContinue
    Check '5.2' 'Wintun 虚拟网卡已创建' ([bool]$ad) $(if ($ad) { $ad.InterfaceDescription } else { '' })
    $r1 = Get-NetRoute -DestinationPrefix '0.0.0.0/1' -ErrorAction SilentlyContinue | Where-Object { $_.InterfaceAlias -eq $st.tun }
    $r2 = Get-NetRoute -DestinationPrefix '128.0.0.0/1' -ErrorAction SilentlyContinue | Where-Object { $_.InterfaceAlias -eq $st.tun }
    Check '5.3' '0.0.0.0/1 与 128.0.0.0/1 路由指向虚拟网卡' ([bool]$r1 -and [bool]$r2) ''
    $ip = (Resolve-DnsName -Name 'www.apple.com' -Type A -DnsOnly -ErrorAction SilentlyContinue | Where-Object { $_.IPAddress } | Select-Object -First 1).IPAddress
    Check '5.4' 'DNS 由 LinkFusion 接管（返回 198.18.x.x 假地址）' ("$ip" -match '^198\.(18|19)\.') "www.apple.com → $ip"
    if ($physDns) {
        $leak = Resolve-DnsName -Name 'www.microsoft.com' -Type A -Server $physDns -DnsOnly -QuickTimeout -ErrorAction SilentlyContinue | Where-Object { $_.IPAddress }
        Check '5.4b' '程序不能绕过 LinkFusion 直接问实体网卡的 DNS' (-not $leak) "直接问 $physDns：$(if ($leak) { '有回答（绕过了）' } else { '被拦下' })"
    }
    $c = Http-Code @('--noproxy', '*')
    Check '5.5' '不设代理的程序也能上网' ($c -match '^(200|301|302)$') "HTTP $c"
    if ($c -notmatch '^(200|301|302)$' -or "$ip" -notmatch '^198\.(18|19)\.') {
        # 现场信息：路由、网卡、DNS、直连测试，写到 tun-diag.txt
        $diagFile = Join-Path $out 'tun-diag.txt'
        & {
            '== route print -4'; route print -4
            '== Get-NetIPInterface'; Get-NetIPInterface -AddressFamily IPv4 | Format-Table -AutoSize | Out-String -Width 300
            '== Get-NetAdapter'; Get-NetAdapter -IncludeHidden | Format-Table Name, InterfaceDescription, Status, MediaConnectionState, ifIndex -AutoSize | Out-String -Width 300
            '== Get-NetIPAddress LinkFusion'; Get-NetIPAddress -InterfaceAlias $st.tun -ErrorAction SilentlyContinue | Format-List | Out-String
            '== Get-DnsClientServerAddress'; Get-DnsClientServerAddress -AddressFamily IPv4 | Format-Table -AutoSize | Out-String -Width 300
            '== Find-NetRoute 1.1.1.1'; Find-NetRoute -RemoteIPAddress 1.1.1.1 -ErrorAction SilentlyContinue | Format-List | Out-String
            '== Resolve-DnsName via 198.18.0.2'; Resolve-DnsName -Name www.apple.com -Type A -Server 198.18.0.2 -DnsOnly -QuickTimeout -ErrorAction Continue 2>&1 | Out-String
            '== curl -v http://1.1.1.1/'; & $curl -v -s -o NUL -m 10 --noproxy '*' http://1.1.1.1/ 2>&1
            '== ping 198.18.0.2'; ping -n 2 -w 1000 198.18.0.2
            '== ctl status'; & $cli ctl status -json 2>&1
        } *>&1 | Out-File -Encoding UTF8 $diagFile
        Note '5.5a' '虚拟网卡现场信息' 'tun-diag.txt'
    }
    $sp = Test-Spread @('--noproxy', '*') 'tun'
    $used = @($sp.Seen.Keys | Where-Object { $sp.Seen[$_].Active -gt 0 -or $sp.Seen[$_].Rx -gt 100KB })
    Check '5.6' '不设代理的 8 个下载分到了多条线路' ($used.Count -ge [Math]::Min(2, $healthy.Count)) $sp.Text

    # 模拟崩溃：服务进程被强行结束，Windows 会在 5 秒后自动重启它
    Stop-Process -Name linkfusion-cli -Force -ErrorAction SilentlyContinue
    Start-Sleep -Seconds 3
    $st = $null
    $again = Wait-Until { $script:st = Get-LFStatus; $script:st -and $script:st.running -and $script:st.tun } 40
    Check '5.7' '服务崩溃后自动重启并恢复虚拟网卡模式' $again ''
    $routes = @(Get-NetRoute -DestinationPrefix '0.0.0.0/1' -ErrorAction SilentlyContinue)
    Check '5.8' '重启后路由没有重复' ($routes.Count -le 1) "0.0.0.0/1 共 $($routes.Count) 条"
    $c = Http-Code @('--noproxy', '*')
    Check '5.9' '重启后仍能上网' ($c -match '^(200|301|302)$') "HTTP $c"

    & $cli ctl tun off 2>&1 | Out-Host
    $off = Wait-Until { $s = Get-LFStatus; $s -and -not $s.tun } 30
    Check '5.10' '关闭虚拟网卡模式' $off ''
    Start-Sleep -Seconds 2
    $left = Get-NetRoute -DestinationPrefix '0.0.0.0/1' -ErrorAction SilentlyContinue
    Check '5.11' '路由已删除' (-not $left) ''
    $dnsNow = Get-DnsClientServerAddress -AddressFamily IPv4 -ErrorAction SilentlyContinue | ForEach-Object { '{0}: {1}' -f $_.InterfaceAlias, ($_.ServerAddresses -join ',') } | Sort-Object
    $dd = Compare-Object $dnsBefore $dnsNow
    Check '5.12' 'DNS 设置已还原' (-not $dd) (($dd | ForEach-Object { "$($_.SideIndicator) $($_.InputObject)" }) -join '；')
    $c = Http-Code @('--noproxy', '*')
    Check '5.13' '关闭后直接上网正常' ($c -match '^(200|301|302)$') "HTTP $c"
    if ($physDns) {
        $ok = Resolve-DnsName -Name 'www.microsoft.com' -Type A -Server $physDns -DnsOnly -ErrorAction SilentlyContinue | Where-Object { $_.IPAddress }
        Check '5.14' '关闭后 DNS 拦截已撤销' ([bool]$ok) "直接问 $physDns"
    }
}

# =====================================================================
Step '5b. 允许网线和 Wi-Fi 同时连接（Windows 网络设置）'
$wcmKey = 'HKLM:\SOFTWARE\Policies\Microsoft\Windows\WcmSvc\GroupPolicy'
$wcmBefore = (Get-ItemProperty $wcmKey -Name fMinimizeConnections -ErrorAction SilentlyContinue).fMinimizeConnections
$st = Get-LFStatus
Check '5b.1' '状态里能看到这项 Windows 设置' ([bool]($st -and $st.wcm -and $st.wcm.applies)) "minimize=$($st.wcm.minimize) relevant=$($st.wcm.relevant)"
& $cli ctl keep-networks on 2>&1 | Out-Host
$v = (Get-ItemProperty $wcmKey -Name fMinimizeConnections -ErrorAction SilentlyContinue).fMinimizeConnections
Check '5b.2' '打开后系统设置为 0（允许同时连接）' ($v -eq 0) "fMinimizeConnections=$v"
& $cli ctl keep-networks off 2>&1 | Out-Host
$v = (Get-ItemProperty $wcmKey -Name fMinimizeConnections -ErrorAction SilentlyContinue).fMinimizeConnections
Check '5b.3' '关闭后恢复原来的值' ("$v" -eq "$wcmBefore") "原来=$wcmBefore 现在=$v"
& $cli ctl keep-networks on 2>&1 | Out-Host   # 留着，下面卸载时应自动恢复

if (Test-Path $svcLog) { Copy-Item $svcLog (Join-Path $out 'service.log') -Force }

Step '6. 界面（需要你看一眼）'
if ($CI) {
    # 无人值守：只确认窗口程序能启动并保持运行（需要 WebView2）
    $app = Start-Process -FilePath (Join-Path $dir 'LinkFusion.exe') -PassThru
    Start-Sleep -Seconds 8
    $app.Refresh()
    Check '6.1' '窗口程序能启动并保持运行' (-not $app.HasExited) $(if ($app.HasExited) { "已退出，退出码 $($app.ExitCode)" } else { "进程 $($app.Id)" })
    Note '6.2' '界面' '无人值守模式：跳过人工界面检查'
} else {
    Start-Process -FilePath (Join-Path $dir 'LinkFusion.exe')
    Write-Host ''
    Write-Host '已打开 LinkFusion 窗口。请按顺序试一下：' -ForegroundColor Yellow
    Write-Host '  1) 右下角托盘里有 LinkFusion 图标，点它能弹出菜单'
    Write-Host '  2) 首页“你的网络”里，每张卡片的名字和图标对得上（网线 / Wi-Fi / 手机）'
    Write-Host '  3) 点中间的大按钮“开始加速”，几秒后变成“加速中”'
    Write-Host '  4) 点“测一下”，等 12 秒，记下显示的合并速度'
    Write-Host '  5) 左边点“示例：Steam 下载”，前 3 步应该都是绿色 ✓；有 Steam 的话下载个游戏，看下面每条网络是否都有速度'
    Write-Host '  6) 回首页再点一次大按钮，停止加速'
    Write-Host '有问题的话请截图保存到桌面的验收文件夹里：' $out
    $ans = Read-Host '界面都正常吗？输入 y 表示正常，其他内容会记作问题描述'
    Check '6.1' '界面检查（人工）' ($ans -match '^(y|Y|是|正常)$') $ans
    $speed = Read-Host '“测一下”显示的合并速度是多少？（直接照抄，例如：合并速度 12.3 MB/s（以太网 8.1 MB/s + WLAN 4.2 MB/s））'
    Note '6.2' '测一下的结果（人工）' $speed
}
$tunLeft = Get-NetRoute -DestinationPrefix '0.0.0.0/1' -ErrorAction SilentlyContinue
if ($tunLeft) {
    Write-Host '加速还开着，替你关掉…'
    & $cli ctl tun off 2>&1 | Out-Host
}
Get-Process -Name LinkFusion -ErrorAction SilentlyContinue | ForEach-Object { $_.CloseMainWindow() | Out-Null }

# =====================================================================
Step '7. 卸载'
$un = Join-Path $dir 'LinkFusion-Setup.exe'
& $un /uninstall /quiet 2>&1 | Tee-Object -FilePath (Join-Path $out 'uninstall.txt') | Out-Host
Check '7.1' '卸载程序退出码为 0' ($LASTEXITCODE -eq 0) "退出码 $LASTEXITCODE"
$v = (Get-ItemProperty $wcmKey -Name fMinimizeConnections -ErrorAction SilentlyContinue).fMinimizeConnections
Check '7.1b' '卸载后“网线和 Wi-Fi 同时连接”恢复原样' ("$v" -eq "$wcmBefore") "原来=$wcmBefore 现在=$v"
$gone = Wait-Until { -not (Test-Path $dir) } 90
Check '7.2' '安装目录已删除' $gone $dir
if (-not $gone) {
    $left = Join-Path $out 'uninstall-leftover.txt'
    & {
        '== 剩下的文件'; Get-ChildItem -Recurse -Force -LiteralPath $dir -ErrorAction SilentlyContinue | ForEach-Object { $_.FullName }
        '== 用到这些文件的进程'
        Get-Process | Where-Object { try { $_.Path -like "$dir*" -or ($_.Modules | Where-Object { $_.FileName -like "$dir*" }) } catch { $false } } |
            ForEach-Object { '{0} {1} {2}' -f $_.Id, $_.Name, $_.Path }
        '== LinkFusion-uninstall.log'; Get-Content (Join-Path $env:TEMP 'LinkFusion-uninstall.log') -ErrorAction SilentlyContinue
    } *>&1 | Out-File -Encoding UTF8 $left
    Get-Content $left | Out-Host
}
Check '7.3' '服务已删除' (-not (Get-Service LinkFusion -ErrorAction SilentlyContinue)) ''
Check '7.4' '没有残留进程' (-not (Get-Process -Name LinkFusion, linkfusion-cli -ErrorAction SilentlyContinue)) ''
Start-Sleep -Seconds 2
Snap 'after'
$diff = Compare-Snap 'before' 'after'
$diff | Set-Content -Encoding UTF8 (Join-Path $out 'diff.txt')
Check '7.5' '卸载后与安装前完全一致（路由、DNS、代理、网卡、文件、注册表、驱动）' ($diff.Count -eq 0) $(if ($diff.Count) { "有差异，见 diff.txt：" + (($diff | Select-Object -First 8) -join ' ') } else { '' })

# =====================================================================
Step '结果'
$results | Format-Table -AutoSize | Out-String -Width 300 | Set-Content -Encoding UTF8 (Join-Path $out 'results.txt')
$results | Export-Csv -NoTypeInformation -Encoding UTF8 (Join-Path $out 'results.csv')
$fail = @($results | Where-Object { $_.结果 -eq '失败' })
$total = @($results | Where-Object { $_.结果 -ne '信息' }).Count
Write-Host ("共 {0} 项检查，失败 {1} 项" -f $total, $fail.Count) -ForegroundColor $(if ($fail.Count) { 'Red' } else { 'Green' })
$fail | ForEach-Object { Write-Host ("  失败：{0} {1}  {2}" -f $_.编号, $_.项目, $_.说明) -ForegroundColor Red }
Stop-Transcript | Out-Null
$zip = "$out.zip"
Compress-Archive -Path (Join-Path $out '*') -DestinationPath $zip -Force
Write-Host ''
Write-Host "结果已打包：$zip" -ForegroundColor Yellow
Write-Host '请把这个 zip 文件发回来。'
if ($CI) { exit $(if ($fail.Count) { 1 } else { 0 }) }
Read-Host '按回车关闭'
