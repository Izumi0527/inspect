#!/usr/bin/env pwsh
<#
.SYNOPSIS
    开发环境快速启动脚本

.DESCRIPTION
    快速启动开发环境的所有必要服务，包括数据库、后端和前端服务
    提供一键启动和状态检查功能

.PARAMETER Services
    指定要启动的服务: database, backend, frontend, all (默认)

.PARAMETER Wait
    启动后等待服务就绪的时间 (秒)

.PARAMETER SkipHealthCheck
    跳过健康检查

.PARAMETER Diagnose
    仅执行开发环境诊断（不启动任何服务）

.PARAMETER Setup
    执行开发环境初始化（合并原环境设置脚本能力）

.PARAMETER SkipPrerequisites
    Setup 模式下跳过前置条件检查

.PARAMETER SkipDatabase
    Setup 模式下跳过数据库环境设置

.PARAMETER SkipTests
    Setup 模式下跳过测试验证

.PARAMETER Help
    显示帮助信息

.EXAMPLE
    .\scripts\dev-start.ps1
    启动所有开发服务

.EXAMPLE
    .\scripts\dev-start.ps1 -Services database
    仅启动数据库服务

.EXAMPLE
    .\scripts\dev-start.ps1 -Wait 30
    启动服务并等待30秒

.EXAMPLE
    .\scripts\dev-start.ps1 -Setup -SkipTests
    初始化开发环境但跳过测试验证

.NOTES
    文件名: dev-start.ps1
    作者: 技术团队
    版本: 1.0.0
    创建日期: 2025-12-10
#>

[CmdletBinding()]
param(
    [ValidateSet("database", "backend", "frontend", "all")]
    [string]$Services = "all",
    
    [ValidateRange(0, 3600)]
    [int]$Wait = 10,
    
    [switch]$SkipHealthCheck,

    [switch]$Diagnose,

    [switch]$Setup,

    [switch]$SkipPrerequisites,

    [switch]$SkipDatabase,

    [switch]$SkipTests,

    [switch]$Help
)

# 设置错误处理
$ErrorActionPreference = "Stop"
$ProgressPreference = "SilentlyContinue"
$Script:ScriptRoot = $PSScriptRoot
if ([string]::IsNullOrWhiteSpace($Script:ScriptRoot) -and $MyInvocation.MyCommand.Path) {
    $Script:ScriptRoot = Split-Path -Parent $MyInvocation.MyCommand.Path
}
if ([string]::IsNullOrWhiteSpace($Script:ScriptRoot)) {
    $candidateScriptsDir = Join-Path (Get-Location).Path "scripts"
    if (Test-Path -LiteralPath (Join-Path $candidateScriptsDir "lib\common.ps1")) {
        $Script:ScriptRoot = $candidateScriptsDir
    } else {
        $Script:ScriptRoot = (Get-Location).Path
    }
}
. (Join-Path $Script:ScriptRoot 'lib\common.ps1')
$Script:ProjectRoot = Resolve-ProjectRoot -ScriptRoot $Script:ScriptRoot
$Script:PostgresContainerName = "inspect-postgres-dev"
$Script:RedisContainerName = "inspect-redis-dev"
$Script:DockerDaemonStartTimeoutSeconds = 90
$Script:DockerDaemonPollIntervalSeconds = 2

function Show-Help {
    Write-Host @"
开发环境快速启动脚本（PowerShell 版）

用法:
  .\scripts\dev-start.ps1 [选项]

选项:
  -Services <database|backend|frontend|all>
                                 指定要启动的服务，默认 all
  -Wait <seconds>                启动后等待服务就绪的时间，默认 10
  -SkipHealthCheck               跳过健康检查
  -Diagnose                      仅执行开发环境诊断（不启动任何服务）
  -Setup                         执行开发环境初始化
  -SkipPrerequisites             Setup 模式下跳过前置条件检查
  -SkipDatabase                  Setup 模式下跳过数据库环境设置
  -SkipTests                     Setup 模式下跳过测试验证
  -Verbose                       输出更详细的诊断信息
  -Help                          显示帮助

示例:
  .\scripts\dev-start.ps1
  .\scripts\dev-start.ps1 -Services database
  .\scripts\dev-start.ps1 -Wait 30
  .\scripts\dev-start.ps1 -Setup -SkipTests
  .\scripts\dev-start.ps1 -Diagnose -Verbose
"@
}

# 颜色输出函数
function Write-ColorOutput {
    param(
        [string]$Message,
        [string]$Color = "White"
    )
    
    $colorMap = @{
        "Red" = [ConsoleColor]::Red
        "Green" = [ConsoleColor]::Green
        "Yellow" = [ConsoleColor]::Yellow
        "Blue" = [ConsoleColor]::Blue
        "Cyan" = [ConsoleColor]::Cyan
        "Magenta" = [ConsoleColor]::Magenta
        "White" = [ConsoleColor]::White
        "Gray" = [ConsoleColor]::DarkGray
    }
    
    Write-Host $Message -ForegroundColor $colorMap[$Color]
}

function Test-VerboseEnabled {
    try {
        if ($PSBoundParameters.ContainsKey("Verbose")) { return $true }
    } catch { }
    return ($VerbosePreference -ne "SilentlyContinue")
}

function Write-StatusLine {
    param(
        [Parameter(Mandatory = $true)]
        [string]$Message,

        [Parameter(Mandatory = $true)]
        [ValidateSet("OK", "WARN", "ERROR", "INFO")]
        [string]$Status,

        [string]$Detail = ""
    )

    $icon = "•"
    $color = "White"
    switch ($Status) {
        "OK" { $icon = "✅"; $color = "Green" }
        "WARN" { $icon = "⚠️"; $color = "Yellow" }
        "ERROR" { $icon = "❌"; $color = "Red" }
        "INFO" { $icon = "ℹ️"; $color = "Cyan" }
    }

    Write-Host "$icon $Message" -ForegroundColor ([ConsoleColor]::$color)
    if (-not [string]::IsNullOrWhiteSpace($Detail) -and (Test-VerboseEnabled)) {
        Write-Host "   $Detail" -ForegroundColor Gray
    }
}

# 委托调用同目录子脚本，在独立 PowerShell 进程中执行以避免作用域/退出码互相污染
function Invoke-ChildScript {
    param(
        [Parameter(Mandatory = $true)]
        [string]$ScriptPath,

        [string[]]$Arguments = @(),

        [Parameter(Mandatory = $true)]
        [string]$Description,

        [switch]$IgnoreErrors
    )

    if (-not (Test-Path -LiteralPath $ScriptPath)) {
        $missingMsg = "未找到脚本文件: $ScriptPath"
        if ($IgnoreErrors) {
            Write-ColorOutput "⚠️ $Description 失败: $missingMsg" "Yellow"
            return $false
        }
        throw $missingMsg
    }

    $psExe = $null
    try {
        $psExe = (Get-Process -Id $PID -ErrorAction Stop).Path
    } catch { }
    if ([string]::IsNullOrWhiteSpace($psExe)) {
        $cmd = Get-Command "pwsh" -ErrorAction SilentlyContinue
        if (-not $cmd) { $cmd = Get-Command "powershell" -ErrorAction SilentlyContinue }
        if ($cmd) { $psExe = $cmd.Source }
    }
    if ([string]::IsNullOrWhiteSpace($psExe)) {
        throw "未找到 PowerShell 可执行文件以调用 $ScriptPath"
    }

    $invokeArgs = @("-NoProfile")
    if ($PSVersionTable.PSEdition -ne "Core" -or $IsWindows) {
        $invokeArgs += @("-ExecutionPolicy", "Bypass")
    }
    $invokeArgs += @("-File", $ScriptPath) + $Arguments

    Write-ColorOutput "🔄 $Description..." "Cyan"
    try {
        & $psExe @invokeArgs
        if ($LASTEXITCODE -eq 0 -or $null -eq $LASTEXITCODE) {
            Write-ColorOutput "✅ $Description 完成" "Green"
            return $true
        }
        throw "脚本执行失败，退出代码: $LASTEXITCODE"
    }
    catch {
        if ($IgnoreErrors) {
            Write-ColorOutput "⚠️ $Description 失败: $($_.Exception.Message)" "Yellow"
            return $false
        }
        Write-ColorOutput "❌ $Description 失败: $($_.Exception.Message)" "Red"
        throw
    }
}

