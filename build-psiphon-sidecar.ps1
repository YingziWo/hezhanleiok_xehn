# 在独立 Go 模块中构建 Psiphon ConsoleClient。
#
# 主程序使用 quic-go v0.60 + qpack v0.6，而 Psiphon v2.0.44 的 quic-go 分支
# 需要 qpack v0.4。Go 的单一模块构建列表无法同时选择两个 qpack 版本，所以
# 这里固定上游源码提交，在嵌套的上游 go.mod 中单独构建 sidecar。两个二进制
# 继续通过本机 SOCKS 与 JSON notice 通信，依赖和进程边界都彼此隔离。
param(
    [string]$SourceDir = "",
    [string]$OutputPath = "",
    [string]$Tag = "v2.0.44",
    [string]$ExpectedCommit = "97c7eb11de4e7f5ebb3cfe7ee4c823764ca6aa21",
    [string]$RepositoryUrl = "https://github.com/Psiphon-Labs/psiphon-tunnel-core.git"
)

$ErrorActionPreference = 'Stop'
$here = Split-Path -Parent $MyInvocation.MyCommand.Path

if (-not $SourceDir) {
    $SourceDir = Join-Path $here ".gomod\psiphon-tunnel-core-$Tag"
}
if (-not $OutputPath) {
    $OutputPath = Join-Path $here 'dist\build\psiphon-xehn.exe'
}

$go = (Get-Command go -ErrorAction Stop).Source
$git = (Get-Command git -ErrorAction Stop).Source

# 源码缓存位于被 .gitignore 排除的 .gomod；首次构建只检出构建所需目录。
# 固定 SHA 用来防止上游标签被移动后悄然换入另一份源码。
if (Test-Path -LiteralPath $SourceDir) {
    if (-not (Test-Path -LiteralPath (Join-Path $SourceDir '.git'))) {
        throw "SourceDir exists but is not a git checkout: $SourceDir"
    }
    $head = (& $git -C $SourceDir rev-parse HEAD).Trim()
    if ($LASTEXITCODE -ne 0 -or $head -ne $ExpectedCommit) {
        throw "Psiphon source commit mismatch: got $head, want $ExpectedCommit"
    }
} else {
    New-Item -ItemType Directory -Force -Path (Split-Path -Parent $SourceDir) | Out-Null
    & $git clone --depth 1 --branch $Tag --filter=blob:none --no-checkout $RepositoryUrl $SourceDir
    if ($LASTEXITCODE -ne 0) { throw "git clone failed for $Tag" }
    & $git -C $SourceDir sparse-checkout init --cone
    if ($LASTEXITCODE -ne 0) { throw 'git sparse-checkout init failed' }
    & $git -C $SourceDir sparse-checkout set ConsoleClient replace psiphon
    if ($LASTEXITCODE -ne 0) { throw 'git sparse-checkout set failed' }
    & $git -C $SourceDir checkout
    if ($LASTEXITCODE -ne 0) { throw 'git checkout failed' }
    $head = (& $git -C $SourceDir rev-parse HEAD).Trim()
    if ($LASTEXITCODE -ne 0 -or $head -ne $ExpectedCommit) {
        throw "Psiphon source commit mismatch after checkout: got $head, want $ExpectedCommit"
    }
}

foreach ($required in @('ConsoleClient\main.go', 'replace\dtls', 'go.mod', 'go.sum')) {
    if (-not (Test-Path -LiteralPath (Join-Path $SourceDir $required))) {
        throw "Psiphon source checkout is incomplete: missing $required"
    }
}

$outFull = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($OutputPath)
$outDir = Split-Path -Parent $outFull
New-Item -ItemType Directory -Force -Path $outDir | Out-Null
$tmp = "$outFull.building.exe"
if (Test-Path -LiteralPath $tmp) { Remove-Item -LiteralPath $tmp -Force }

$saved = @{}
foreach ($name in @('GOOS', 'GOARCH', 'CGO_ENABLED', 'GOTOOLCHAIN', 'GOPROXY')) {
    $saved[$name] = [Environment]::GetEnvironmentVariable($name, 'Process')
}

try {
    # Go 1.26.3 已满足上游 go 1.26.0 的源码要求；锁住本地工具链，避免构建时
    # 因上游 toolchain 注释另行下载解释器。CGO 关闭后 sqlite 相关分支不会把
    # gcc/mingw 变成 CI 的隐式前提，本机已用该组合成功产出并运行 -version。
    $env:GOOS = 'windows'
    $env:GOARCH = 'amd64'
    $env:CGO_ENABLED = '0'
    $env:GOTOOLCHAIN = 'local'
    if (-not $env:GOPROXY) {
        $env:GOPROXY = 'https://goproxy.cn,direct'
    }

    $rev = (& $git -C $SourceDir rev-parse --short=10 HEAD).Trim()
    $buildDate = (& $git -C $SourceDir show -s --format=%cI HEAD).Trim()
    $goLine = (& $go version).Trim()
    if ($goLine -notmatch '^go version\s+(\S+)') {
        throw "Cannot parse go version: $goLine"
    }
    $goVersion = $Matches[1]
    $infoPkg = 'github.com/Psiphon-Labs/psiphon-tunnel-core/psiphon/common/buildinfo'
    $ldflags = "-s -w " +
        "-X $infoPkg.buildDate=$buildDate " +
        "-X $infoPkg.buildRepo=$RepositoryUrl " +
        "-X $infoPkg.buildRev=$rev " +
        "-X $infoPkg.goVersion=$goVersion"

    Push-Location $SourceDir
    try {
        # 显式 -mod=mod 让上游自己的 go.mod/go.sum 决定依赖；主仓库的 go.mod
        # 不在当前模块边界内，因此不会把 Psiphon 的 qpack v0.4 带回主程序。
        & $go build -mod=mod -buildvcs=false -trimpath -ldflags $ldflags -o $tmp .\ConsoleClient
        if ($LASTEXITCODE -ne 0) { throw 'Psiphon ConsoleClient isolated build failed' }
    } finally {
        Pop-Location
    }
} finally {
    foreach ($name in $saved.Keys) {
        if ($null -eq $saved[$name]) {
            Remove-Item "Env:$name" -ErrorAction SilentlyContinue
        } else {
            Set-Item "Env:$name" $saved[$name]
        }
    }
}

Move-Item -LiteralPath $tmp -Destination $outFull -Force
$item = Get-Item -LiteralPath $outFull
$sha = (Get-FileHash -Algorithm SHA256 -LiteralPath $outFull).Hash
$sig = Get-AuthenticodeSignature -LiteralPath $outFull
Write-Host "Psiphon sidecar built from $Tag ($head)"
Write-Host "Output: $outFull ($($item.Length) bytes)"
Write-Host "SHA256: $sha"
Write-Host "Authenticode: $($sig.Status)"

