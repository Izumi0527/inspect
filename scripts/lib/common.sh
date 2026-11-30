#!/usr/bin/env bash
# 本地开发/运维脚本共享公共库（Bash 版）
# 提供高内聚、零副作用的底层辅助函数；仅在被 source 时定义函数，不修改调用方 errexit/nounset 配置。

if [[ -n "${_INSPECT_COMMON_SH_LOADED:-}" ]]; then
    return 0 2>/dev/null || exit 0
fi
_INSPECT_COMMON_SH_LOADED=1

# 根据脚本所在目录解析并返回仓库根目录绝对路径。
resolve_project_root() {
    local script_dir="${1:-}"
    if [[ -z "$script_dir" ]]; then
        pwd -P
        return 0
    fi
    (cd -- "$script_dir/.." && pwd -P)
}

# 读取 .env 风格配置文件中的指定键：
# 去 \r、首尾 trim、跳过空行与 # 注释、按首个 = 拆分、剥离成对单/双引号、命中首条即返回；
# 文件不存在、为空或未命中时返回 default。
dotenv_value() {
    local file_path="${1:-}"
    local key="${2:-}"
    local default_value="${3:-}"

    if [[ -z "$file_path" || -z "$key" || ! -f "$file_path" ]]; then
        printf '%s\n' "$default_value"
        return 0
    fi

    local line
    while IFS= read -r line || [[ -n "$line" ]]; do
        line="${line%$'\r'}"
        local trimmed="${line#"${line%%[![:space:]]*}"}"
        trimmed="${trimmed%"${trimmed##*[![:space:]]}"}"
        [[ -z "$trimmed" || "$trimmed" == \#* ]] && continue
        [[ "$trimmed" == *=* ]] || continue

        local name="${trimmed%%=*}"
        local value="${trimmed#*=}"
        name="${name#"${name%%[![:space:]]*}"}"
        name="${name%"${name##*[![:space:]]}"}"
        [[ -n "$name" && "$name" == "$key" ]] || continue

        value="${value#"${value%%[![:space:]]*}"}"
        value="${value%"${value##*[![:space:]]}"}"
        if [[ ${#value} -ge 2 ]]; then
            local first="${value:0:1}"
            local last="${value: -1}"
            if [[ ( "$first" == '"' || "$first" == "'" ) && "$last" == "$first" ]]; then
                value="${value:1:${#value}-2}"
            fi
        fi
        printf '%s\n' "$value"
        return 0
    done <"$file_path"

    printf '%s\n' "$default_value"
}

# 按候选顺序返回第一个存在的 env 文件路径；均不存在返回非零退出码。
resolve_env_file() {
    local project_root="${1:-}"
    shift || true

    local candidate path
    for candidate in "$@"; do
        [[ -z "$candidate" ]] && continue
        if [[ "$candidate" == /* ]]; then
            path="$candidate"
        elif [[ -n "$project_root" ]]; then
            path="$project_root/$candidate"
        else
            path="$candidate"
        fi
        if [[ -f "$path" ]]; then
            printf '%s\n' "$path"
            return 0
        fi
    done

    return 1
}

# 探测 Docker Compose 命令（优先 docker compose v2，回退 docker-compose v1）。
# 成功时设置全局数组 COMPOSE_CMD 并返回 0；不可用时清空 COMPOSE_CMD 并返回 127。
detect_compose_cmd() {
    if command -v docker >/dev/null 2>&1 && docker compose version >/dev/null 2>&1; then
        COMPOSE_CMD=(docker compose)
        return 0
    fi
    if command -v docker-compose >/dev/null 2>&1 && docker-compose version >/dev/null 2>&1; then
        COMPOSE_CMD=(docker-compose)
        return 0
    fi
    COMPOSE_CMD=()
    return 127
}

# 获取 Docker 容器映射到宿主机的端口：
# 优先从 docker port 提取 -> 其次校验纯数字环境变量 -> 最后回退默认端口。
get_host_port() {
    local container="$1"
    local container_port="$2"
    local env_var="$3"
    local default_port="$4"

    if command -v docker >/dev/null 2>&1; then
        local mapping
        mapping="$(docker port "$container" "${container_port}/tcp" 2>/dev/null | head -n 1 || true)"
        mapping="${mapping%$'\r'}"
        if [[ "$mapping" =~ :([0-9]+)[[:space:]]*$ ]]; then
            printf '%s\n' "${BASH_REMATCH[1]}"
            return 0
        fi
    fi

    local env_value=""
    if [[ -n "$env_var" ]]; then
        env_value="${!env_var:-}"
    fi
    if [[ "$env_value" =~ ^[0-9]+$ ]]; then
        printf '%s\n' "$env_value"
        return 0
    fi

    printf '%s\n' "$default_port"
}

# 读取应用版本：若外部 APP_VERSION 非空则保留 -> 否则读 <project_root>/VERSION 去空白 -> 缺失或为空回退 default（默认 0.0.0）。
get_app_version() {
    local project_root="${1:-}"
    local default_version="${2:-0.0.0}"

    local external_version="${APP_VERSION:-}"
    if [[ -n "${external_version//[[:space:]]/}" ]]; then
        printf '%s\n' "$external_version"
        return 0
    fi

    local version_file="$project_root/VERSION"
    if [[ -n "$project_root" && -f "$version_file" ]]; then
        local raw_version
        raw_version="$(tr -d ' \t\r\n' <"$version_file" 2>/dev/null || true)"
        if [[ -n "$raw_version" ]]; then
            printf '%s\n' "$raw_version"
            return 0
        fi
    fi

    printf '%s\n' "$default_version"
}