# 执行命令函数
function Invoke-CommandSafely {
    param(
        [string]$Command,
        [string]$Description,
        [string]$WorkingDirectory = $PWD,
        [switch]$IgnoreErrors,
        [switch]$Background
    )
    
    try {
        $originalLocation = Get-Location
        Set-Location $WorkingDirectory
        
        if ($Background) {
            Write-ColorOutput "🚀 后台启动: $Description" "Cyan"
            Start-Process -FilePath "powershell" -ArgumentList "-Command", $Command -WindowStyle Minimized
            return $true
        } else {
            Write-ColorOutput "🔄 $Description..." "Cyan"
            # 通过 cmd 显式调用外部命令,改用进程调用替代动态字符串执行,避免被终端安全软件误判;行为与退出码保持一致。
            $result = & cmd.exe /c $Command
            
            if ($LASTEXITCODE -eq 0 -or $null -eq $LASTEXITCODE) {
                Write-ColorOutput "✅ $Description 完成" "Green"
                return $true
            } else {
                throw "命令执行失败，退出代码: $LASTEXITCODE"
            }
        }
    }
    catch {
        if ($IgnoreErrors) {
            Write-ColorOutput "⚠️ $Description 失败: $($_.Exception.Message)" "Yellow"
            return $false
        } else {
            Write-ColorOutput "❌ $Description 失败: $($_.Exception.Message)" "Red"
            throw
        }
    }
    finally {
        Set-Location $originalLocation
    }
}

function Get-BackendDevConfig {
    param(
        [switch]$AllowMissingPort
    )

    $projectRoot = $Script:ProjectRoot
    $envFilePath = Join-Path $projectRoot ".env.development"

    $serverHost = [System.Environment]::GetEnvironmentVariable("SERVER_HOST")
    if ([string]::IsNullOrWhiteSpace($serverHost)) {
        $serverHost = Get-DotEnvValue -Path $envFilePath -Key "SERVER_HOST" -Default "127.0.0.1"
    }

    $publicHost = $serverHost
    if ([string]::IsNullOrWhiteSpace($publicHost) -or $publicHost -in @("0.0.0.0", "::", "[::]")) {
        $publicHost = "127.0.0.1"
    }

    $serverPortRaw = [System.Environment]::GetEnvironmentVariable("SERVER_PORT")
    if ([string]::IsNullOrWhiteSpace($serverPortRaw)) {
        $serverPortRaw = Get-DotEnvValue -Path $envFilePath -Key "SERVER_PORT"
    }

    $serverPort = 0
    $portError = $null
    if ([string]::IsNullOrWhiteSpace($serverPortRaw) -or -not [int]::TryParse($serverPortRaw, [ref]$serverPort) -or $serverPort -le 0 -or $serverPort -gt 65535) {
        $portError = "根目录 .env.development 或环境变量中的 SERVER_PORT 未配置或非法。"
        if (-not $AllowMissingPort) {
            throw $portError
        }
    }

    $apiUrl = [System.Environment]::GetEnvironmentVariable("NEXT_PUBLIC_API_URL")
    if ([string]::IsNullOrWhiteSpace($apiUrl)) {
        $apiUrl = Get-DotEnvValue -Path $envFilePath -Key "NEXT_PUBLIC_API_URL"
    }
    if ([string]::IsNullOrWhiteSpace($apiUrl) -and $serverPort -gt 0) {
        $apiUrl = "http://$publicHost`:$serverPort"
    }

    $wsUrl = [System.Environment]::GetEnvironmentVariable("NEXT_PUBLIC_WS_URL")
    if ([string]::IsNullOrWhiteSpace($wsUrl)) {
        $wsUrl = Get-DotEnvValue -Path $envFilePath -Key "NEXT_PUBLIC_WS_URL"
    }
    if ([string]::IsNullOrWhiteSpace($wsUrl) -and $serverPort -gt 0) {
        $wsUrl = "ws://$publicHost`:$serverPort"
    }

    $healthUrl = ""
    if ($serverPort -gt 0) {
        $healthUrl = "http://$publicHost`:$serverPort/health"
    }

    return @{
        ProjectRoot = $projectRoot
        EnvFilePath = $envFilePath
        ServerHost  = $serverHost
        PublicHost  = $publicHost
        ServerPort  = $serverPort
        ApiUrl      = $apiUrl
        WsUrl       = $wsUrl
        HealthUrl   = $healthUrl
        ErrorMessage = $portError
    }
}

# Setup 模式：合并原环境设置脚本能力。
function Test-SetupPrerequisites {
    Write-ColorOutput "`n🔍 检查开发环境前置条件..." "Blue"

    $prerequisites = @(
        @{ Command = "git"; Name = "Git 版本控制" },
        @{ Command = "docker"; Name = "Docker 容器" },
        @{ Command = "node"; Name = "Node.js 运行时" },
        @{ Command = "pnpm"; Name = "pnpm 包管理器" },
        @{ Command = "go"; Name = "Go 运行时" }
    )

    $allOk = $true
    foreach ($prereq in $prerequisites) {
        try {
            $null = Get-Command $prereq.Command -ErrorAction Stop
            Write-ColorOutput "✅ $($prereq.Name) 已安装" "Green"
        }
        catch {
            Write-ColorOutput "❌ $($prereq.Name) 未安装" "Red"
            $allOk = $false
        }
    }

    $composeInfo = Get-DockerComposeCommand
    if ($composeInfo.Available) {
        Write-ColorOutput "✅ Docker Compose 已安装" "Green"
    } else {
        Write-ColorOutput "❌ Docker Compose 未安装" "Red"
        $allOk = $false
    }

    if (-not $allOk) {
        throw "前置条件检查失败，请先安装缺失的工具"
    }

    Write-ColorOutput "✅ 所有前置条件检查通过" "Green"
}

# 确保根环境配置文件存在：缺失时按 .env.example 模板生成（不再使用共享的 .env）。
function Initialize-RootEnvFile {
    param(
        [Parameter(Mandatory = $true)]
        [string]$TargetFileName
    )

    $targetPath = Join-Path $Script:ProjectRoot $TargetFileName
    if (Test-Path -LiteralPath $targetPath) {
        return $targetPath
    }

    $examplePath = Join-Path $Script:ProjectRoot ".env.example"
    if (-not (Test-Path -LiteralPath $examplePath)) {
        throw "缺少环境模板文件 .env.example，无法生成 $TargetFileName"
    }

    Copy-Item -LiteralPath $examplePath -Destination $targetPath -Force
    Write-ColorOutput "✅ 已按 .env.example 生成环境配置文件: $TargetFileName" "Green"
    return $targetPath
}

