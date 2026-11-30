#!/usr/bin/env pwsh
<#
.SYNOPSIS
    测试与质量校验统一入口（PowerShell 版）

.DESCRIPTION
    封装后端与前端的构建/测试校验，提供单一验证入口，满足项目脚本化规范。
    - 后端：go build（可跳过）+ backend-go 单测 + tests/backend-go 外置测试模块（支持 -Package 单包 TDD）
    - 前端：tsc 类型检查（可跳过）+ jest 单元测试（支持 -TestPath TDD）
    - 安装包：installer 与 tests/installer PowerShell 脚本回归测试
    - 部署脚本：tests/deploy 下 inspect-installer.sh 等 Bash 脚本回归测试
    - E2E：frontend 的 playwright test（仅在 -Scope e2e 时显式执行，不含在 all 内）

    所有步骤默认全部执行并在结尾汇总；任一步骤失败则整体以非零码退出。

.PARAMETER Scope
    校验范围：all（默认，不含 e2e）、backend、frontend、installer、deploy、e2e

.PARAMETER SkipBuild
    跳过后端 go build（仅跑测试）

.PARAMETER SkipTypeCheck
    跳过前端 tsc 类型检查（仅跑 jest）

.PARAMETER Package
    仅测试指定 Go 包（相对模块根的路径模式，如 ./internal/devices/...）。
    供 TDD 循环取得秒级反馈；指定后跳过 go build 与全量用例，并在主模块与
    外置测试模块中各自探测该包是否存在，不存在的一侧跳过而非报错。

.PARAMETER TestPath
    仅运行路径匹配该正则的前端 jest 用例（如 tests/frontend/monitoring）。
    与 -Package 同一用途：供前端 TDD 循环取得秒级反馈；指定后跳过 tsc 类型检查。

.PARAMETER SkipBackendCheck
    [e2e] 跳过后端健康检查

.PARAMETER SkipBrowserCheck
    [e2e] 跳过 chromium 安装检查

.PARAMETER Help
    显示帮助信息

.PARAMETER PlaywrightArgs
    [e2e] 透传给 pnpm test:e2e 的额外参数（如 --ui / --headed / --grep / spec 路径）

.EXAMPLE
    .\scripts\test.ps1
    执行后端、前端、安装与部署脚本的完整校验（不含 e2e）

.EXAMPLE
    .\scripts\test.ps1 -Scope backend
    仅执行后端校验

.EXAMPLE
    .\scripts\test.ps1 -Scope e2e --headed --grep 总览
    仅执行 E2E 校验并透传参数给 playwright test

.NOTES
    文件名: test.ps1
    作者: 技术团队
    版本: 1.0.0
    环境变量 INSPECT_BACKEND_HEALTH_URL 可覆盖 E2E 后端健康端点，默认 http://localhost:18080/health
#>

[CmdletBinding()]
param(
    [ValidateSet("all", "backend", "frontend", "installer", "deploy", "e2e")]
    [string]$Scope = "all",

    [switch]$SkipBuild,

    [switch]$SkipTypeCheck,

    [string]$Package = "",

    [string]$TestPath = "",

    [switch]$SkipBackendCheck,

    [switch]$SkipBrowserCheck,

    [switch]$Help,

    [Parameter(ValueFromRemainingArguments = $true)]
    [string[]]$PlaywrightArgs = @()
)

$ErrorActionPreference = "Stop"
$ProgressPreference = "SilentlyContinue"
$ProjectRoot = Split-Path -Parent $PSScriptRoot
if ([string]::IsNullOrWhiteSpace($ProjectRoot)) {
    $ProjectRoot = (Get-Location).Path
}

function Write-ColorOutput {
    param([string]$Message, [string]$Color = "White")
    $colorMap = @{
        "Red" = [ConsoleColor]::Red; "Green" = [ConsoleColor]::Green
        "Yellow" = [ConsoleColor]::Yellow; "Blue" = [ConsoleColor]::Blue
        "Cyan" = [ConsoleColor]::Cyan; "Gray" = [ConsoleColor]::DarkGray
        "White" = [ConsoleColor]::White
    }
    Write-Host $Message -ForegroundColor $colorMap[$Color]
}

