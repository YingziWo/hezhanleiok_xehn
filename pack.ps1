# pack.ps1 — assemble the portable XEHN ZIP (v2rayN-style layout).
#
#   .\pack.ps1 [-MihomoPath <path>] [-PsiphonExePath <path>] [-PsiphonConfigPath <path>]
#              [-Version <tag>] [-SkipBuild]
#
# Layout produced in dist\:
#   XEHN\
#   ├── xehn.exe          ← the only program file: double-click opens the GUI;
#   │                       arguments run the CLI in the calling terminal
#   ├── core\
#   │   ├── mihomo.exe    ← the Clash core, updatable independently
#   │   ├── psiphon.exe   ← optional: the Psiphon exit sidecar (GPL-3.0)
#   │   ├── client.config ← optional: official Psiphon credentials (needed with psiphon.exe)
#   │   └── server_list.dat ← optional: initial Psiphon server list
#   ├── licenses\
#   │   └── GPL-3.0.txt   ← license text for the bundled mihomo + Psiphon
#   ├── THIRD_PARTY_NOTICES.md
#   └── README.txt
#
# Everything else (account, scan cache, state, config.yaml, logs) is created at
# runtime next to the exe thanks to portable-mode auto-anchoring. The staging
# tree is verified below and packaging aborts if any account or runtime state
# file sneaks in, so a fresh extraction starts with no credentials and its
# first connect/scan registers a new WARP device for that machine.
param(
    [string]$MihomoPath = "",
    [string]$PsiphonExePath = "",
    [string]$PsiphonConfigPath = "",
    [string]$Version = "",
    # 同一提交重建时可传入固定时间戳，避免每次产生全新的未签名哈希、
    # 重新积累 Windows/Defender 信誉。格式 yyyyMMdd-HHmm。
    [string]$BuildStamp = "",
    # 可选 Authenticode 签名。未提供时仍可本地测试，但公开发布应配置证书。
    [string]$SignPfxPath = "",
    [string]$SignPfxPassword = "",
    [string]$TimestampUrl = "http://timestamp.digicert.com",
    [switch]$SkipBuild
)

$ErrorActionPreference = 'Stop'
$here = Split-Path -Parent $MyInvocation.MyCommand.Path
$dist = Join-Path $here 'dist'
$buildDir = Join-Path $dist 'build'
$bin = Join-Path $buildDir 'xehn.exe'
$root = Join-Path $dist 'XEHN'
$stamp = if ($BuildStamp) { $BuildStamp.Trim() } else { Get-Date -Format 'yyyyMMdd-HHmm' }
if ($stamp -notmatch '^\d{8}-\d{4}$') {
    throw "BuildStamp must use yyyyMMdd-HHmm (for example 20261229-1800), got: $stamp"
}
if (-not $Version) { $Version = "v2.0.0-$stamp" }

# 有发布证书时只解析一次路径；没有证书的本地测试包继续明确保持
# NotSigned，不在脚本中伪造证书或把未验证签名当作可信。
$signTool = ''
$signPfx = ''
if ($SignPfxPath) {
    $signPfx = (Resolve-Path -LiteralPath $SignPfxPath -ErrorAction Stop).Path
    $signtoolCmd = Get-Command signtool.exe -ErrorAction SilentlyContinue
    $signTool = if ($signtoolCmd) { $signtoolCmd.Source } else { '' }
    if (-not $signTool) {
        $kits = Join-Path ${env:ProgramFiles(x86)} 'Windows Kits\10\bin'
        if (Test-Path $kits) {
            $found = Get-ChildItem -LiteralPath $kits -Recurse -Filter signtool.exe -ErrorAction SilentlyContinue |
                Where-Object { $_.FullName -match '\\x64\\signtool\.exe$' } | Sort-Object FullName -Descending | Select-Object -First 1
            if ($found) { $signTool = $found.FullName }
        }
    }
    if (-not $signTool) { throw 'SignPfxPath given but signtool.exe was not found in Windows SDK' }
}