function New-DevelopmentEnvironmentFiles {
    Write-ColorOutput "`n📄 创建开发环境配置文件..." "Blue"

    Initialize-RootEnvFile -TargetFileName ".env.development" | Out-Null

    $frontendEnvPath = "frontend\.env.local"
    if (-not (Test-Path $frontendEnvPath)) {
        $backendConfig = Get-BackendDevConfig -AllowMissingPort
        $apiUrl = if ([string]::IsNullOrWhiteSpace($backendConfig.ApiUrl)) { "http://127.0.0.1:9000" } else { $backendConfig.ApiUrl }
        $wsUrl = if ([string]::IsNullOrWhiteSpace($backendConfig.WsUrl)) { "ws://127.0.0.1:9000" } else { $backendConfig.WsUrl }

        $frontendEnvContent = @"
# API 配置
# Windows 环境建议使用 127.0.0.1，避免 localhost 被解析为 IPv6(::1) 导致连接失败。
NEXT_PUBLIC_API_URL=$apiUrl
NEXT_PUBLIC_WS_URL=$wsUrl

# 开发配置
NODE_ENV=development
NEXT_PUBLIC_ENV=development
"@
        $frontendEnvContent | Out-File -FilePath $frontendEnvPath -Encoding UTF8
        Write-ColorOutput "✅ 前端环境配置文件已创建: $frontendEnvPath" "Green"
    } else {
        Write-ColorOutput "ℹ️ 前端环境配置文件已存在，跳过创建: $frontendEnvPath" "Cyan"
    }
}

function Initialize-DatabaseEnvironment {
    Write-ColorOutput "`n🗄️ 设置数据库环境..." "Blue"

    Start-DatabaseServices

    $dbManageScript = Join-Path $Script:ScriptRoot "db-manage.ps1"
    Invoke-ChildScript -ScriptPath $dbManageScript -Arguments @("status", "-Service", "all") -Description "检查数据库服务状态" | Out-Null
}

function Initialize-BackendEnvironment {
    Write-ColorOutput "`n🔧 设置后端环境..." "Blue"

    $backendDir = "backend-go"
    if (-not (Test-Path $backendDir)) {
        Write-ColorOutput "⚠️ 后端目录不存在，跳过后端环境设置" "Yellow"
        return
    }

    $envFile = $null
    if (Test-Path ".env.development") {
        $envFile = (Resolve-Path ".env.development").Path
    }
    if ($envFile) {
        $env:ENV_FILE = $envFile
    }

    Invoke-CommandSafely "go mod download" "下载 Go 依赖" $backendDir
    Invoke-CommandSafely "go run ./cmd/migrate" "执行数据库迁移" $backendDir -IgnoreErrors
}

function Initialize-FrontendEnvironment {
    Write-ColorOutput "`n🎨 设置前端环境..." "Blue"

    $frontendDir = "frontend"
    if (-not (Test-Path $frontendDir)) {
        Write-ColorOutput "⚠️ 前端目录不存在，跳过前端环境设置" "Yellow"
        return
    }

    Invoke-CommandSafely "pnpm install" "安装前端依赖" $frontendDir
    Invoke-CommandSafely "pnpm run type-check" "前端类型检查" $frontendDir -IgnoreErrors
    Invoke-CommandSafely "pnpm run lint" "前端代码检查" $frontendDir -IgnoreErrors
}

function Invoke-DevelopmentTestValidation {
    Write-ColorOutput "`n🧪 运行开发环境测试验证..." "Blue"

    $testScript = Join-Path $Script:ScriptRoot "test.ps1"
    if (-not (Test-Path -LiteralPath $testScript)) {
        Write-ColorOutput "⚠️ 未找到测试脚本: $testScript，跳过测试验证" "Yellow"
        return
    }

    if (Test-Path (Join-Path $Script:ProjectRoot "backend-go")) {
        Invoke-ChildScript -ScriptPath $testScript -Arguments @("-Scope", "backend") -Description "后端测试" -IgnoreErrors | Out-Null
    } else {
        Write-ColorOutput "⚠️ 后端目录不存在，跳过后端测试" "Yellow"
    }

    if (Test-Path (Join-Path $Script:ProjectRoot "frontend")) {
        Invoke-ChildScript -ScriptPath $testScript -Arguments @("-Scope", "frontend") -Description "前端测试" -IgnoreErrors | Out-Null
    } else {
        Write-ColorOutput "⚠️ 前端目录不存在，跳过前端测试" "Yellow"
    }
}

function Show-SetupSummary {
    $postgresHostPort = Get-HostPort -Container "inspect-postgres-dev" -ContainerPort 5432 -EnvVar "POSTGRES_HOST_PORT" -DefaultPort 15500
    $redisHostPort = Get-HostPort -Container "inspect-redis-dev" -ContainerPort 6379 -EnvVar "REDIS_HOST_PORT" -DefaultPort 16380
    $backendConfig = Get-BackendDevConfig -AllowMissingPort

    Write-ColorOutput "`n$('=' * 60)" "Cyan"
    Write-ColorOutput "🎉 开发环境设置完成！" "Green"
    Write-ColorOutput "$('=' * 60)" "Cyan"

    Write-ColorOutput "`n📊 服务访问地址:" "Blue"
    Write-ColorOutput "  🎨 前端开发服务器: http://localhost:13000" "White"
    if ($backendConfig.ServerPort -gt 0) {
        Write-ColorOutput "  🔧 后端 API 服务器: $($backendConfig.ApiUrl)" "White"
    } else {
        Write-ColorOutput "  ⚠️ 后端端口未配置: $($backendConfig.ErrorMessage)" "Yellow"
    }
    Write-ColorOutput "  📚 API 说明: docs/api/openapi.json" "White"
    Write-ColorOutput "  🗄️ PostgreSQL: localhost:$postgresHostPort" "White"
    Write-ColorOutput "  🔴 Redis: localhost:$redisHostPort" "White"

    Write-ColorOutput "`n🚀 启动开发服务器:" "Blue"
    Write-ColorOutput "  统一入口: .\scripts\dev-start.ps1" "White"
    Write-ColorOutput "  后端: .\scripts\dev-start.ps1 -Services backend" "White"
    Write-ColorOutput "  前端: .\scripts\dev-start.ps1 -Services frontend" "White"

    Write-ColorOutput "`n🛠️ 常用命令:" "Blue"
    Write-ColorOutput "  数据库管理: .\scripts\db-manage.ps1 [start|stop|reset|backup]" "White"
    Write-ColorOutput "  后端测试: Push-Location backend-go; go test ./...; Pop-Location" "White"
    Write-ColorOutput "  前端检查: Push-Location frontend; pnpm run type-check; Pop-Location" "White"

    Write-ColorOutput "`n📖 更多信息请查看 docs\ 目录下的文档" "Yellow"
}

function Invoke-DevelopmentSetup {
    Write-ColorOutput "🚀 开始设置企业级网络设备巡检系统开发环境" "Green"
    Write-ColorOutput "$('=' * 60)" "Cyan"

    if (-not $SkipPrerequisites) {
        Test-SetupPrerequisites
    }

    New-DevelopmentEnvironmentFiles

    if (-not $SkipDatabase) {
        Initialize-DatabaseEnvironment
    }

    Initialize-BackendEnvironment
    Initialize-FrontendEnvironment

    if (-not $SkipTests) {
        Invoke-DevelopmentTestValidation
    }

    Show-SetupSummary
    Write-ColorOutput "`n✅ 开发环境设置成功完成！" "Green"
}

