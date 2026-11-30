# 本地开发/运维脚本共享公共库（PowerShell 版）
# 提供高内聚、零副作用的底层辅助函数；通过点源（dot-source）加载。

if (Get-Variable -Name '_InspectCommonPs1Loaded' -Scope Script -ErrorAction SilentlyContinue) {
    if ($script:_InspectCommonPs1Loaded) {
        return
    }
}
$script:_InspectCommonPs1Loaded = $true

function Resolve-ProjectRoot {
    param(
        [string]$ScriptRoot = ""
    )

    if (-not [string]::IsNullOrWhiteSpace($ScriptRoot)) {
        $resolvedRoot = $ScriptRoot
        if (Test-Path -LiteralPath $ScriptRoot) {
            $resolvedRoot = (Resolve-Path -LiteralPath $ScriptRoot).ProviderPath
        }
        $parent = Split-Path -Parent $resolvedRoot
        if (-not [string]::IsNullOrWhiteSpace($parent)) {
            return $parent
        }
    }

    return (Get-Location).Path
}

function ConvertFrom-DotEnvLine {
    param([string]$Line)

    if ($null -eq $Line) {
        return $null
    }

    $trimmed = $Line.Trim()
    if ([string]::IsNullOrWhiteSpace($trimmed) -or $trimmed.StartsWith("#")) {
        return $null
    }

    $parts = $trimmed -split "=", 2
    if ($parts.Count -ne 2) {
        return $null
    }

    $name = $parts[0].Trim()
    if ([string]::IsNullOrWhiteSpace($name)) {
        return $null
    }

    $value = $parts[1].Trim()
    if ($value.Length -ge 2) {
        $quote = $value.Substring(0, 1)
        if (($quote -eq '"' -or $quote -eq "'") -and $value.EndsWith($quote)) {
            $value = $value.Substring(1, $value.Length - 2)
        }
    }

    return @{
        Key   = $name
        Value = $value
    }
}

function Get-DotEnvValue {
    param(
        [Alias("FilePath")]
        [string]$Path,

        [Parameter(Mandatory = $true)]
        [string]$Key,

        [Alias("DefaultValue")]
        [string]$Default = ""
    )

    if ([string]::IsNullOrWhiteSpace($Path) -or [string]::IsNullOrWhiteSpace($Key) -or -not (Test-Path -LiteralPath $Path -PathType Leaf)) {
        return $Default
    }

    try {
        foreach ($line in (Get-Content -LiteralPath $Path)) {
            $entry = ConvertFrom-DotEnvLine -Line $line
            if ($null -eq $entry) {
                continue
            }
            if ($entry.Key -eq $Key) {
                return $entry.Value
            }
        }
    } catch {
        return $Default
    }

    return $Default
}

function Get-DotEnvMap {
    param([string]$Path)

    $map = @{}
    if ([string]::IsNullOrWhiteSpace($Path) -or -not (Test-Path -LiteralPath $Path -PathType Leaf)) {
        return $map
    }

    foreach ($line in (Get-Content -LiteralPath $Path)) {
        $entry = ConvertFrom-DotEnvLine -Line $line
        if ($null -eq $entry) {
            continue
        }
        $map[$entry.Key] = $entry.Value
    }

    return $map
}

function Resolve-EnvFile {
    param(
        [string]$ProjectRoot = "",

        [Parameter(Mandatory = $true)]
        [string[]]$Candidates
    )

    foreach ($candidate in $Candidates) {
        if ([string]::IsNullOrWhiteSpace($candidate)) {
            continue
        }

        $path = if ([System.IO.Path]::IsPathRooted($candidate) -or [string]::IsNullOrWhiteSpace($ProjectRoot)) {
            $candidate
        } else {
            Join-Path $ProjectRoot $candidate
        }

        if (Test-Path -LiteralPath $path -PathType Leaf) {
            return (Resolve-Path -LiteralPath $path).ProviderPath
        }
    }

    return $null
}

function Get-DockerComposeCommand {
    $docker = Get-Command "docker" -ErrorAction SilentlyContinue
    if ($docker) {
        $versionOut = & docker compose version 2>$null
        if ($LASTEXITCODE -eq 0) {
            return @{
                Available  = $true
                Executable = "docker"
                PrefixArgs = @("compose")
                Version    = (($versionOut | Select-Object -First 1) -as [string])
            }
        }
    }

    $dockerCompose = Get-Command "docker-compose" -ErrorAction SilentlyContinue
    if ($dockerCompose) {
        $versionOut = & docker-compose version 2>$null
        if ($LASTEXITCODE -eq 0) {
            return @{
                Available  = $true
                Executable = "docker-compose"
                PrefixArgs = @()
                Version    = (($versionOut | Select-Object -First 1) -as [string])
            }
        }
    }

    return @{
        Available  = $false
        Executable = $null
        PrefixArgs = @()
        Version    = $null
    }
}

function Get-HostPort {
    param(
        [Parameter(Mandatory = $true)]
        [Alias("ContainerName")]
        [string]$Container,

        [Parameter(Mandatory = $true)]
        [int]$ContainerPort,

        [Parameter(Mandatory = $true)]
        [Alias("EnvVarName")]
        [string]$EnvVar,

        [Parameter(Mandatory = $true)]
        [int]$DefaultPort
    )

    # 1) 优先从当前 Docker 实际端口映射中解析（避免环境变量未同步导致显示错误）
    try {
        if (Get-Command "docker" -ErrorAction SilentlyContinue) {
            $mapping = docker port $Container "$ContainerPort/tcp" 2>$null
            if ($LASTEXITCODE -eq 0 -and -not [string]::IsNullOrWhiteSpace($mapping)) {
                foreach ($line in ($mapping -split "`r?`n")) {
                    $trimmed = $line.Trim()
                    if ($trimmed -match ':(\d+)\s*$') {
                        return [int]$matches[1]
                    }
                }
            }
        }
    } catch {
        # 忽略解析失败，进入后续回退逻辑
    }

    # 2) 回退：读取环境变量（需为纯数字）
    try {
        if (-not [string]::IsNullOrWhiteSpace($EnvVar)) {
            $raw = [System.Environment]::GetEnvironmentVariable($EnvVar)
            $parsed = 0
            if (-not [string]::IsNullOrWhiteSpace($raw) -and $raw.Trim() -match '^\d+$' -and [int]::TryParse($raw.Trim(), [ref]$parsed)) {
                return $parsed
            }
        }
    } catch {
        # 忽略
    }

    # 3) 最后回退：默认端口
    return $DefaultPort
}

function Get-AppVersion {
    param(
        [string]$ProjectRoot = "",
        [string]$Default = "0.0.0"
    )

    if (-not [string]::IsNullOrWhiteSpace($env:APP_VERSION)) {
        return $env:APP_VERSION
    }

    if (-not [string]::IsNullOrWhiteSpace($ProjectRoot)) {
        $versionFile = Join-Path $ProjectRoot "VERSION"
        if (Test-Path -LiteralPath $versionFile -PathType Leaf) {
            $rawVersion = Get-Content -LiteralPath $versionFile -Raw -ErrorAction SilentlyContinue
            if (-not [string]::IsNullOrWhiteSpace($rawVersion)) {
                return ($rawVersion -replace '\s+', '')
            }
        }
    }

    return $Default
}