function Invoke-XehnAuthenticodeSign {
    param([Parameter(Mandatory = $true)][string]$Path)
    $signArgs = @('sign', '/fd', 'SHA256', '/f', $signPfx)
    if ($SignPfxPassword) { $signArgs += @('/p', $SignPfxPassword) }
    $signArgs += @('/tr', $TimestampUrl, '/td', 'SHA256', $Path)
    & $signTool @signArgs
    if ($LASTEXITCODE -ne 0) { throw "Authenticode signing failed: $Path" }
    $sig = Get-AuthenticodeSignature -LiteralPath $Path
    if ($sig.Status -ne 'Valid') {
        throw "Authenticode signature is not trusted/valid after signing: $Path $($sig.Status) $($sig.StatusMessage)"
    }
    Write-Host ("Authenticode: {0} ({1})" -f $sig.Status, $sig.SignerCertificate.Subject)
}

New-Item -ItemType Directory -Force -Path $buildDir | Out-Null

if (-not $SkipBuild) {
    # Environment: keep Go caches inside the workspace when unset outside.
    # Caches live in the workspace root, next to warp-client/. Resolve them
    # from this script's location so a moved repo or changed drive still builds.
    # Environment: reuse the machine's Go caches. They must NOT be seeded inside
    # the workspace: doing that created a 1.5 GB .gomod/.gocache pair next to the
    # repo on every fresh checkout, which then had to be cleaned up by hand and
    # made the repository look dirty. Go already defaults to a sensible per-user
    # location, so only set GOPROXY here and let Go pick the rest.
    if (-not $env:GOPROXY)    { $env:GOPROXY    = 'https://goproxy.cn,direct' }
    $env:GOOS = 'windows'; $env:GOARCH = 'amd64'; $env:CGO_ENABLED = '0'

    Push-Location $here

    # 从定稿品牌图重生成程序内 PNG 与多尺寸 ico；源码包缺少该目录时沿用
    # 已提交的 logo.ico。
    $logoSrc = Join-Path $here '..\ui-mockups\logo-mark.png'
    if (Test-Path $logoSrc) {
        go run ./tools/mklogo -src $logoSrc -png assets/logo.png -ico logo.ico
        if ($LASTEXITCODE -ne 0) { Pop-Location; throw "mklogo failed to build the logo artifacts" }
    }

    # 同时嵌入 Win32 manifest、图标与正式版本资源。未签名程序如果缺少
    # ProductName/FileDescription/OriginalFilename，可能增加 Defender
    # 新文件启发式模型的误判风险；这里使用固定版本工具生成合法资源。
    $goBin = (& go env GOPATH 2>$null | Select-Object -First 1)
    $goversioninfo = if ($goBin) { Join-Path $goBin 'bin\goversioninfo.exe' } else { '' }
    $syso = Join-Path $here 'rsrc_windows_amd64.syso'
    if (Test-Path $goversioninfo) {
        $major, $minor, $patch = 2, 0, 0
        if ($Version -match '^v?(\d+)\.(\d+)\.(\d+)') {
            $major, $minor, $patch = [int]$Matches[1], [int]$Matches[2], [int]$Matches[3]
        }
        $numeric = "$major.$minor.$patch.0"
        $displayVersion = $numeric
        if ($Version -match '^v?\d+\.\d+\.\d+') {
            $displayVersion = $Version.TrimStart('v')
        }
        $iconArgs = @()
        $ico = Join-Path $here 'logo.ico'
        if (Test-Path $ico) { $iconArgs = @('-icon', $ico) }
        & $goversioninfo -64 -o $syso -manifest (Join-Path $here 'app.manifest') @iconArgs `
            -ver-major $major -ver-minor $minor -ver-patch $patch -ver-build 0 `
            -product-ver-major $major -product-ver-minor $minor -product-ver-patch $patch -product-ver-build 0 `
            -file-version $displayVersion -product-version $displayVersion `
            -original-name 'xehn.exe' -product-name 'XEHN' -company 'XEHN contributors' `
            -description 'XEHN Windows client' `
            -copyright 'Copyright (C) XEHN contributors. GPL-3.0 third-party components retain their own licences.' `
            (Join-Path $here 'versioninfo.json')
        if ($LASTEXITCODE -ne 0) { Pop-Location; throw "goversioninfo failed to embed manifest/icon/version resource" }
    } elseif (-not (Test-Path $syso)) {
        Pop-Location; throw "rsrc_windows_amd64.syso missing AND goversioninfo.exe not installed - run: go install github.com/josephspurrier/goversioninfo/cmd/goversioninfo@v1.7.0"
    }

    # 把实际将打入便携包的核心 SHA-256 注入主程序，启动时可完全离线核对
    # 本地核心；没有可用核心文件时不伪造基线，界面会明确显示未配置。
    $coreHashLdflag = ''
    $baselineCore = if ($MihomoPath) { $MihomoPath } else { Join-Path $here 'core\mihomo.exe' }
    if (Test-Path -LiteralPath $baselineCore -PathType Leaf) {
        $coreSHA = (Get-FileHash -LiteralPath $baselineCore -Algorithm SHA256).Hash
        $coreHashLdflag = "-X main.bundledCoreSHA256=$coreSHA"
    }
    # 保留 Go 默认符号与调试信息，不再用 -s -w 把可执行文件压成无法审计的
    # 无符号映像；稳定版本与 -trimpath 仍保证同一提交可复现。
    go build -trimpath -ldflags "-H windowsgui -X main.version=$Version -X main.windowsGUIBuild=1 -X main.buildStamp=$stamp $coreHashLdflag" -o $bin .
    if ($LASTEXITCODE -ne 0) { Pop-Location; throw "single windowsgui build failed" }

    if ($SignPfxPath) {
        Invoke-XehnAuthenticodeSign -Path $bin
    }

    Pop-Location
    Write-Host "built xehn.exe ($Version)"
} elseif (-not (Test-Path $bin)) {
    throw "-SkipBuild given but $bin is missing; run pack.ps1 without -SkipBuild first"
}

# A release must not carry this machine's WARP identity. Excluding the account
# file is not enough: a stray go:embed or a pasted constant would put the
# private key inside the binary, where no file-level check would ever see it.
# Only secret fields are checked. peer_public_key is deliberately not: it is
# Cloudflare's public peer key (the same constant warp.go compiles in), so
# finding it proves nothing.
$acctFile = Join-Path $here 'warpscout-account.json'
if (Test-Path $acctFile) {
    $acct = Get-Content $acctFile -Raw | ConvertFrom-Json
    $localKeys = @($acct.private_key, $acct.token)
    if ($acct.outer) { $localKeys += @($acct.outer.private_key, $acct.outer.token) }
    if ($acct.masque) { $localKeys += @($acct.masque.private_key, $acct.masque.token) }
    $localKeys = @($localKeys | Where-Object { $_ -and $_.Length -ge 16 })
    if ($localKeys.Count -gt 0) {
        $exeText = [System.Text.Encoding]::ASCII.GetString([System.IO.File]::ReadAllBytes($bin))
        foreach ($k in $localKeys) {
            if ($exeText.Contains($k)) {
                throw "refusing to package: xehn.exe embeds this machine's WARP credentials (a private key or token from warpscout-account.json was found in the binary)"
            }
        }
        Write-Host "verified: no local WARP credentials embedded in the exe"
    }
}

# Older packs wrote a second GUI-named exe into the source tree. Remove that
# stale artifact so the layout cannot be mistaken for a two-program release.
$legacyGUI = Join-Path $here 'warp-client-gui.exe'
if (Test-Path $legacyGUI) {
    Remove-Item $legacyGUI -Force -ErrorAction SilentlyContinue
    if (Test-Path $legacyGUI) {
        Write-Host 'note: warp-client-gui.exe is in use; close it and delete it manually'
    }
}

# Fresh staging tree. Only files copied explicitly below can reach the ZIP.
if (Test-Path $root) { Remove-Item $root -Recurse -Force }
New-Item -ItemType Directory -Force -Path "$root\core" | Out-Null

Copy-Item $bin (Join-Path $root 'xehn.exe')

# Core: a release ZIP without mihomo.exe is the number-one cause of first-run
# "Clash 核心不可用" reports. Default to the core in the source tree and refuse
# to package anything that lacks a real binary.
if (-not $MihomoPath) { $MihomoPath = Join-Path $here 'core\mihomo.exe' }
if (-not (Test-Path $MihomoPath)) {
    throw "mihomo core not found at $MihomoPath; pass -MihomoPath <path>"
}
if ((Get-Item $MihomoPath).Length -lt 1MB) {
    throw "mihomo core at $MihomoPath is too small; refusing to ship a broken core"
}
# download.go's defaultVersion must match this binary's version, otherwise a
# repair download could silently install an older core.
if ($MihomoPath -and (Test-Path $MihomoPath)) {
    Copy-Item $MihomoPath (Join-Path $root 'core\mihomo.exe') -Force
    Write-Host "bundled core: $([math]::Round((Get-Item $MihomoPath).Length/1MB,1)) MB"
} else {
    Write-Host "no -MihomoPath given: core/ stays empty; the GUI offers one-click download"
}

# Geo databases: the "bypass mainland" preset renders GEOSITE,cn / GEOIP,CN,
# and mihomo refuses a config that references geodata it cannot find. Bundling
# them keeps that preset working on a machine that cannot reach GitHub; a
# package without them downloads them on first use instead.
foreach ($g in @('geosite.dat', 'geoip.metadb')) {
    $gp = Join-Path $here "core\$g"
    if (Test-Path $gp) {
        Copy-Item $gp (Join-Path $root "core\$g") -Force
        Write-Host ("bundled geo data: {0} ({1} MB)" -f $g, [math]::Round((Get-Item $gp).Length/1MB,1))
    } else {
        Write-Host "no core\${g}: the bypass preset will download it on first use"
    }
}

# Validate the bundled databases with the bundled core. A truncated
# geosite.dat passes every size check but makes mihomo abort when the bypass
# preset loads geolocation-!cn, which then reads as "TUN cannot start".
$geoCore = Join-Path $root 'core\mihomo.exe'
$geoProbe = Join-Path $root 'core\.geo-probe.yaml'
if ((Test-Path $geoCore) -and (Test-Path (Join-Path $root 'core\geosite.dat'))) {
    @'
mixed-port: 0
mode: rule
log-level: silent
ipv6: false
proxies:
  - name: PROBE
    type: socks5
    server: 127.0.0.1
    port: 9
rules:
  - GEOSITE,cn,DIRECT
  - GEOSITE,geolocation-!cn,PROBE
  - GEOIP,CN,DIRECT
  - MATCH,DIRECT
'@ | Set-Content -Path $geoProbe -Encoding utf8
    $geoOut = & $geoCore -t -d (Join-Path $root 'core') -f $geoProbe 2>&1
    $geoOK = ($LASTEXITCODE -eq 0)
    Remove-Item $geoProbe -Force -ErrorAction SilentlyContinue
    if (-not $geoOK) {
        $geoOut | Select-Object -Last 10 | ForEach-Object { Write-Host $_ }
        throw "geosite.dat 校验失败：mihomo -t 未能加载 geolocation-!cn"
    }
    Write-Host "geo data validated by core (cn + geolocation-!cn)"
}

# Psiphon exit sidecar (V1): bundled when present. Both the executable and the
# official client config are required for `connect --psiphon` — the config carries
# the SponsorId / PropagationChannelId / server-list URLs without which Psiphon
# discovers zero servers. Defaults look in the source core\ dir so a dev tree
# that already has them packs them automatically.
if (-not $PsiphonExePath)    { $PsiphonExePath    = Join-Path $here 'core\psiphon.exe' }
if (-not $PsiphonConfigPath) { $PsiphonConfigPath = Join-Path $here 'core\client.config' }
if (Test-Path $PsiphonExePath) {
    Copy-Item $PsiphonExePath (Join-Path $root 'core\psiphon.exe') -Force
    Write-Host "bundled psiphon sidecar: $([math]::Round((Get-Item $PsiphonExePath).Length/1MB,1)) MB"
    # GitHub 工作流分发的 core\psiphon.exe 由本项目从固定源码独立构建。
    # 配置发布证书时同时签名 sidecar，避免主程序可信而 Psiphon 仍被策略拦截。
    if ($SignPfxPath) {
        Invoke-XehnAuthenticodeSign -Path (Join-Path $root 'core\psiphon.exe')
    }
} else {
    Write-Host "no psiphon.exe: core\psiphon.exe absent; connect --psiphon will fail until it is placed"
}
if (Test-Path $PsiphonConfigPath) {
    Copy-Item $PsiphonConfigPath (Join-Path $root 'core\client.config') -Force
    Write-Host "bundled psiphon config: $PsiphonConfigPath"
    # The initial server list travels with the config: Psiphon uses it before it
    # has a downloaded list of its own.
    $serverList = Join-Path (Split-Path -Parent $PsiphonConfigPath) 'server_list.dat'
    if (Test-Path $serverList) {
        Copy-Item $serverList (Join-Path $root 'core\server_list.dat') -Force
        Write-Host "bundled psiphon server list: $([math]::Round((Get-Item $serverList).Length/1KB,0)) KB"
    }
} else {
    Write-Host "no client.config: core\client.config absent; connect --psiphon will fail until it is placed"
}

Copy-Item (Join-Path $here 'README-portable.txt') (Join-Path $root 'README.txt')

# Third-party license inventory + the GPL-3.0 text. The ZIP bundles GPL-3.0
# binaries (mihomo, Psiphon), so redistributing it must carry both.
if (Test-Path (Join-Path $here 'THIRD_PARTY_NOTICES.md')) {
    Copy-Item (Join-Path $here 'THIRD_PARTY_NOTICES.md') (Join-Path $root 'THIRD_PARTY_NOTICES.md')
}
$gpl = Join-Path $here 'third_party\GPL-3.0.txt'
if (Test-Path $gpl) {
    New-Item -ItemType Directory -Force -Path (Join-Path $root 'licenses') | Out-Null
    Copy-Item $gpl (Join-Path $root 'licenses\GPL-3.0.txt')
    Write-Host 'bundled licenses\GPL-3.0.txt'
} else {
    Write-Host 'WARNING: third_party\GPL-3.0.txt missing — the ZIP bundles GPL-3.0 binaries and must ship the license'
}

# A release ZIP is handed to other people: it must not carry this machine's
# WARP identity or runtime state. With no warpscout-account.json, ensureAccount()
# registers a new device on the recipient's first connect/scan.
$forbiddenNames = @(
    'warpscout-account.json', 'state.json', 'settings.json', 'cache.json',
    'config.yaml', 'cache.db', 'xehn.log', 'psiphon-regions.json',
    'vpngate-underlay.json', 'vpngate-failed.json', 'vpngate-last.json',
    'vpngate-nodes.json', 'vpngate-nodes-v2.json'
)
$leaks = @(Get-ChildItem $root -Recurse -File | Where-Object {
    ($forbiddenNames -contains $_.Name) -or
    ($_.Name -like 'vpngate-*.json') -or
    ($_.Name -like 'warp-report-*.txt')
})
if ($leaks.Count -gt 0) {
    $names = ($leaks | ForEach-Object { $_.FullName.Substring($root.Length + 1) }) -join ', '
    throw "refusing to package credentials/runtime state: $names"
}

$topExes = @(Get-ChildItem $root -File -Filter *.exe)
if ($topExes.Count -ne 1 -or $topExes[0].Name -ne 'xehn.exe') {
    throw "release must expose exactly one top-level program: xehn.exe"
}

# Smart App Control / SmartScreen judge an unsigned exe by its EXACT file hash.
# 1.0.3 / 1.0.4 run on the very same enforced host because those hashes were
# published and indexed by Microsoft; a freshly built 1.0.5 hash has zero
# reputation and is blocked (Code Integrity 3077/3033) until it is indexed.
# Rebuilding overwrites the hash and throws that reputation away, so freeze the
# binary at release time and print the hash that must be kept.
$exeHash = (Get-FileHash -Algorithm SHA256 -LiteralPath (Join-Path $root 'xehn.exe')).Hash
Write-Host "xehn.exe SHA256: $exeHash"
Write-Host "IMPORTANT: publish this exact binary and do NOT rebuild/overwrite it. A new hash resets Microsoft cloud reputation and will be blocked by Smart App Control until indexed again."
# NOTE: core\mihomo.exe and core\psiphon.exe are separate PE images checked by
# SAC at launch as well (xehn.log: "An Application Control policy has blocked
# this file"); keep those binaries fixed for the same reason.

$bundledCore = Join-Path $root 'core\mihomo.exe'
if (-not (Test-Path $bundledCore) -or (Get-Item $bundledCore).Length -lt 1MB) {
    throw "release staging tree is missing core\mihomo.exe"
}

# Zip it. Compress-Archive opens every file without sharing, and a freshly
# written 20 MB exe is often still being scanned by Defender at that moment:
# retry a few times, then fall back to the .NET API, which opens read-only.
$zip = Join-Path $dist "XEHN.$Version.zip"
if (Test-Path $zip) { Remove-Item $zip -Force }
$zipped = $false
for ($i = 1; $i -le 3 -and -not $zipped; $i++) {
    try {
        Compress-Archive -Path $root -DestinationPath $zip -CompressionLevel Optimal -ErrorAction Stop
        $zipped = $true
    } catch {
        Write-Host ("compress attempt {0} failed: {1}" -f $i, $_.Exception.Message)
        Start-Sleep -Seconds 3
        if (Test-Path $zip) { Remove-Item $zip -Force -ErrorAction SilentlyContinue }
    }
}
if (-not $zipped) {
    Write-Host 'falling back to System.IO.Compression'
    Add-Type -AssemblyName System.IO.Compression.FileSystem
    [System.IO.Compression.ZipFile]::CreateFromDirectory($root, $zip, [System.IO.Compression.CompressionLevel]::Optimal, $true)
}

# Verify the archive itself, not only the staging tree: this is the artifact
# that leaves the machine.
Add-Type -AssemblyName System.IO.Compression.FileSystem
$archive = [System.IO.Compression.ZipFile]::OpenRead($zip)
try {
    $entries = @($archive.Entries | ForEach-Object { $_.FullName.Replace('\', '/') })
} finally {
    $archive.Dispose()
}
$leakedEntries = @($entries | Where-Object {
    $_ -match '(^|/)(warpscout-account\.json|state\.json|settings\.json|cache\.json|config\.yaml|cache\.db|xehn\.log|psiphon-regions\.json)$' -or
    $_ -match '(^|/)vpngate-.*\.json$' -or
    $_ -match '(^|/)warp-report-.*\.txt$'
})
if ($leakedEntries.Count -gt 0) {
    throw "archive contains credentials/runtime state: $($leakedEntries -join ', ')"
}
$zipExes = @($entries | Where-Object { $_ -match '^XEHN/[^/]+\.exe$' })
if ($zipExes.Count -ne 1) {
    throw "archive must contain exactly one top-level program, found: $($zipExes -join ', ')"
}
if (-not ($entries -contains 'XEHN/core/mihomo.exe')) {
    throw "archive is missing XEHN/core/mihomo.exe - this build would fail on first launch"
}

Write-Host ""
Write-Host "ZIP ready: $zip ($([math]::Round((Get-Item $zip).Length/1MB,1)) MB)"
Write-Host "One program: xehn.exe (no account data in the archive)"
Write-Host "Layout:"
Get-ChildItem $root -Recurse -File | ForEach-Object {
    Write-Host ("  " + $_.FullName.Substring($root.Length + 1) + "  ($([math]::Round($_.Length/1MB,2)) MB)")
}