# 检查前置条件
function Test-Prerequisites {
    Write-ColorOutput "🔍 检查前置条件..." "Blue"
    
    $tools = @(
        @{ Command = "docker"; Name = "Docker" }
    )

    if ($Services -in @("backend", "all")) {
        $tools += @{ Command = "go"; Name = "Go 运行时" }
    }

    if ($Services -in @("frontend", "all")) {
        $tools += @{ Command = "pnpm"; Name = "pnpm 包管理器" }
    }
    
    $allOk = $true
    foreach ($tool in $tools) {
        try {
            $null = Get-Command $tool.Command -ErrorAction Stop
            Write-ColorOutput "✅ $($tool.Name) 可用" "Green"
        }
        catch {
            Write-ColorOutput "❌ $($tool.Name) 未安装或不可用" "Red"
            $allOk = $false
        }
    }

    if ($Services -in @("database", "backend", "all")) {
        $composeInfo = Get-DockerComposeCommand
        if ($composeInfo.Available) {
            Write-ColorOutput "✅ docker compose 可用" "Green"
        } else {
            Write-ColorOutput "❌ docker compose 未安装或不可用" "Red"
            $allOk = $false
        }
    }
    
    if (-not $allOk) {
        throw "前置条件检查失败，请先安装必要的工具"
    }
}

# 检查 Docker 引擎是否正在运行
function Test-DockerDaemonRunning {
    $prevErrorAction = $ErrorActionPreference
    try {
        $ErrorActionPreference = "Continue"
        $null = & docker info 2>$null
        return ($LASTEXITCODE -eq 0)
    }
    catch {
        return $false
    }
    finally {
        $ErrorActionPreference = $prevErrorAction
    }
}

# 解析本机 Docker Desktop 可执行文件路径
function Resolve-DockerDesktopPath {
    $candidates = @()

    foreach ($baseDir in @($env:ProgramFiles, $env:ProgramW6432, ${env:ProgramFiles(x86)})) {
        if (-not [string]::IsNullOrWhiteSpace($baseDir)) {
            $candidates += (Join-Path $baseDir "Docker\Docker\Docker Desktop.exe")
        }
    }

    $dockerCmd = Get-Command "docker" -ErrorAction SilentlyContinue
    if ($dockerCmd -and $dockerCmd.CommandType -eq "Application" -and -not [string]::IsNullOrWhiteSpace($dockerCmd.Source)) {
        $dir = Split-Path -Parent $dockerCmd.Source
        for ($i = 0; $i -lt 2; $i++) {
            if ([string]::IsNullOrWhiteSpace($dir)) { break }
            $dir = Split-Path -Parent $dir
        }
        if (-not [string]::IsNullOrWhiteSpace($dir)) {
            $candidates += (Join-Path $dir "Docker Desktop.exe")
        }
    }

    if (-not [string]::IsNullOrWhiteSpace($env:LocalAppData)) {
        $candidates += (Join-Path $env:LocalAppData "Docker\Docker Desktop.exe")
    }

    foreach ($candidate in ($candidates | Select-Object -Unique)) {
        if (-not [string]::IsNullOrWhiteSpace($candidate) -and (Test-Path -LiteralPath $candidate -PathType Leaf)) {
            return $candidate
        }
    }
    return $null
}

# 确保 Docker 引擎已启动；未运行时自动启动 Docker Desktop 并轮询等待就绪
function Ensure-DockerDaemonRunning {
    param(
        [int]$TimeoutSeconds = $Script:DockerDaemonStartTimeoutSeconds
    )

    $TimeoutSeconds = [Math]::Max(0, $TimeoutSeconds)
    if (Test-DockerDaemonRunning) {
        return
    }

    Write-ColorOutput "⚠️ 检测到 Docker 引擎未运行，尝试自动启动 Docker Desktop..." "Yellow"
    $dockerDesktopPath = Resolve-DockerDesktopPath
    if ([string]::IsNullOrWhiteSpace($dockerDesktopPath)) {
        throw "Docker 引擎未运行且未找到 Docker Desktop.exe，请手动启动 Docker 后重试"
    }

    $desktopProc = Get-Process -Name "Docker Desktop" -ErrorAction SilentlyContinue
    if (-not $desktopProc) {
        Write-ColorOutput "🚀 正在启动 Docker Desktop: $dockerDesktopPath" "Cyan"
        Start-Process -FilePath $dockerDesktopPath | Out-Null
    } else {
        Write-ColorOutput "⏳ Docker Desktop 进程已存在，等待 Docker 引擎就绪..." "Yellow"
    }

    $elapsed = 0
    while ($elapsed -lt $TimeoutSeconds) {
        Start-Sleep -Seconds $Script:DockerDaemonPollIntervalSeconds
        $elapsed += $Script:DockerDaemonPollIntervalSeconds
        if (Test-DockerDaemonRunning) {
            Write-ColorOutput "✅ Docker 引擎已就绪" "Green"
            return
        }
        if (($elapsed % 10) -eq 0) {
            Write-ColorOutput "⏳ 等待 Docker 引擎就绪 ($elapsed/$TimeoutSeconds 秒)..." "Yellow"
        }
    }

    throw "Docker 引擎启动超时（等待 $TimeoutSeconds 秒），请手动检查 Docker Desktop 状态后重试"
}

# 获取指定 Docker 容器的精确运行状态（running / paused / exited / created / missing / error）
function Get-DockerContainerState {
    param(
        [Parameter(Mandatory = $true)]
        [string]$ContainerName
    )

    $prevErrorAction = $ErrorActionPreference
    try {
        $ErrorActionPreference = "Continue"
        $output = & docker inspect --format "{{.State.Status}}" $ContainerName 2>&1
        if ($LASTEXITCODE -eq 0) {
            $firstLine = @($output | Where-Object { $_ -isnot [System.Management.Automation.ErrorRecord] -and -not [string]::IsNullOrWhiteSpace([string]$_) }) | Select-Object -First 1
            if ($null -eq $firstLine) { return "missing" }
            return ([string]$firstLine).Trim().ToLowerInvariant()
        }
        $errText = (@($output | ForEach-Object { [string]$_ }) -join " ")
        if ([string]::IsNullOrWhiteSpace($errText) -or $errText -match "No such object|No such container|not found") {
            return "missing"
        }
        return "error"
    }
    catch {
        return "error"
    }
    finally {
        $ErrorActionPreference = $prevErrorAction
    }
}

# 快速探测 TCP 端口连通性（避免 Test-NetConnection 失败时阻塞）
function Test-TcpPortOpen {
    param(
        [string]$HostName = "127.0.0.1",
        [int]$Port,
        [int]$TimeoutMs = 1000
    )

    if ($Port -le 0 -or $Port -gt 65535) {
        return $false
    }

    $client = New-Object System.Net.Sockets.TcpClient
    try {
        $asyncResult = $client.BeginConnect($HostName, $Port, $null, $null)
        if (-not $asyncResult.AsyncWaitHandle.WaitOne($TimeoutMs, $false)) {
            return $false
        }
        $client.EndConnect($asyncResult)
        return $client.Connected
    }
    catch {
        return $false
    }
    finally {
        $client.Close()
    }
}