function Show-Help {
    Write-ColorOutput "测试与质量校验统一入口（PowerShell 版）" "Cyan"
    Write-Host ""
    Write-Host "用法:"
    Write-Host "  .\scripts\test.ps1 [选项]"
    Write-Host "  .\scripts\test.ps1 -Scope e2e [E2E 选项] [playwright 参数...]"
    Write-Host ""
    Write-Host "选项:"
    Write-Host "  -Scope <all|backend|frontend|installer|deploy|e2e>"
    Write-Host "                                   校验范围，默认 all（all 不含 e2e）"
    Write-Host "  -SkipBuild                       跳过后端 go build"
    Write-Host "  -SkipTypeCheck                   跳过前端 tsc 类型检查"
    Write-Host "  -Package <模式>                  仅测试指定 Go 包（如 ./internal/devices/...，跳过 gofmt 与 go build）"
    Write-Host "  -TestPath <正则>                 仅运行路径匹配的前端 jest 用例（TDD 快速反馈，跳过 tsc）"
    Write-Host "  -SkipBackendCheck                [e2e] 跳过后端健康检查"
    Write-Host "  -SkipBrowserCheck                [e2e] 跳过 chromium 安装检查"
    Write-Host "  -Help                            显示帮助"
    Write-Host ""
    Write-Host "E2E 环境变量与透传（仅 -Scope e2e 生效）:"
    Write-Host "  INSPECT_BACKEND_HEALTH_URL       后端健康端点，默认 http://localhost:18080/health"
    Write-Host "  PLAYWRIGHT_BASE_URL              前端地址，默认 http://localhost:13000（由 playwright.config.ts 读取）"
    Write-Host ""
    Write-Host "示例:"
    Write-Host "  .\scripts\test.ps1"
    Write-Host "  .\scripts\test.ps1 -Scope backend -Package ./internal/devices/..."
    Write-Host "  .\scripts\test.ps1 -Scope frontend -TestPath tests/frontend/monitoring"
    Write-Host "  .\scripts\test.ps1 -Scope e2e"
    Write-Host "  .\scripts\test.ps1 -Scope e2e --headed --grep 总览"
    Write-Host "  .\scripts\test.ps1 -Scope e2e --ui"
    Write-Host ""
}

if ($Help) {
    Show-Help
    exit 0
}

if ($Scope -ne "e2e" -and $PlaywrightArgs.Count -gt 0) {
    Write-ColorOutput "❌ 未知参数或仅 -Scope e2e 支持透传额外参数: $($PlaywrightArgs -join ' ')" "Red"
    exit 1
}

# 步骤执行结果累积；用调用运算符直接执行外部命令，避免动态字符串执行被安全软件误判。
$Script:Failures = @()

function Invoke-Step {
    param(
        [Parameter(Mandatory = $true)][string]$Name,
        [Parameter(Mandatory = $true)][string]$WorkingDirectory,
        [Parameter(Mandatory = $true)][scriptblock]$Action
    )

    Write-ColorOutput "`n🔄 $Name..." "Cyan"
    if (-not (Test-Path -LiteralPath $WorkingDirectory)) {
        Write-ColorOutput "⚠️ 跳过 $Name：目录不存在 ($WorkingDirectory)" "Yellow"
        return
    }

    $originalLocation = Get-Location
    try {
        Set-Location -LiteralPath $WorkingDirectory
        & $Action
        if ($LASTEXITCODE -ne 0 -and $null -ne $LASTEXITCODE) {
            throw "退出码 $LASTEXITCODE"
        }
        Write-ColorOutput "✅ $Name 通过" "Green"
    }
    catch {
        Write-ColorOutput "❌ $Name 失败: $($_.Exception.Message)" "Red"
        $Script:Failures += $Name
    }
    finally {
        Set-Location $originalLocation
    }
}

