# 构建金条管家（Windows x64）
# 需要 Go 1.27.5+（与 go.mod 一致）；推荐使用验证过的 Go 1.27.5。
# rsrc.syso 已预先放好在项目根目录，普通构建不需要重新生成图标资源。
$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
Push-Location $root
try {
    $goCmd = Get-Command go -ErrorAction SilentlyContinue
    if ($goCmd) {
        $goExe = $goCmd.Source
    } elseif (Test-Path (Join-Path $root '.tools\go\bin\go.exe')) {
        $goExe = Join-Path $root '.tools\go\bin\go.exe'
    } else {
        throw '找不到 go。请先安装 Go 1.27.5+ 并加入 PATH，或在 .tools\go 放置便携工具链。'
    }
    Write-Host "使用 Go: $goExe"
    & $goExe test -count=1 ./...
    if ($LASTEXITCODE -ne 0) { throw '测试失败，已停止构建。' }
    & $goExe vet ./...
    if ($LASTEXITCODE -ne 0) { throw 'go vet 未通过，已停止构建。' }
    & $goExe build -trimpath -ldflags '-H=windowsgui -s -w' -o '金条管家.exe' .
    if ($LASTEXITCODE -ne 0) { throw '构建失败。' }
    $exe = Get-Item (Join-Path $root '金条管家.exe')
    Write-Host ("构建成功: {0} ({1:N2} MiB)" -f $exe.Name, ($exe.Length / 1MB))
    # A sandbox/workspace folder that is marked Low integrity makes newly built
    # files inherit "Low Mandatory Level". Windows then runs the launcher at
    # Low integrity, where %APPDATA% and Chrome's user profile are denied:
    # theme saving and "打开面板" fail. Raise the exe and .bat launchers to
    # Medium so the normal user experience is used. (Failures here are
    # non-fatal: the launcher also has base-dir theme fallback and the elevated
    # runas path.)
    $icacls = Join-Path $env:SystemRoot 'System32\icacls.exe'
    if (Test-Path -LiteralPath $icacls) {
        foreach ($target in @(
            (Join-Path $root '金条管家.exe'),
            (Join-Path $root '一键启动.bat'),
            (Join-Path $root '成品\金条管家.exe'),
            (Join-Path $root '成品\一键启动.bat')
        )) {
            if (Test-Path -LiteralPath $target) {
                & $icacls $target /setintegritylevel Medium 2>$null | Out-Null
            }
        }
    }
} finally {
    Pop-Location
}