# 解析开发环境数据库使用的 Docker Compose 文件
function Resolve-DatabaseComposeFile {
    foreach ($fileName in @("docker-compose.dev.yml", "docker-compose.yml")) {
        $fullPath = Join-Path $Script:ProjectRoot $fileName
        if (Test-Path -LiteralPath $fullPath -PathType Leaf) {
            return $fullPath
        }
    }
    throw "未找到 Docker Compose 配置文件 (docker-compose.dev.yml / docker-compose.yml)"
}

# 仅启动缺失或未运行的数据库容器（不触碰 backend / frontend）
function Start-MissingDatabaseContainers {
    param(
        [Parameter(Mandatory = $true)]
        [hashtable]$DbStatus
    )

    $targets = @(
        @{ Service = "postgres"; Container = $Script:PostgresContainerName; Running = $DbStatus.PostgreSQL; State = $DbStatus.PostgreSQLState },
        @{ Service = "redis"; Container = $Script:RedisContainerName; Running = $DbStatus.Redis; State = $DbStatus.RedisState }
    )

    $composeServices = @()
    foreach ($target in $targets) {
        if ($target.Running) { continue }
        if ($target.State -eq "error") {
            throw "检测容器 $($target.Container) 状态失败，请检查 Docker 守护进程或权限状态"
        }
        if ($target.State -eq "paused") {
            Write-ColorOutput "🔄 恢复已暂停的容器: $($target.Container)..." "Cyan"
            & docker unpause $target.Container
            if ($LASTEXITCODE -ne 0) {
                throw "恢复容器 $($target.Container) 失败，退出代码: $LASTEXITCODE"
            }
            continue
        }
        $composeServices += $target.Service
    }

    if ($composeServices.Count -eq 0) {
        return
    }

    $composeFile = Resolve-DatabaseComposeFile
    $composeInfo = Get-DockerComposeCommand
    if (-not $composeInfo.Available) {
        throw "未找到 docker compose 或 docker-compose"
    }

    $composeArgs = @($composeInfo.PrefixArgs) + @("-f", $composeFile, "up", "-d") + $composeServices
    Write-ColorOutput "🔄 正在启动数据库容器 ($($composeServices -join ', '))..." "Cyan"
    & $composeInfo.Executable @composeArgs
    if ($LASTEXITCODE -ne 0) {
        throw "启动数据库容器失败，退出代码: $LASTEXITCODE"
    }
    Write-ColorOutput "✅ 数据库容器启动命令已执行" "Green"
}

# 轮询等待数据库容器及宿主机端口就绪
function Wait-DatabaseServicesReady {
    param(
        [int]$TimeoutSeconds = 10
    )

    $TimeoutSeconds = [Math]::Max(0, $TimeoutSeconds)
    $elapsed = 0
    while ($elapsed -le $TimeoutSeconds) {
        $dbStatus = Test-DatabaseRunning
        if ($dbStatus.Both) {
            $pgPort = Get-HostPort -Container $Script:PostgresContainerName -ContainerPort 5432 -EnvVar "POSTGRES_HOST_PORT" -DefaultPort 15500
            $redisPort = Get-HostPort -Container $Script:RedisContainerName -ContainerPort 6379 -EnvVar "REDIS_HOST_PORT" -DefaultPort 16380
            if ((Test-TcpPortOpen -Port $pgPort) -and (Test-TcpPortOpen -Port $redisPort)) {
                Write-ColorOutput "✅ 数据库服务已就绪 (PostgreSQL: $pgPort, Redis: $redisPort)" "Green"
                return
            }
        }
        if ($elapsed -ge $TimeoutSeconds) { break }
        if ($elapsed -eq 0) {
            Write-ColorOutput "⏳ 等待数据库服务就绪 (最多 $TimeoutSeconds 秒)..." "Yellow"
        }
        Start-Sleep -Seconds 1
        $elapsed++
    }

    $finalStatus = Test-DatabaseRunning
    if (-not $finalStatus.Both) {
        Write-ColorOutput "❌ 数据库容器未能进入运行状态:" "Red"
        Write-ColorOutput "  - PostgreSQL ($($Script:PostgresContainerName)): $($finalStatus.PostgreSQLState)" "Red"
        Write-ColorOutput "  - Redis ($($Script:RedisContainerName)): $($finalStatus.RedisState)" "Red"
        throw "数据库服务启动验证失败，请检查 Docker 容器日志"
    }

    Write-ColorOutput "⚠️ 数据库容器已运行，但端口在 $TimeoutSeconds 秒内未完全响应，后续服务可能需稍候连接" "Yellow"
}

# 检查数据库容器是否已运行
function Test-DatabaseRunning {
    if (-not (Test-DockerDaemonRunning)) {
        return @{
            DockerRunning   = $false
            PostgreSQL      = $false
            Redis           = $false
            Both            = $false
            PostgreSQLState = "unknown"
            RedisState      = "unknown"
        }
    }

    $pgState = Get-DockerContainerState -ContainerName $Script:PostgresContainerName
    $redisState = Get-DockerContainerState -ContainerName $Script:RedisContainerName
    $pgRunning = ($pgState -eq "running")
    $redisRunning = ($redisState -eq "running")

    return @{
        DockerRunning   = $true
        PostgreSQL      = $pgRunning
        Redis           = $redisRunning
        Both            = ($pgRunning -and $redisRunning)
        PostgreSQLState = $pgState
        RedisState      = $redisState
    }
}

# 启动数据库服务（未启动时自动拉起 Docker 引擎及缺失的数据库容器）
function Start-DatabaseServices {
    Write-ColorOutput "`n🗄️ 检查并启动数据库服务..." "Blue"

    Ensure-DockerDaemonRunning

    $dbStatus = Test-DatabaseRunning
    if ($dbStatus.Both) {
        Write-ColorOutput "✅ 数据库服务已在运行中，跳过启动" "Green"
        Write-ColorOutput "  - PostgreSQL: $($Script:PostgresContainerName)" "Gray"
        Write-ColorOutput "  - Redis: $($Script:RedisContainerName)" "Gray"
        return
    }

    if ($dbStatus.PostgreSQL -or $dbStatus.Redis) {
        Write-ColorOutput "⚠️ 部分数据库服务已运行，将自动启动缺失服务:" "Yellow"
    } else {
        Write-ColorOutput "ℹ️ 检测到数据库容器未启动，将自动启动:" "Cyan"
    }
    Write-ColorOutput "  - PostgreSQL ($($Script:PostgresContainerName)): $($dbStatus.PostgreSQLState)" "Gray"
    Write-ColorOutput "  - Redis ($($Script:RedisContainerName)): $($dbStatus.RedisState)" "Gray"

    Start-MissingDatabaseContainers -DbStatus $dbStatus
    Wait-DatabaseServicesReady -TimeoutSeconds $Wait
}