# Invoke-GoPackageTest 在指定模块内运行单个包的测试。
# 先用 go list 探测包是否属于该模块：-Package 场景下主模块与外置测试模块
# 通常只有一侧包含目标包，另一侧「无匹配包」是预期情况，不应计为失败。
function Invoke-GoPackageTest {
    param(
        [Parameter(Mandatory = $true)][string]$Name,
        [Parameter(Mandatory = $true)][string]$WorkingDirectory,
        [Parameter(Mandatory = $true)][string]$Pattern
    )

    if (-not (Test-Path -LiteralPath $WorkingDirectory)) {
        return
    }

    $found = $null
    $originalLocation = Get-Location
    try {
        Set-Location -LiteralPath $WorkingDirectory
        $found = & go list $Pattern 2>$null
    }
    catch {
        $found = $null
    }
    finally {
        Set-Location $originalLocation
    }

    if (-not $found) {
        Write-ColorOutput "⏭️ 跳过 $Name：模块内无匹配包 ($Pattern)" "Gray"
        return
    }

    Invoke-Step -Name $Name -WorkingDirectory $WorkingDirectory -Action { & go test $Pattern -count=1 }
}

# Invoke-GoFmtCheck 把 gofmt -l 变成门禁：它列出未格式化文件时退出码仍为 0，须自行判空。
# 依赖 .gitattributes 的 `*.go text eol=lf`，否则 Windows 上 CRLF 检出会让全仓文件都被报出。
function Invoke-GoFmtCheck {
    param(
        [Parameter(Mandatory = $true)][string]$Name,
        [Parameter(Mandatory = $true)][string]$WorkingDirectory,
        [Parameter(Mandatory = $true)][string[]]$Paths
    )

    Invoke-Step -Name $Name -WorkingDirectory $WorkingDirectory -Action {
        $unformatted = @(& gofmt -l @Paths)
        if ($unformatted.Count -gt 0) {
            $unformatted | ForEach-Object { Write-ColorOutput "   未格式化: $_" "Yellow" }
            throw "$($unformatted.Count) 个文件未经 gofmt 格式化，请运行 gofmt -w"
        }
    }
}

function Test-Backend {
    $backendDir = Join-Path $ProjectRoot "backend-go"
    $testsDir = Join-Path $ProjectRoot "tests/backend-go"

    if ($Package) {
        Invoke-GoPackageTest -Name "后端主模块测试 ($Package)" -WorkingDirectory $backendDir -Pattern $Package
        Invoke-GoPackageTest -Name "后端外置测试模块 ($Package)" -WorkingDirectory $testsDir -Pattern $Package
        return
    }

    Invoke-GoFmtCheck -Name "后端格式检查 (gofmt -l)" -WorkingDirectory $backendDir -Paths @("./cmd", "./internal")
    Invoke-GoFmtCheck -Name "外置测试格式检查 (gofmt -l)" -WorkingDirectory $testsDir -Paths @(".")
    if (-not $SkipBuild) {
        Invoke-Step -Name "后端构建 (go build ./...)" -WorkingDirectory $backendDir -Action { & go build ./... }
    }
    Invoke-Step -Name "后端主模块测试 (backend-go)" -WorkingDirectory $backendDir -Action { & go test ./... -count=1 }
    Invoke-Step -Name "后端外置测试模块 (tests/backend-go)" -WorkingDirectory $testsDir -Action { & go test ./... -count=1 }
}

function Test-Frontend {
    $frontendDir = Join-Path $ProjectRoot "frontend"

    if ($TestPath) {
        Invoke-Step -Name "前端单元测试 (jest: $TestPath)" -WorkingDirectory $frontendDir -Action { & pnpm test --runInBand $TestPath }
        return
    }

    if (-not $SkipTypeCheck) {
        Invoke-Step -Name "前端类型检查 (tsc --noEmit)" -WorkingDirectory $frontendDir -Action { & pnpm run type-check }
    }
    Invoke-Step -Name "前端单元测试 (jest)" -WorkingDirectory $frontendDir -Action { & pnpm test --runInBand }
}