# 启动后端服务
function Start-BackendService {
    Write-ColorOutput "`n🔧 启动后端服务..." "Blue"
    
    $backendDir = "backend-go"
    $backendConfig = Get-BackendDevConfig
    
    # 检查后端目录
    if (-not (Test-Path $backendDir)) {
        Write-ColorOutput "⚠️ 后端目录不存在，跳过后端服务启动" "Yellow"
        return
    }
    
    # 检查 Go 是否可用
    try {
        $null = Get-Command "go" -ErrorAction Stop
    }
    catch {
        Write-ColorOutput "❌ Go 运行时不可用，无法启动后端服务" "Red"
        return
    }
    
    # 启动后端开发服务器
    Write-ColorOutput "🚀 启动后端开发服务器..." "Cyan"
    Write-ColorOutput "访问地址: $($backendConfig.ApiUrl)" "White"
    Write-ColorOutput "API 说明: docs/api/openapi.json" "White"
    Write-ColorOutput "按 Ctrl+C 停止服务" "Gray"
    
    # 在新窗口中启动后端服务
    # 使用 ENV_FILE 环境变量指定配置文件路径，这样可以从 backend-go 目录运行
    $backendWorkDir = Join-Path $backendConfig.ProjectRoot $backendDir
    $backendCommand = "`$env:ENV_FILE='$($backendConfig.EnvFilePath)'; cd '$backendWorkDir'; go run ./cmd/api"
    Start-Process -FilePath "powershell" -ArgumentList "-NoExit", "-Command", $backendCommand
    
    Write-ColorOutput "✅ 后端服务已在新窗口中启动" "Green"
}

# 启动前端服务
function Start-FrontendService {
    Write-ColorOutput "`n🎨 启动前端服务..." "Blue"
    
    $frontendDir = "frontend"
    $frontendEnvPath = Join-Path $frontendDir ".env.local"
    $backendConfig = Get-BackendDevConfig
    
    # 检查前端目录
    if (-not (Test-Path $frontendDir)) {
        Write-ColorOutput "⚠️ 前端目录不存在，跳过前端服务启动" "Yellow"
        return
    }
    
    # 检查 node_modules
    if (-not (Test-Path "$frontendDir\node_modules")) {
        Write-ColorOutput "⚠️ 前端依赖未安装，正在安装..." "Yellow"
        Invoke-CommandSafely "pnpm install" "安装前端依赖" $frontendDir
    }
    
    # 检查环境配置文件
    if (-not (Test-Path $frontendEnvPath)) {
        Write-ColorOutput "⚠️ 前端环境配置文件不存在，创建默认配置..." "Yellow"
        
        $envContent = @"
NEXT_PUBLIC_API_URL=$($backendConfig.ApiUrl)
NEXT_PUBLIC_WS_URL=$($backendConfig.WsUrl)
NODE_ENV=development
NEXT_PUBLIC_ENV=development
"@
        $envContent | Out-File -FilePath $frontendEnvPath -Encoding UTF8
        Write-ColorOutput "✅ 已创建默认前端环境配置文件" "Green"
    } else {
        # 仅提示不强制覆盖：避免误把本地自定义配置改掉
        try {
            $actualApiUrl = Get-DotEnvValue -Path $frontendEnvPath -Key "NEXT_PUBLIC_API_URL"
            $actualWsUrl = Get-DotEnvValue -Path $frontendEnvPath -Key "NEXT_PUBLIC_WS_URL"
            if ($actualApiUrl -ne $backendConfig.ApiUrl -or $actualWsUrl -ne $backendConfig.WsUrl) {
                Write-ColorOutput "⚠️ 检测到 frontend/.env.local 与根 .env 中的后端地址不一致，可能导致前端请求错误地址" "Yellow"
                Write-ColorOutput "   - 当前 NEXT_PUBLIC_API_URL=${actualApiUrl}" "Gray"
                Write-ColorOutput "   - 当前 NEXT_PUBLIC_WS_URL=${actualWsUrl}" "Gray"
                Write-ColorOutput "   - 建议改为: NEXT_PUBLIC_API_URL=$($backendConfig.ApiUrl)" "Gray"
                Write-ColorOutput "   - 建议改为: NEXT_PUBLIC_WS_URL=$($backendConfig.WsUrl)" "Gray"
                Write-ColorOutput "   - 修改后请重启前端开发服务器（pnpm dev）" "Gray"
            }
        } catch { }
    }
    
    # 启动前端开发服务器
    Write-ColorOutput "🚀 启动前端开发服务器..." "Cyan"
    Write-ColorOutput "访问地址: http://localhost:13000" "White"
    Write-ColorOutput "按 Ctrl+C 停止服务" "Gray"
    
    # 在新窗口中启动前端服务
    $frontendCommand = "cd $frontendDir; pnpm dev"
    Start-Process -FilePath "powershell" -ArgumentList "-NoExit", "-Command", $frontendCommand
    
    Write-ColorOutput "✅ 前端服务已在新窗口中启动" "Green"
}

# 开发环境诊断（原 diagnose.ps1 已合并至此脚本）
function Invoke-DevDiagnose {
    Write-Host ""
    Write-ColorOutput "🔍 开发环境诊断（dev-start.ps1 -Diagnose）" "Cyan"
    Write-ColorOutput "$('=' * 60)" "Cyan"

    Write-Host ""
    Write-ColorOutput "📦 检查必需工具..." "Blue"

    $tools = @(
        @{ Name = "Docker"; Command = "docker"; Args = "--version" },
        @{ Name = "Go"; Command = "go"; Args = "version" },
        @{ Name = "Node.js"; Command = "node"; Args = "--version" },
        @{ Name = "pnpm"; Command = "pnpm"; Args = "--version" }
    )

    foreach ($tool in $tools) {
        try {
            $cmd = Get-Command $tool.Command -ErrorAction Stop
            $out = & $tool.Command $tool.Args 2>$null
            Write-StatusLine -Message $tool.Name -Status "OK" -Detail ($out -join " ")
        }
        catch {
            Write-StatusLine -Message $tool.Name -Status "ERROR" -Detail "未安装或不可用"
        }
    }

    $composeInfo = Get-DockerComposeCommand
    if ($composeInfo.Available) {
        Write-StatusLine -Message "docker compose" -Status "OK" -Detail $composeInfo.Version
    } else {
        Write-StatusLine -Message "docker compose" -Status "ERROR" -Detail "未安装或不可用"
    }

    Write-Host ""
    Write-ColorOutput "🐳 检查 Docker 服务..." "Blue"
    if (Test-DockerDaemonRunning) {
        Write-StatusLine -Message "Docker 服务" -Status "OK"
    } else {
        Write-StatusLine -Message "Docker 服务" -Status "ERROR" -Detail "Docker 未运行或无权限"
    }

    Write-Host ""
    Write-ColorOutput "🗄️ 检查数据库容器与端口..." "Blue"
    $postgresHostPort = Get-HostPort -Container "inspect-postgres-dev" -ContainerPort 5432 -EnvVar "POSTGRES_HOST_PORT" -DefaultPort 15500
    $redisHostPort = Get-HostPort -Container "inspect-redis-dev" -ContainerPort 6379 -EnvVar "REDIS_HOST_PORT" -DefaultPort 16380
    $containers = @(
        @{ Name = "PostgreSQL"; Container = "inspect-postgres-dev"; Port = $postgresHostPort },
        @{ Name = "Redis"; Container = "inspect-redis-dev"; Port = $redisHostPort }
    )

    foreach ($c in $containers) {
        try {
            $state = Get-DockerContainerState -ContainerName $c.Container
            if ($state -eq "running") {
                Write-StatusLine -Message "$($c.Name) 容器" -Status "OK" -Detail "$($c.Container) 运行中"
            } else {
                Write-StatusLine -Message "$($c.Name) 容器" -Status "WARN" -Detail "$($c.Container) 未运行 (状态: $state)"
            }
        }
        catch {
            Write-StatusLine -Message "$($c.Name) 容器" -Status "ERROR" -Detail $_.Exception.Message
        }

        try {
            $connection = Test-NetConnection -ComputerName localhost -Port $c.Port -WarningAction SilentlyContinue
            if ($connection.TcpTestSucceeded) {
                Write-StatusLine -Message "  端口 $($c.Port)" -Status "OK" -Detail "可访问"
            } else {
                Write-StatusLine -Message "  端口 $($c.Port)" -Status "WARN" -Detail "不可访问"
            }
        }
        catch {
            Write-StatusLine -Message "  端口 $($c.Port)" -Status "ERROR" -Detail $_.Exception.Message
        }
    }

    Write-Host ""
    Write-ColorOutput "📄 检查配置文件..." "Blue"
    $configFiles = @(
        @{ Name = "docker-compose.dev.yml"; Path = "docker-compose.dev.yml" },
        @{ Name = "docker-compose.prod.yml"; Path = "docker-compose.prod.yml" },
        @{ Name = "docker-compose.yml（旧版/可选）"; Path = "docker-compose.yml" },
        @{ Name = ".env.development"; Path = ".env.development" },
        @{ Name = ".env.production"; Path = ".env.production" },
        @{ Name = "frontend/.env.local"; Path = "frontend/.env.local" }
    )
    foreach ($f in $configFiles) {
        if (Test-Path $f.Path) {
            Write-StatusLine -Message $f.Name -Status "OK" -Detail "存在"
        } else {
            Write-StatusLine -Message $f.Name -Status "WARN" -Detail "不存在"
        }
    }

    Write-Host ""
    Write-ColorOutput "📁 检查目录结构..." "Blue"
    $directories = @(
        @{ Name = "backend-go"; Path = "backend-go" },
        @{ Name = "frontend"; Path = "frontend" },
        @{ Name = "database"; Path = "database" },
        @{ Name = "logs"; Path = "logs" },
        @{ Name = "data"; Path = "data" }
    )
    foreach ($d in $directories) {
        if (Test-Path $d.Path) {
            Write-StatusLine -Message $d.Name -Status "OK" -Detail "存在"
        } else {
            Write-StatusLine -Message $d.Name -Status "WARN" -Detail "不存在"
        }
    }

    Write-Host ""
    Write-ColorOutput "🔌 检查端口占用..." "Blue"
    $backendConfig = Get-BackendDevConfig -AllowMissingPort
    $ports = @(3000, $postgresHostPort, $redisHostPort, 5050, 8081)
    if ($backendConfig.ServerPort -gt 0) {
        $ports += $backendConfig.ServerPort
    } elseif (-not [string]::IsNullOrWhiteSpace($backendConfig.ErrorMessage)) {
        Write-StatusLine -Message "后端端口配置" -Status "WARN" -Detail $backendConfig.ErrorMessage
    }
    $ports = @($ports | Select-Object -Unique)
    foreach ($p in $ports) {
        try {
            if (Get-Command "Get-NetTCPConnection" -ErrorAction SilentlyContinue) {
                $connection = Get-NetTCPConnection -LocalPort $p -ErrorAction SilentlyContinue
                if ($connection) {
                    $processName = ""
                    try {
                        $process = Get-Process -Id $connection.OwningProcess -ErrorAction SilentlyContinue
                        if ($process) { $processName = $process.ProcessName }
                    } catch { }
                    $detail = if ($processName) { "被占用（进程: $processName）" } else { "被占用" }
                    Write-StatusLine -Message "端口 $p" -Status "WARN" -Detail $detail
                } else {
                    Write-StatusLine -Message "端口 $p" -Status "OK" -Detail "可用"
                }
            } else {
                Write-StatusLine -Message "端口 $p" -Status "INFO" -Detail "当前系统不支持 Get-NetTCPConnection"
            }
        }
        catch {
            Write-StatusLine -Message "端口 $p" -Status "WARN" -Detail $_.Exception.Message
        }
    }

    Write-Host ""
    Write-ColorOutput "🌐 检查 Docker 网络..." "Blue"
    try {
        $networks = docker network ls --format "{{.Name}}" 2>$null
        if ($networks -match "inspect") {
            $inspectNetworks = $networks | Select-String "inspect"
            foreach ($n in $inspectNetworks) {
                Write-StatusLine -Message ("网络: {0}" -f $n) -Status "OK"
            }
        } else {
            Write-StatusLine -Message "inspect 网络" -Status "INFO" -Detail "未创建（首次启动时会自动创建）"
        }
    }
    catch {
        Write-StatusLine -Message "Docker 网络" -Status "WARN" -Detail $_.Exception.Message
    }

    Write-Host ""
    Write-ColorOutput "📊 建议操作" "Blue"
    $dbStatus = Test-DatabaseRunning
    if ($dbStatus.Both) {
        Write-ColorOutput "  ✅ 数据库已运行，可直接启动后端/全量服务：" "Green"
        Write-ColorOutput "     .\scripts\dev-start.ps1 -Services backend" "White"
    } elseif (-not $dbStatus.PostgreSQL -and -not $dbStatus.Redis) {
        Write-ColorOutput "  🚀 数据库未运行，建议一键启动全量：" "Cyan"
        Write-ColorOutput "     .\scripts\dev-start.ps1" "White"
    } else {
        Write-ColorOutput "  ⚠️ 数据库部分服务运行中，建议重启：" "Yellow"
        Write-ColorOutput "     .\scripts\db-manage.ps1 stop" "White"
        Write-ColorOutput "     .\scripts\db-manage.ps1 start" "White"
    }

    Write-Host ""
    Write-ColorOutput "📚 更多帮助:" "Yellow"
    Write-ColorOutput "  - 脚本文档: .\scripts\README.md" "White"
    Write-ColorOutput "  - 数据库状态: .\scripts\db-manage.ps1 status" "White"
    Write-ColorOutput "  - 数据库状态检查: .\scripts\db-manage.ps1 status" "White"
}