function Get-PowerShellTestHost {
    $windowsPowerShell = Get-Command "powershell.exe" -ErrorAction SilentlyContinue
    if ($windowsPowerShell) {
        return $windowsPowerShell.Source
    }

    $powerShellCore = Get-Command "pwsh" -ErrorAction SilentlyContinue
    if ($powerShellCore) {
        return $powerShellCore.Source
    }

    throw "未找到 powershell.exe 或 pwsh，无法运行安装脚本测试"
}

function Test-Installer {
    $testFiles = @()
    $installerTestsDir = Join-Path $ProjectRoot "tests/installer"
    $legacyInstallerTestsDir = Join-Path $ProjectRoot "installer/tests"

    if (Test-Path -LiteralPath $installerTestsDir) {
        $testFiles += Get-ChildItem -LiteralPath $installerTestsDir -Filter "*.test.ps1" -File
    }
    if (Test-Path -LiteralPath $legacyInstallerTestsDir) {
        $testFiles += Get-ChildItem -LiteralPath $legacyInstallerTestsDir -Filter "*.tests.ps1" -File
    }

    if ($testFiles.Count -eq 0) {
        Write-ColorOutput "⚠️ 跳过安装脚本测试：未找到测试文件" "Yellow"
        return
    }

    $powerShellHost = Get-PowerShellTestHost
    foreach ($testFile in ($testFiles | Sort-Object FullName)) {
        Invoke-Step -Name "安装脚本测试 ($($testFile.Name))" -WorkingDirectory $ProjectRoot -Action {
            & $powerShellHost -NoProfile -ExecutionPolicy Bypass -File $testFile.FullName
        }
    }
}

Write-ColorOutput "🧪 测试校验入口 (范围: $Scope)" "Blue"
Write-ColorOutput ("=" * 60) "Cyan"

function Get-BashTestHost {
    # System32\bash.exe 是 WSL 启动器，它把 C:\ 路径当作 Linux 路径解释，
    # 与 Git Bash 语义不同，必须排除，否则测试会以令人费解的方式失败。
    $found = @(
        (Join-Path $env:ProgramFiles "Git\bin\bash.exe"),
        (Join-Path ${env:ProgramFiles(x86)} "Git\bin\bash.exe")
    ) | Where-Object { $_ -and (Test-Path -LiteralPath $_) } | Select-Object -First 1

    if ($found) {
        return $found
    }

    $fromPath = Get-Command "bash.exe" -ErrorAction SilentlyContinue
    if ($fromPath -and $fromPath.Source -notlike '*\System32\*') {
        return $fromPath.Source
    }

    return $null
}