# 健康检查
function Test-ServicesHealth {
    if ($SkipHealthCheck) {
        return
    }
    
    Write-ColorOutput "`n🏥 服务健康检查..." "Blue"
    
    # 检查数据库服务
    $postgresHostPort = Get-HostPort -Container "inspect-postgres-dev" -ContainerPort 5432 -EnvVar "POSTGRES_HOST_PORT" -DefaultPort 15500
    $redisHostPort = Get-HostPort -Container "inspect-redis-dev" -ContainerPort 6379 -EnvVar "REDIS_HOST_PORT" -DefaultPort 16380
    $dbServices = @(
        @{ Name = "PostgreSQL"; Port = $postgresHostPort; Host = "localhost" },
        @{ Name = "Redis"; Port = $redisHostPort; Host = "localhost" }
    )
    
    foreach ($service in $dbServices) {
        try {
            $connection = Test-NetConnection -ComputerName $service.Host -Port $service.Port -WarningAction SilentlyContinue
            if ($connection.TcpTestSucceeded) {
                Write-ColorOutput "✅ $($service.Name) 服务正常 ($($service.Host):$($service.Port))" "Green"
            } else {
                Write-ColorOutput "❌ $($service.Name) 服务不可达 ($($service.Host):$($service.Port))" "Red"
            }
        }
        catch {
            Write-ColorOutput "❌ $($service.Name) 服务检查失败: $($_.Exception.Message)" "Red"
        }
    }
    
    # 等待后端服务启动
    Write-ColorOutput "`n⏳ 等待后端服务启动..." "Yellow"
    Start-Sleep -Seconds 5
    
    # 检查后端健康状态（带重试）
    $backendConfig = Get-BackendDevConfig -AllowMissingPort
    if ($backendConfig.ServerPort -gt 0) {
        $backendHealthUrl = $backendConfig.HealthUrl
        $maxRetries = 3
        $retryDelay = 3
        $backendHealthy = $false

        for ($i = 1; $i -le $maxRetries; $i++) {
            try {
                $response = Invoke-WebRequest -Uri $backendHealthUrl -TimeoutSec 5 -UseBasicParsing -ErrorAction Stop
                if ($response.StatusCode -eq 200) {
                    $healthData = $response.Content | ConvertFrom-Json
                    Write-ColorOutput "✅ 后端 API 服务正常" "Green"
                    Write-ColorOutput "   - 状态: $($healthData.status)" "Gray"
                    Write-ColorOutput "   - 版本: $($healthData.version)" "Gray"
                    Write-ColorOutput "   - 端点: $backendHealthUrl" "Gray"
                    $backendHealthy = $true
                    break
                }
            }
            catch {
                if ($i -lt $maxRetries) {
                    Write-ColorOutput "⏳ 后端服务尚未就绪，等待重试 ($i/$maxRetries)..." "Yellow"
                    Start-Sleep -Seconds $retryDelay
                } else {
                    Write-ColorOutput "⚠️ 后端 API 服务暂未就绪（可能仍在启动中）" "Yellow"
                    Write-ColorOutput "   - 端点: $backendHealthUrl" "Gray"
                    Write-ColorOutput "   - 请稍后手动检查: Invoke-WebRequest $backendHealthUrl" "Gray"
                }
            }
        }
    } else {
        Write-ColorOutput "⚠️ 跳过后端健康检查：$($backendConfig.ErrorMessage)" "Yellow"
    }
    
    # 检查前端服务
    $frontendUrl = "http://localhost:13000"
    try {
        $response = Invoke-WebRequest -Uri $frontendUrl -TimeoutSec 5 -UseBasicParsing -ErrorAction Stop
        if ($response.StatusCode -eq 200) {
            Write-ColorOutput "✅ 前端应用服务正常" "Green"
            Write-ColorOutput "   - 端点: $frontendUrl" "Gray"
        } else {
            Write-ColorOutput "⚠️ 前端应用服务响应异常 (状态码: $($response.StatusCode))" "Yellow"
        }
    }
    catch {
        Write-ColorOutput "⚠️ 前端应用服务暂未就绪（可能仍在启动中）" "Yellow"
        Write-ColorOutput "   - 端点: $frontendUrl" "Gray"
    }
}

# 显示服务信息
function Show-ServiceInfo {
    $postgresHostPort = Get-HostPort -Container "inspect-postgres-dev" -ContainerPort 5432 -EnvVar "POSTGRES_HOST_PORT" -DefaultPort 15500
    $redisHostPort = Get-HostPort -Container "inspect-redis-dev" -ContainerPort 6379 -EnvVar "REDIS_HOST_PORT" -DefaultPort 16380
    $backendConfig = Get-BackendDevConfig -AllowMissingPort

    Write-ColorOutput "`n📊 开发环境服务信息:" "Blue"
    Write-ColorOutput "$('=' * 50)" "Cyan"
    
    Write-ColorOutput "`n🌐 Web 服务:" "Blue"
    Write-ColorOutput "  🎨 前端应用: http://localhost:13000" "White"
    if ($backendConfig.ServerPort -gt 0) {
        Write-ColorOutput "  🔧 后端 API: $($backendConfig.ApiUrl)" "White"
        Write-ColorOutput "  💚 健康检查: $($backendConfig.HealthUrl)" "White"
    } else {
        Write-ColorOutput "  ⚠️ 后端端口未配置: $($backendConfig.ErrorMessage)" "Yellow"
    }
    Write-ColorOutput "  📚 API 说明: docs/api/openapi.json" "White"
    Write-ColorOutput "  🔌 WS 约定: docs/api/websocket-contract.md" "White"
    
    Write-ColorOutput "`n🗄️ 数据库服务:" "Blue"
    Write-ColorOutput "  🐘 PostgreSQL: localhost:$postgresHostPort" "White"
    Write-ColorOutput "    - 数据库: inspect_system_dev" "Gray"
    Write-ColorOutput "    - 用户名: inspect_dev" "Gray"
    Write-ColorOutput "    - 密码: dev_password_2024" "Gray"
    Write-ColorOutput "  🔴 Redis: localhost:$redisHostPort" "White"
    Write-ColorOutput "    - 密码: dev_redis_2024" "Gray"
    
    Write-ColorOutput "`n🛠️ 常用命令:" "Blue"
    Write-ColorOutput "  停止数据库: .\scripts\db-manage.ps1 stop" "White"
    Write-ColorOutput "  查看日志: .\scripts\db-manage.ps1 logs" "White"
    Write-ColorOutput "  重置数据库: .\scripts\db-manage.ps1 reset" "White"
    Write-ColorOutput "  后端测试: Push-Location backend-go; go test ./...; Pop-Location" "White"
    Write-ColorOutput "  前端检查: Push-Location frontend; pnpm run type-check; Pop-Location" "White"
    if ($backendConfig.ServerPort -gt 0) {
        Write-ColorOutput "  健康检查: Invoke-WebRequest $($backendConfig.HealthUrl)" "White"
    }
    
    Write-ColorOutput "`n💡 提示:" "Yellow"
    Write-ColorOutput "  - 前端和后端服务在独立窗口中运行" "Gray"
    Write-ColorOutput "  - 使用 Ctrl+C 停止对应服务" "Gray"
    Write-ColorOutput "  - 修改代码后服务会自动重载" "Gray"
    Write-ColorOutput "  - 后端健康检查返回 JSON: {status, version, timestamp}" "Gray"
}

# 主执行函数
function Main {
    try {
        if ($Help) {
            Show-Help
            return
        }

        Set-Location $Script:ProjectRoot

        if ($Setup) {
            Invoke-DevelopmentSetup
            return
        }

        Write-ColorOutput "🚀 启动企业级网络设备巡检系统开发环境" "Green"
        Write-ColorOutput "服务范围: $Services" "Cyan"
        Write-ColorOutput "$('=' * 60)" "Cyan"

        if ($Diagnose) {
            Invoke-DevDiagnose
            return
        }

        # 首次启动自动按 .env.example 生成开发环境配置（不再依赖共享的 .env）
        Initialize-RootEnvFile -TargetFileName ".env.development" | Out-Null

        # 检查前置条件
        Test-Prerequisites
        
        # 根据参数启动相应服务
        switch ($Services) {
            "database" {
                Start-DatabaseServices
            }
            "backend" {
                Start-DatabaseServices
                Start-BackendService
            }
            "frontend" {
                Start-FrontendService
            }
            "all" {
                Start-DatabaseServices
                Start-BackendService
                Start-FrontendService
            }
        }
        
        # 健康检查
        Test-ServicesHealth
        
        # 显示服务信息
        Show-ServiceInfo
        
        Write-ColorOutput "`n✅ 开发环境启动完成！" "Green"
        Write-ColorOutput "🎯 开始愉快的开发吧！" "Magenta"
        
    }
    catch {
        Write-ColorOutput "`n❌ 开发环境启动失败: $($_.Exception.Message)" "Red"
        Write-ColorOutput "请检查错误信息并重新运行脚本" "Yellow"
        Write-ColorOutput "或运行完整环境设置: .\scripts\dev-start.ps1 -Setup" "Cyan"
        exit 1
    }
}

# 执行主函数
Main