function Test-Deploy {
    $deployTestsDir = Join-Path $ProjectRoot "tests/deploy"
    if (-not (Test-Path -LiteralPath $deployTestsDir)) {
        Write-ColorOutput "⚠️ 跳过部署脚本测试：未找到 tests/deploy 目录" "Yellow"
        return
    }

    $testFiles = @(Get-ChildItem -LiteralPath $deployTestsDir -Filter "*.test.sh" -File)
    if ($testFiles.Count -eq 0) {
        Write-ColorOutput "⚠️ 跳过部署脚本测试：未找到测试文件" "Yellow"
        return
    }

    $bashExe = Get-BashTestHost
    if (-not $bashExe) {
        Write-ColorOutput "⚠️ 跳过部署脚本测试：未找到 Git Bash（System32\bash.exe 为 WSL 启动器，不适用）" "Yellow"
        return
    }

    foreach ($testFile in ($testFiles | Sort-Object FullName)) {
        # Git Bash 的 dirname 不识别反斜杠，传反斜杠路径会让被测脚本算错项目根目录
        $posixPath = $testFile.FullName.Replace('\', '/')
        Invoke-Step -Name "部署脚本测试 ($($testFile.Name))" -WorkingDirectory $ProjectRoot -Action {
            & $bashExe $posixPath
        }
    }
}

function Test-E2EBackendHealth {
    $backendHealthUrl = if ($env:INSPECT_BACKEND_HEALTH_URL) { $env:INSPECT_BACKEND_HEALTH_URL } else { "http://localhost:18080/health" }
    Write-ColorOutput "`n🔄 检查后端健康端点 ($backendHealthUrl)..." "Cyan"
    try {
        $null = Invoke-WebRequest -Uri $backendHealthUrl -TimeoutSec 5 -UseBasicParsing
        Write-ColorOutput "✅ 后端在线" "Green"
        return $true
    }
    catch {
        Write-ColorOutput "❌ 后端不可达；E2E 的 global-setup 需要真实登录，请先运行 .\scripts\dev-start.ps1" "Red"
        Write-ColorOutput "   如后端跑在其他地址，设置 INSPECT_BACKEND_HEALTH_URL 或加 -SkipBackendCheck" "Yellow"
        $Script:Failures += "E2E 后端健康检查 ($backendHealthUrl)"
        return $false
    }
}

# playwright 的浏览器与库版本一一绑定，升级 @playwright/test 后须重新安装对应 revision；
# install 本身幂等：已安装时只校验标记文件、不联网。
function Install-ChromiumIfMissing {
    param([Parameter(Mandatory = $true)][string]$FrontendDir)

    Write-ColorOutput "`n🔄 确保 chromium 已安装（与 @playwright/test 版本匹配）..." "Cyan"
    $originalLocation = Get-Location
    try {
        Set-Location -LiteralPath $FrontendDir
        & pnpm exec playwright install chromium
        if ($LASTEXITCODE -ne 0 -and $null -ne $LASTEXITCODE) {
            throw "chromium 安装失败（退出码 $LASTEXITCODE）"
        }
        Write-ColorOutput "✅ chromium 已就绪" "Green"
        return $true
    }
    catch {
        Write-ColorOutput "❌ chromium 安装失败: $($_.Exception.Message)" "Red"
        $Script:Failures += "E2E chromium 安装检查"
        return $false
    }
    finally {
        Set-Location $originalLocation
    }
}

function Test-E2E {
    $frontendDir = Join-Path $ProjectRoot "frontend"
    if (-not (Test-Path -LiteralPath $frontendDir)) {
        Write-ColorOutput "❌ 前端目录不存在: $frontendDir" "Red"
        $Script:Failures += "前端 E2E 测试 (frontend 目录不存在)"
        return
    }

    if (-not $SkipBackendCheck) {
        if (-not (Test-E2EBackendHealth)) {
            return
        }
    }

    if (-not $SkipBrowserCheck) {
        if (-not (Install-ChromiumIfMissing -FrontendDir $frontendDir)) {
            return
        }
    }

    $stepName = if ($PlaywrightArgs.Count -gt 0) {
        "前端 E2E 测试 (playwright: $($PlaywrightArgs -join ' '))"
    } else {
        "前端 E2E 测试 (playwright)"
    }
    $prevFailureCount = $Script:Failures.Count
    Invoke-Step -Name $stepName -WorkingDirectory $frontendDir -Action {
        & pnpm test:e2e @PlaywrightArgs
    }
    if ($Script:Failures.Count -gt $prevFailureCount) {
        Write-ColorOutput "   报告: frontend\playwright-report\index.html" "Yellow"
    }
}

switch ($Scope) {
    "backend" { Test-Backend }
    "frontend" { Test-Frontend }
    "installer" { Test-Installer }
    "deploy" { Test-Deploy }
    "e2e" { Test-E2E }
    "all" { Test-Backend; Test-Frontend; Test-Installer; Test-Deploy }
}

Write-ColorOutput "`n$('=' * 60)" "Cyan"
if ($Script:Failures.Count -gt 0) {
    Write-ColorOutput "❌ 校验失败的步骤 ($($Script:Failures.Count)):" "Red"
    foreach ($failure in $Script:Failures) {
        Write-ColorOutput "   - $failure" "Red"
    }
    exit 1
}

Write-ColorOutput "✅ 全部校验通过" "Green"
