#!/usr/bin/env bash
# 企业级网络设备巡检系统 - Ubuntu 一键安装与原地升级器（单文件自包含，零源码编译）
#
# 用法（首次安装）:
#   curl -fsSL --connect-timeout 15 --max-time 60 https://raw.githubusercontent.com/Izumi0527/inspect/main/scripts/inspect-installer.sh \
#     | sudo bash -s -- --domain inspect.example.com --yes
#
# 用法（国内加速，指定 --version 可跳过 GitHub API 查询）:
#   curl -fsSL --connect-timeout 15 --max-time 60 https://ghfast.top/https://raw.githubusercontent.com/Izumi0527/inspect/main/scripts/inspect-installer.sh \
#     | sudo bash -s -- --domain inspect.example.com --version v1.1.38 --yes
#
# 用法（原地升级，自动检测 /opt/inspect/config/.env）:
#   curl -fsSL --connect-timeout 15 --max-time 60 https://raw.githubusercontent.com/Izumi0527/inspect/main/scripts/inspect-installer.sh \
#     | sudo bash -s -- --yes
#
# 设计约束:
#   1. 全逻辑包裹在 main() 内、最后一行调用，防止 curl | bash 半截执行。
#   2. 零外部脚本 source 依赖，纯 LF 换行，目标机无需 git / Go / pnpm。
#   3. 首次安装与原地升级统一入口，原子软链切换 (/opt/inspect/current -> /opt/inspect/releases/<ver>)。

set -Eeuo pipefail

main() {
    # ==========================================
    # 基础路径与常量（允许通过环境变量覆盖）
    # ==========================================
    local REPO_SLUG="${REPO_SLUG:-Izumi0527/inspect}"
    local APP_USER="${APP_USER:-inspect}"
    local APP_ROOT="${APP_ROOT:-/opt/inspect}"
    local APP_RELEASES="${APP_RELEASES:-$APP_ROOT/releases}"
    local APP_CURRENT="${APP_CURRENT:-$APP_ROOT/current}"
    local APP_BIN="${APP_BIN:-$APP_ROOT/bin}"
    local APP_CONF="${APP_CONF:-$APP_ROOT/config}"
    local APP_LOGS="${APP_LOGS:-$APP_ROOT/logs}"
    local APP_DATA="${APP_DATA:-$APP_ROOT/data}"
    local BACKUP_DIR="${BACKUP_DIR:-$APP_ROOT/backups/postgres}"
    local ENV_FILE="${ENV_FILE:-$APP_CONF/.env}"
    local CRED_FILE="${CRED_FILE:-$APP_CONF/credentials.txt}"
    local LOCK_FILE="${LOCK_FILE:-/run/inspect-upgrade.lock}"

    local BACKEND_PORT="${BACKEND_PORT:-18080}"
    local FRONTEND_PORT="${FRONTEND_PORT:-3000}"

    local PG_VERSION="${PG_VERSION:-16}"
    local PG_CONF_DIR="/etc/postgresql/${PG_VERSION}/main"
    local NODE_MAJOR="${NODE_MAJOR:-20}"
    local NGINX_MIN_VERSION="${NGINX_MIN_VERSION:-1.30.8}"
    local NGINX_APT_KEYRING="/usr/share/keyrings/nginx-archive-keyring.gpg"
    local NGINX_APT_LIST="/etc/apt/sources.list.d/nginx.list"
    local NGINX_APT_PREF="/etc/apt/preferences.d/99nginx"

    local BACKEND_UNIT="inspect-backend"
    local FRONTEND_UNIT="inspect-frontend"
    local DB_NAME="inspect_system"
    local DB_ROLE="inspect_user"

    local GH_PROXY="${GH_PROXY:-https://ghfast.top/}"
    local WGET_RETRY_OPTS="--tries=3 --timeout=30"
    local CURL_RETRY_OPTS="--retry 3 --retry-delay 2 --connect-timeout 15 --max-time 180 --speed-limit 1024 --speed-time 30"
    local CURL_API_OPTS="--retry 2 --retry-delay 2 --connect-timeout 10 --max-time 25 --speed-limit 100 --speed-time 15"
    local FETCH_TIMEOUT="${FETCH_TIMEOUT:-600}"
    local CMD_TIMEOUT="${CMD_TIMEOUT:-1800}"
    local APT_OPTS="-o DPkg::Lock::Timeout=300"
    local MIN_DISK_MB=512
    local WARN_DISK_MB=2048

    # ==========================================
    # CLI 参数与运行期状态
    # ==========================================
    local DOMAIN=""
    local REQUESTED_VERSION="latest"
    local MODE="auto"
    local KEEP_RELEASES="${KEEP_RELEASES:-2}"
    local KEEP_BACKUPS="${KEEP_BACKUPS:-3}"
    local PG_DATA_DISK=""
    local DATA_DIR_ARG=""
    local DATA_DIR=""
    local DATA_DIR_DISABLED=false
    local SKIP_FIREWALL=false
    local SKIP_BACKUP=false
    local FORCE=false
    local ASSUME_YES=false
    local DRY_RUN=false
    local HELP=false

    local HEARTBEAT_PID=""
    local START_TS=$SECONDS
    local EFFECTIVE_MODE=""
    local TARGET_ARCH=""
    local TARGET_VERSION=""
    local OLD_VERSION=""
    local PREV_TARGET=""
    local BACKUP_FILE=""
    local BACKEND_UNIT_BAK=""
    local FRONTEND_UNIT_BAK=""
    local UNITS_MODIFIED=false
    local NGINX_SITE_FILE="/etc/nginx/conf.d/inspect.conf"
    local NGINX_LEGACY_SITE_AVAILABLE="/etc/nginx/sites-available/inspect"
    local NGINX_LEGACY_SITE_ENABLED="/etc/nginx/sites-enabled/inspect"
    local NGINX_SITE_BAK=""
    local NGINX_MODIFIED=false
    local TEMP_DIRS=()

    # ==========================================
    # 输出与通用辅助
    # ==========================================
    color() {
        local code="$1"
        shift
        if [[ -t 1 ]]; then
            printf '\033[%sm%s\033[0m\n' "$code" "$*"
        else
            printf '%s\n' "$*"
        fi
    }

    info()    { color "36" "$*"; }
    success() { color "32" "✅ $*"; }
    warn()    { color "33" "⚠️  $*"; }
    error()   { color "31" "❌ $*" >&2; }
    dim()     { color "90" "$*"; }

    die() {
        error "$*"
        exit 1
    }

    step_banner() {
        echo
        color "35" "═══════════════════════════════════════════════════════════"
        color "35" "  $*"
        color "35" "═══════════════════════════════════════════════════════════"
    }

    fmt_dur() {
        printf '%dm%02ds' $(( $1 / 60 )) $(( $1 % 60 ))
    }

    heartbeat_stop() {
        [[ -n "${HEARTBEAT_PID:-}" ]] || return 0
        kill "$HEARTBEAT_PID" 2>/dev/null || true
        wait "$HEARTBEAT_PID" 2>/dev/null || true
        HEARTBEAT_PID=""
    }

    heartbeat_start() {
        local label="$1"
        [[ "${DRY_RUN:-false}" == true ]] && return 0
        heartbeat_stop
        (
            exec 9>&- 2>/dev/null || true
            local spid="" n=0
            trap '[[ -n "$spid" ]] && kill "$spid" 2>/dev/null || true; exit 0' TERM INT
            while true; do
                sleep 60 &
                spid=$!
                wait "$spid" || exit 0
                n=$(( n + 1 ))
                color "90" "    … ${label} 进行中，已用 ${n} 分钟"
            done
        ) &
        HEARTBEAT_PID=$!
    }

    cleanup() {
        heartbeat_stop
        local d
        for d in "${TEMP_DIRS[@]:-}"; do
            [[ -n "$d" && -e "$d" ]] && rm -rf "$d" 2>/dev/null || true
        done
        if [[ -n "${BACKEND_UNIT_BAK:-}" && -f "${BACKEND_UNIT_BAK}" ]]; then
            rm -f "${BACKEND_UNIT_BAK}" 2>/dev/null || true
        fi
        if [[ -n "${FRONTEND_UNIT_BAK:-}" && -f "${FRONTEND_UNIT_BAK}" ]]; then
            rm -f "${FRONTEND_UNIT_BAK}" 2>/dev/null || true
        fi
        if [[ -n "${NGINX_SITE_BAK:-}" && -f "${NGINX_SITE_BAK}" ]]; then
            rm -f "${NGINX_SITE_BAK}" 2>/dev/null || true
        fi
    }

    on_signal() {
        local sig="$1"
        heartbeat_stop
        echo >&2
        error "执行被信号 ${sig} 中断"
        exit 130
    }

    # 不可交互时必须立即失败而非等待，避免后台进程组触发 SIGTTIN 挂起
    confirm() {
        [[ "${ASSUME_YES:-false}" == true ]] && return 0
        [[ "${DRY_RUN:-false}" == true ]] && return 0
        local prompt="$1" reply

        if [[ ! -t 0 ]] \
            || [[ "$(ps -o stat= -p $$ 2>/dev/null)" != *+* ]]; then
            error "需要交互确认，但当前 stdin 不可交互: ${prompt}"
            error "  请追加 --yes 显式确认，或改在交互式终端中执行"
            return 1
        fi

        read -r -p "$prompt [y/N] " reply
        [[ "$reply" =~ ^[Yy]$ ]]
    }

    confirm_default_yes() {
        [[ "${ASSUME_YES:-false}" == true ]] && return 0
        [[ "${DRY_RUN:-false}" == true ]] && return 0
        local prompt="$1" reply

        if [[ ! -t 0 ]] \
            || [[ "$(ps -o stat= -p $$ 2>/dev/null)" != *+* ]]; then
            error "需要交互确认，但当前 stdin 不可交互: ${prompt}"
            error "  请追加 --yes 显式确认，或改在交互式终端中执行"
            return 1
        fi

        if ! read -r -p "$prompt [Y/n] " reply; then
            return 1
        fi
        [[ -z "$reply" || "$reply" =~ ^[Yy]$ ]]
    }

    with_timeout() {
        local secs="$1" desc="$2"
        shift 2
        local rc=0
        timeout --foreground --signal=TERM --kill-after=30 "$secs" "$@" 9>&- || rc=$?
        if [[ $rc -eq 124 || $rc -eq 137 ]]; then
            error "命令超过 ${secs}s 未完成，已强制终止: ${desc}"
        fi
        return "$rc"
    }

    run() {
        if [[ "${DRY_RUN:-false}" == true ]]; then
            dim "[dry-run] $*"
            return 0
        fi
        with_timeout "$CMD_TIMEOUT" "$*" "$@"
    }

    run_sh() {
        if [[ "${DRY_RUN:-false}" == true ]]; then
            dim "[dry-run] $*"
            return 0
        fi
        with_timeout "$CMD_TIMEOUT" "$*" bash -o pipefail -c "$*"
    }

    fetch_file() {
        local dest="$1"; shift
        local url rc=1
        for url in "$@"; do
            info "  ↓ ${url}"
            local label_name="${url##*/}"
            label_name="${label_name%%\?*}"
            heartbeat_start "下载 ${label_name}"
            if with_timeout "$FETCH_TIMEOUT" "download ${url}" \
                curl -fsSL ${CURL_RETRY_OPTS} -o "$dest" "$url"; then
                heartbeat_stop
                rc=0
                break
            fi
            heartbeat_stop
            rm -f "$dest" 2>/dev/null || true
            warn "  该源下载失败，尝试回退下一源（如有）"
        done
        [[ $rc -eq 0 ]] || die "所有下载源均失败: $*"
    }

    write_managed_block() {
        local file="$1" marker="$2" content="$3"
        local begin="# ===== BEGIN ${marker} ====="
        local end="# ===== END ${marker} ====="

        if [[ "${DRY_RUN:-false}" == true ]]; then
            dim "[dry-run] 写入受管配置块 ${marker} -> ${file}"
            return 0
        fi

        touch "$file"
        local tmp_file rc=0
        tmp_file="$(mktemp)"
        awk -v b="$begin" -v e="$end" '
            $0 == b {
                if (in_block) { exit 2 }
                in_block = 1
                next
            }
            $0 == e && in_block {
                in_block = 0
                next
            }
            !in_block { print }
            END {
                if (in_block) { exit 2 }
            }
        ' "$file" >"$tmp_file" || rc=$?
        if [[ $rc -ne 0 ]]; then
            rm -f "$tmp_file"
            die "受管配置块 ${marker} 损坏（缺少结束标记或嵌套异常），已中止修改: ${file}"
        fi
        {
            printf '%s\n' "$begin"
            printf '%s\n' "$content"
            printf '%s\n' "$end"
        } >>"$tmp_file"
        cat "$tmp_file" >"$file"
        rm -f "$tmp_file"
    }

    gen_secret() {
        local want="${1:-32}"
        local raw=""
        while [[ ${#raw} -lt $want ]]; do
            raw+="$(openssl rand -base64 48 | tr -d '\n=+/')"
        done
        printf '%s' "${raw:0:$want}"
    }

    record_credential() {
        [[ "${DRY_RUN:-false}" == true ]] && return 0
        if [[ ! -f "$CRED_FILE" ]]; then
            mkdir -p "$(dirname "$CRED_FILE")"
            touch "$CRED_FILE"
        fi
        chmod 600 "$CRED_FILE"
        chown "$APP_USER:$APP_USER" "$CRED_FILE" 2>/dev/null || true
        echo "$1" >>"$CRED_FILE"
    }

    is_positive_int() {
        [[ "$1" =~ ^[1-9][0-9]*$ ]]
    }

    is_valid_port() {
        is_positive_int "$1" && [[ "$1" -le 65535 ]]
    }

    trim_version() {
        printf '%s' "$1" | tr -d ' \t\r\n'
    }

    # 严格版本格式校验：仅允许安全文件名字符，严禁路径穿越（如 .. 或 /）与前导点/连字符
    validate_version() {
        local ver="${1:-}"
        [[ -n "$ver" ]] || return 1
        [[ "$ver" != *".."* ]] || return 1
        [[ "$ver" =~ ^[0-9A-Za-z][0-9A-Za-z._-]*$ ]]
    }

    validate_domain() {
        local d="${1:-}"
        [[ -n "$d" ]] || return 1
        [[ "$d" != *".."* ]] || return 1
        [[ "$d" =~ ^[0-9A-Za-z][0-9A-Za-z.-]*$ ]]
    }

    # ==========================================
    # 帮助与参数解析
    # ==========================================
    show_help() {
        cat <<'EOF'
企业级网络设备巡检系统 - Ubuntu 一键安装与原地升级器（预编译 Release）

用法:
  sudo ./inspect-installer.sh [选项]

选项:
  --domain <域名>            对外访问域名或 IP（首次安装必填，升级时保留原配置）
  --version <版本>           目标版本: latest | vX.Y.Z | X.Y.Z（默认 latest）
  --mode <模式>              运行模式: auto | install | upgrade（默认 auto）
                             auto 检测 /opt/inspect/config/.env 不存在则安装，存在则升级
  --gh-proxy <URL>           GitHub 下载加速前缀（默认 https://ghfast.top/，传 '' 直连）
  --keep-releases <N>        升级成功后保留最近 N 个历史版本（默认 2，须为正整数）
  --keep-backups <N>         升级成功后保留最近 N 份升级前数据库备份（默认 3，须为正整数）
  --data-dir <目录>          首次安装将数据（数据库/备份/报告/日志）挂载到已有数据盘目录，如 /data（传 none 禁用自动探测）
  --pg-data-disk <设备>      首次安装时挂载独立 PostgreSQL 数据盘，如 /dev/sdb
  --skip-firewall            首次安装时跳过 ufw 防火墙配置
  --skip-backup              升级时跳过 pg_dump 升级前数据库备份
  --force                    同版本时强制重新下载并覆盖安装/升级
  --yes, -y                  跳过交互确认（非交互环境必填）
  --dry-run                  仅打印将要执行的操作，不做实际改动
  --help, -h                 显示本帮助

示例:
  # 首次安装（自动拉取最新 Release）
  curl -fsSL --connect-timeout 15 --max-time 60 https://raw.githubusercontent.com/Izumi0527/inspect/main/scripts/inspect-installer.sh \
    | sudo bash -s -- --domain inspect.example.com --yes

  # 国内加速安装并锁定版本（指定 --version 可跳过 GitHub API 查询）
  curl -fsSL --connect-timeout 15 --max-time 60 https://ghfast.top/https://raw.githubusercontent.com/Izumi0527/inspect/main/scripts/inspect-installer.sh \
    | sudo bash -s -- --domain inspect.example.com --version v1.1.38 --yes

  # 升级到最新 Release（或指定 --version v1.2.0）
  curl -fsSL --connect-timeout 15 --max-time 60 https://raw.githubusercontent.com/Izumi0527/inspect/main/scripts/inspect-installer.sh \
    | sudo bash -s -- --yes
EOF
    }

    parse_args() {
        while [[ $# -gt 0 ]]; do
            case "$1" in
                --domain)
                    [[ $# -ge 2 && -n "${2:-}" ]] || die "--domain 需要指定域名或 IP"
                    DOMAIN="$2"; shift 2 ;;
                --version)
                    [[ $# -ge 2 && -n "${2:-}" ]] || die "--version 需要指定版本号或 latest"
                    REQUESTED_VERSION="$2"; shift 2 ;;
                --mode)
                    [[ $# -ge 2 && -n "${2:-}" ]] || die "--mode 需要指定 auto|install|upgrade"
                    MODE="$2"; shift 2 ;;
                --gh-proxy)
                    [[ $# -ge 2 ]] || die "--gh-proxy 需要参数（传 '' 表示直连）"
                    GH_PROXY="$2"; shift 2 ;;
                --keep-releases)
                    [[ $# -ge 2 && -n "${2:-}" ]] || die "--keep-releases 需要正整数参数"
                    KEEP_RELEASES="$2"; shift 2 ;;
                --keep-backups)
                    [[ $# -ge 2 && -n "${2:-}" ]] || die "--keep-backups 需要正整数参数"
                    KEEP_BACKUPS="$2"; shift 2 ;;
                --pg-data-disk)
                    [[ $# -ge 2 && -n "${2:-}" ]] || die "--pg-data-disk 需要块设备路径"
                    PG_DATA_DISK="$2"; shift 2 ;;
                --data-dir)
                    [[ $# -ge 2 && -n "${2:-}" ]] || die "--data-dir 需要参数（如 /data 或 none）"
                    DATA_DIR_ARG="$2"; shift 2 ;;
                --skip-firewall)   SKIP_FIREWALL=true; shift ;;
                --skip-backup)     SKIP_BACKUP=true; shift ;;
                --force)           FORCE=true; shift ;;
                --dry-run)         DRY_RUN=true; shift ;;
                --yes|-y)          ASSUME_YES=true; shift ;;
                --help|-h)         HELP=true; shift ;;
                *) die "未知参数: $1（使用 --help 查看用法）" ;;
            esac
        done

        case "$MODE" in
            auto|install|upgrade) ;;
            *) die "无效的 --mode: ${MODE}（仅支持 auto / install / upgrade）" ;;
        esac

        is_positive_int "$KEEP_RELEASES" \
            || die "--keep-releases 必须为正整数（当前: ${KEEP_RELEASES}）"

        is_positive_int "$KEEP_BACKUPS" \
            || die "--keep-backups 必须为正整数（当前: ${KEEP_BACKUPS}）"

        if [[ -n "$GH_PROXY" && ! "$GH_PROXY" =~ ^https?://[^[:space:]]+$ ]]; then
            die "--gh-proxy 必须为 http:// 或 https:// 前缀（或传 '' 直连）: ${GH_PROXY}"
        fi

        if [[ -n "$DOMAIN" ]] && ! validate_domain "$DOMAIN"; then
            die "--domain 格式非法: ${DOMAIN}"
        fi

        if [[ -n "$DATA_DIR_ARG" ]]; then
            case "${DATA_DIR_ARG,,}" in
                none|off)
                    DATA_DIR_DISABLED=true
                    DATA_DIR=""
                    ;;
                *)
                    [[ -z "$PG_DATA_DISK" ]] || die "--data-dir 与 --pg-data-disk 不能同时使用"
                    DATA_DIR="$(normalize_and_validate_data_dir "$DATA_DIR_ARG")" || exit $?
                    ;;
            esac
        fi
    }

    # ==========================================
    # 模式探测、架构识别、Release 解析与安全下载校验
    # ==========================================
    detect_mode() {
        case "${MODE:-auto}" in
            install|upgrade)
                printf '%s\n' "$MODE"
                ;;
            auto)
                if [[ -f "$ENV_FILE" ]]; then
                    printf 'upgrade\n'
                else
                    printf 'install\n'
                fi
                ;;
            *)
                die "无效模式: ${MODE}"
                ;;
        esac
    }

    detect_arch() {
        case "$(uname -m)" in
            x86_64|amd64)  printf 'amd64\n' ;;
            aarch64|arm64) printf 'arm64\n' ;;
            *) die "不受支持的 CPU 架构: $(uname -m)（仅支持 x86_64 / aarch64）" ;;
        esac
    }

    resolve_release_version() {
        local req="${1:-latest}"
        local tag="" ver=""

        if [[ "$req" == "latest" ]]; then
            local api_opts="${CURL_API_OPTS:-${CURL_RETRY_OPTS:-}}"
            local api_url="https://api.github.com/repos/${REPO_SLUG}/releases/latest"
            local json=""
            json="$(curl -fsSL ${api_opts} -H "Accept: application/vnd.github+json" "$api_url" 2>/dev/null || true)"
            if [[ -n "$json" ]]; then
                tag="$(grep -oE '"tag_name"[[:space:]]*:[[:space:]]*"[^"]*"' <<<"$json" | head -1 \
                    | sed -E 's/^"tag_name"[[:space:]]*:[[:space:]]*"([^"]*)"$/\1/' || true)"
            fi

            if [[ -z "$tag" ]]; then
                if declare -F warn >/dev/null 2>&1; then
                    warn "GitHub Releases API 查询失败或未返回 tag_name，尝试通过镜像/网页回退解析..." >&2
                fi
                local fallback_urls=()
                if [[ -n "${GH_PROXY:-}" ]]; then
                    fallback_urls+=("${GH_PROXY%/}/https://github.com/${REPO_SLUG}/releases/latest")
                fi
                fallback_urls+=("https://github.com/${REPO_SLUG}/releases/latest")

                local slug_re="${REPO_SLUG//./\\.}"
                local fb_url="" page=""
                for fb_url in "${fallback_urls[@]}"; do
                    page="$(curl -fsSL ${api_opts} "$fb_url" 2>/dev/null || true)"
                    if [[ -n "$page" ]]; then
                        tag="$(grep -oE "/${slug_re}/releases/tag/[vV]?[0-9][0-9A-Za-z._-]*" <<<"$page" | head -1 \
                            | sed -E 's#^.*/releases/tag/##' || true)"
                        if [[ -n "$tag" ]]; then
                            break
                        fi
                    fi
                done
            fi

            [[ -n "$tag" ]] || die "无法获取最新 Release 版本（已尝试 GitHub API 与回退源），请检查网络或使用 --version vX.Y.Z 跳过版本查询"
            ver="${tag#v}"
            ver="${ver#V}"
        else
            ver="${req#v}"
            ver="${ver#V}"
        fi

        ver="$(trim_version "$ver")"
        validate_version "$ver" || die "版本号格式非法（仅允许字母、数字、点、下划线、连字符且禁止路径穿越）: ${req}"
        printf '%s\n' "$ver"
    }

    download_and_verify_release() {
        local ver="$1" arch="$2"
        validate_version "$ver" || die "版本号格式非法: ${ver}"

        local asset="inspect_${ver}_linux_${arch}.tar.gz"
        local release_dir="${APP_RELEASES}/${ver}"
        local base_url="https://github.com/${REPO_SLUG}/releases/download/v${ver}"
        local tar_url="${base_url}/${asset}"
        local sha_url="${base_url}/${asset}.sha256"

        if [[ "${DRY_RUN:-false}" == true ]]; then
            dim "[dry-run] 下载 ${tar_url} 与 ${asset}.sha256"
            dim "[dry-run] 校验 sha256sum -c 并解压至 ${release_dir}"
            return 0
        fi

        local -a tar_urls=() sha_urls=()
        if [[ -n "${GH_PROXY:-}" ]]; then
            tar_urls+=("${GH_PROXY%/}/${tar_url}")
            sha_urls+=("${GH_PROXY%/}/${sha_url}")
        fi
        tar_urls+=("${tar_url}")
        sha_urls+=("${sha_url}")

        local tmpdir
        tmpdir="$(mktemp -d)"
        TEMP_DIRS+=("$tmpdir")

        local tar_path="${tmpdir}/${asset}"
        local sha_path="${tmpdir}/${asset}.sha256"
        local extract_dir="${tmpdir}/extract"
        mkdir -p "$extract_dir"

        info "→ 下载 Release 包 ${asset}"
        fetch_file "$tar_path" "${tar_urls[@]}"
        info "→ 下载 SHA256 校验文件 ${asset}.sha256"
        fetch_file "$sha_path" "${sha_urls[@]}"

        # 严格校验 .sha256 内容格式，防止恶意校验文件中的路径穿越
        local expected_hash
        expected_hash="$(awk 'NR==1 {print $1}' "$sha_path" | tr -d '\r\n')"
        [[ "$expected_hash" =~ ^[0-9a-fA-F]{64}$ ]] \
            || die "SHA256 文件格式非法（期望 64 位十六进制摘要）: ${sha_path}"
        printf '%s  %s\n' "$expected_hash" "$asset" > "${tmpdir}/verified.sha256"

        info "→ 执行 SHA256 完整性校验"
        ( cd "$tmpdir" && sha256sum -c verified.sha256 ) \
            || die "Release 包 SHA256 校验失败，已中止安装/升级"

        info "→ 解压并校验核心发布产物"
        tar -xzf "$tar_path" -C "$extract_dir" \
            || die "解压 ${asset} 失败"

        local src_dir=""
        if [[ -d "${extract_dir}/inspect_${ver}_linux_${arch}" ]]; then
            src_dir="${extract_dir}/inspect_${ver}_linux_${arch}"
        elif [[ -f "${extract_dir}/VERSION" && -d "${extract_dir}/bin" ]]; then
            src_dir="${extract_dir}"
        else
            die "Release 包目录结构异常，未找到预期根目录"
        fi

        local req_file
        for req_file in \
            "bin/inspect-api" \
            "frontend/server.js" \
            "database/database-init-complete.sql" \
            "VERSION"; do
            [[ -f "${src_dir}/${req_file}" ]] \
                || die "Release 包缺少关键文件: ${req_file}"
        done

        chmod 755 "${src_dir}/bin/inspect-api"
        [[ -f "${src_dir}/bin/inspect-seed" ]] && chmod 755 "${src_dir}/bin/inspect-seed"

        mkdir -p "$APP_RELEASES"
        local staging="${APP_RELEASES}/.${ver}.staging.$$"
        local backup_old="${APP_RELEASES}/.${ver}.old.$$"
        rm -rf "$staging" "$backup_old"
        mv "$src_dir" "$staging"
        if id "$APP_USER" >/dev/null 2>&1; then
            chown -R "${APP_USER}:${APP_USER}" "$staging"
        fi

        if [[ -e "$release_dir" ]]; then
            mv "$release_dir" "$backup_old"
            mv "$staging" "$release_dir"
            rm -rf "$backup_old"
        else
            mv "$staging" "$release_dir"
        fi

        success "Release ${ver} 已校验并就位: ${release_dir}"
    }

    switch_current_symlink() {
        local target="$1"
        if [[ "${DRY_RUN:-false}" == true ]]; then
            dim "[dry-run] ln -sfn ${target} ${APP_CURRENT}"
            return 0
        fi
        ln -sfn "$target" "$APP_CURRENT"
        if id "$APP_USER" >/dev/null 2>&1; then
            chown -h "${APP_USER}:${APP_USER}" "$APP_CURRENT" 2>/dev/null || true
        fi
    }

    # 清理 /opt/inspect/releases 下的过期版本：保留当前软链指向版本及最近 N 个版本
    cleanup_old_releases() {
        local keep="${1:-$KEEP_RELEASES}"
        is_positive_int "$keep" || return 0
        [[ -d "$APP_RELEASES" ]] || return 0

        local current_target="" current_name=""
        if [[ -L "$APP_CURRENT" ]]; then
            current_target="$(readlink -f "$APP_CURRENT" 2>/dev/null || readlink "$APP_CURRENT" 2>/dev/null || true)"
            current_name="$(basename "$current_target" 2>/dev/null || true)"
        fi

        local d name
        local -a candidates=()
        for d in "$APP_RELEASES"/*; do
            [[ -d "$d" ]] || continue
            name="$(basename "$d")"
            [[ "$name" == "." || "$name" == ".." || "$name" == .* ]] && continue
            candidates+=("$name")
        done
        [[ ${#candidates[@]} -gt 0 ]] || return 0

        local -a sorted=()
        mapfile -t sorted < <(printf '%s\n' "${candidates[@]}" | sort -Vr)

        local kept=0 removed=0
        for name in "${sorted[@]}"; do
            if [[ -n "$current_name" && "$name" == "$current_name" ]]; then
                kept=$((kept + 1))
                continue
            fi
            if [[ $kept -lt $keep ]]; then
                kept=$((kept + 1))
                continue
            fi
            if [[ "${DRY_RUN:-false}" == true ]]; then
                dim "[dry-run] 清理历史版本: ${APP_RELEASES}/${name}"
            else
                rm -rf "${APP_RELEASES}/${name}"
                removed=$((removed + 1))
            fi
        done

        if [[ $removed -gt 0 ]]; then
            dim "  已清理 ${removed} 个旧版本（保留当前版本及最近 ${keep} 个版本）"
        fi
    }

    # 清理 $BACKUP_DIR 下的过期升级前快照：仅匹配 inspect-pre-upgrade-*.dump，绝不触碰每日备份 inspect_*.dump
    cleanup_old_upgrade_backups() {
        local keep="${1:-$KEEP_BACKUPS}"
        is_positive_int "$keep" || return 0
        [[ -d "$BACKUP_DIR" ]] || return 0

        local f name
        local -a candidates=()
        for f in "$BACKUP_DIR"/inspect-pre-upgrade-*.dump; do
            [[ -f "$f" ]] || continue
            name="$(basename "$f")"
            candidates+=("$name")
        done
        [[ ${#candidates[@]} -gt 0 ]] || return 0

        local -a sorted=()
        mapfile -t sorted < <(printf '%s\n' "${candidates[@]}" | LC_ALL=C sort -r)

        local kept=0 removed=0
        for name in "${sorted[@]}"; do
            if [[ $kept -lt $keep ]]; then
                kept=$((kept + 1))
                continue
            fi
            if [[ "${DRY_RUN:-false}" == true ]]; then
                dim "[dry-run] 清理历史升级备份: ${BACKUP_DIR}/${name}"
            else
                rm -f "${BACKUP_DIR}/${name}"
                removed=$((removed + 1))
            fi
        done

        if [[ $removed -gt 0 ]]; then
            dim "  已清理 ${removed} 份旧升级备份（保留最近 ${keep} 份）"
        fi
    }

    # ==========================================
    # apt / 系统与中间件辅助
    # ==========================================
    prepare_apt_env() {
        if [[ "${DRY_RUN:-false}" == true ]]; then
            dim "[dry-run] 准备 apt 环境（关闭 man-db 触发器、暂停自动更新）"
            return 0
        fi
        if command -v debconf-set-selections >/dev/null 2>&1; then
            echo 'man-db man-db/auto-update boolean false' | debconf-set-selections 2>/dev/null || true
        fi
        if systemctl is-active --quiet unattended-upgrades 2>/dev/null; then
            info "→ 暂停 unattended-upgrades（部署期间避免争抢 dpkg 锁）"
            systemctl stop unattended-upgrades >/dev/null 2>&1 || true
        fi
        if command -v fuser >/dev/null 2>&1; then
            local waited=0
            while fuser /var/lib/dpkg/lock-frontend >/dev/null 2>&1; do
                [[ $waited -eq 0 ]] && info "→ 等待其他 apt/dpkg 进程释放锁"
                sleep 5
                waited=$((waited + 5))
                if [[ $waited -ge 300 ]]; then
                    warn "dpkg 锁被占用已 ${waited}s，继续执行"
                    break
                fi
            done
        fi
    }

    ensure_base_cli() {
        local -a missing=()
        command -v curl >/dev/null 2>&1 || missing+=(curl ca-certificates)
        command -v tar >/dev/null 2>&1 || missing+=(tar)
        command -v sha256sum >/dev/null 2>&1 || missing+=(coreutils)
        if [[ ${#missing[@]} -gt 0 ]]; then
            if [[ "${DRY_RUN:-false}" == true ]]; then
                dim "[dry-run] apt-get install -y ${missing[*]}"
                return 0
            fi
            prepare_apt_env
            run_sh "DEBIAN_FRONTEND=noninteractive apt-get ${APT_OPTS} update -q"
            run_sh "DEBIAN_FRONTEND=noninteractive apt-get ${APT_OPTS} install -y -q ${missing[*]}"
        fi
    }

    mount_pg_disk() {
        [[ -z "$PG_DATA_DISK" ]] && return 0
        info "→ 准备 PostgreSQL 独立数据盘 $PG_DATA_DISK"
        [[ -b "$PG_DATA_DISK" ]] || die "$PG_DATA_DISK 不是有效块设备"
        if findmnt -n /var/lib/postgresql &>/dev/null; then
            dim "  /var/lib/postgresql 已挂载，跳过"
            return 0
        fi
        warn "即将格式化 $PG_DATA_DISK，该磁盘上的所有数据将被清除！"
        confirm "确认格式化 $PG_DATA_DISK ？" || die "用户取消数据盘操作"

        run mkfs.ext4 -F -L pgdata "$PG_DATA_DISK"
        run mkdir -p /var/lib/postgresql
        if ! grep -q 'LABEL=pgdata' /etc/fstab; then
            run_sh "echo 'LABEL=pgdata /var/lib/postgresql ext4 defaults,noatime 0 2' >> /etc/fstab"
        fi
        run mount -a
        success "数据盘已挂载到 /var/lib/postgresql"
    }

    normalize_and_validate_data_dir() {
        local dir="${1:-}"
        while [[ "$dir" != "/" && "$dir" == */ ]]; do
            dir="${dir%/}"
        done

        if [[ "$dir" == *$'\n'* || "$dir" == *$'\r'* || ! "$dir" =~ ^/[A-Za-z0-9._/-]+$ ]]; then
            die "--data-dir 路径格式非法（仅允许以 / 开头的字母、数字、._/-）: ${dir}"
        fi

        if [[ "$dir" == *"//"* || "${dir}/" == *"/../"* || "${dir}/" == *"/./"* ]]; then
            die "--data-dir 不允许包含 //、/./ 或 /../ 路径穿越: ${dir}"
        fi

        case "$dir" in
            ""|/|\
            /bin|/bin/*|/boot|/boot/*|\
            /dev|/dev/*|/efi|/efi/*|\
            /etc|/etc/*|/home|/home/*|\
            /lib|/lib/*|/lib64|/lib64/*|\
            /opt|/opt/inspect|/opt/inspect/*|\
            /proc|/proc/*|/root|/root/*|\
            /run|/run/*|/sbin|/sbin/*|\
            /snap|/snap/*|/sys|/sys/*|\
            /tmp|/tmp/*|/usr|/usr/*|\
            /var|/var/*)
                die "--data-dir 不允许指向系统目录: ${dir}"
                ;;
        esac

        printf '%s\n' "$dir"
    }

    detect_candidate_data_dir() {
        local mounts target fstype source opts avail_gb root_source
        local best_target="" best_fstype="" best_avail=0
        root_source="$(findmnt -rn -o SOURCE / 2>/dev/null || true)"
        mounts="$(findmnt -rn -o TARGET,FSTYPE,SOURCE,OPTIONS -t ext4,ext3,ext2,xfs,btrfs,zfs 2>/dev/null || true)"
        [[ -n "$mounts" ]] || return 0

        while IFS=$' \t' read -r target fstype source opts _; do
            [[ -n "$target" ]] || continue
            [[ "$source" == *"["* ]] && continue
            [[ -n "$root_source" && "$source" == "$root_source" ]] && continue
            [[ -n "$opts" && ",${opts}," == *",ro,"* ]] && continue

            case "$target" in
                /|/boot|/boot/*|/efi|/efi/*|/home|/home/*|/tmp|/tmp/*|/var|/var/*|/usr|/usr/*|/opt|/opt/*|/etc|/etc/*|/root|/root/*|/snap|/snap/*|/run|/run/*|/dev|/dev/*|/proc|/proc/*|/sys|/sys/*)
                    continue
                    ;;
            esac

            [[ "$target" =~ ^/[A-Za-z0-9._/-]+$ ]] || continue

            avail_gb="$(df -BG --output=avail "$target" 2>/dev/null | tail -1 | tr -dc '0-9' || true)"
            [[ -n "$avail_gb" && "$avail_gb" -ge 10 ]] || continue

            if [[ "$target" == "/data" ]]; then
                printf '%s|%s|%s\n' "$target" "$fstype" "$avail_gb"
                return 0
            fi

            if [[ "$avail_gb" -gt "$best_avail" ]]; then
                best_target="$target"
                best_fstype="$fstype"
                best_avail="$avail_gb"
            fi
        done <<<"$mounts"

        if [[ -n "$best_target" ]]; then
            printf '%s|%s|%s\n' "$best_target" "$best_fstype" "$best_avail"
        fi
    }

    resolve_install_data_dir() {
        if [[ "$DATA_DIR_DISABLED" == true ]]; then
            info "数据存储    : 系统盘 /（已通过 --data-dir none 禁用数据盘自动挂载）"
            return 0
        fi

        if [[ -n "$PG_DATA_DISK" ]]; then
            info "数据存储    : PostgreSQL 独立裸盘 ${PG_DATA_DISK}"
            return 0
        fi

        if [[ -n "$DATA_DIR" ]]; then
            if [[ "$DRY_RUN" != true && ! -d "$DATA_DIR" ]]; then
                die "数据盘目录不存在: ${DATA_DIR}（请确认数据盘已挂载，避免误把数据写入系统盘）"
            elif [[ "$DRY_RUN" == true && ! -d "$DATA_DIR" ]]; then
                warn "[dry-run] 目录 ${DATA_DIR} 当前不存在，实际安装前请先确认数据盘已挂载"
            fi

            if [[ -d "$DATA_DIR" ]]; then
                local real_dir
                real_dir="$(readlink -f "$DATA_DIR" 2>/dev/null || echo "$DATA_DIR")"
                DATA_DIR="$(normalize_and_validate_data_dir "$real_dir")" || exit $?

                if [[ "$(findmnt -n -o TARGET --target "$DATA_DIR" 2>/dev/null || true)" == "/" ]]; then
                    warn "${DATA_DIR} 当前位于根分区 / 上，并未挂载独立数据盘"
                fi
            fi

            info "数据存储    : ${DATA_DIR}（数据库/备份/报告/日志将绑定挂载至该目录）"
            return 0
        fi

        local cand=""
        cand="$(detect_candidate_data_dir)"
        if [[ -z "$cand" ]]; then
            info "数据存储    : 系统盘 /（未检测到独立数据盘挂载点；如需分流可先挂载 /data 或传 --data-dir <目录>）"
            return 0
        fi

        local cand_dir="" cand_fstype="" cand_avail=""
        IFS='|' read -r cand_dir cand_fstype cand_avail <<<"$cand"

        if ! findmnt -n /var/lib/postgresql &>/dev/null; then
            if [[ -d /var/lib/postgresql && -n "$(ls -A /var/lib/postgresql 2>/dev/null)" ]]; then
                warn "检测到独立数据盘 ${cand_dir}，但宿主机 /var/lib/postgresql 已存在非空数据，已跳过自动挂载以防遮盖；如需使用请手动迁移或显式指定 --data-dir ${cand_dir}"
                DATA_DIR=""
                return 0
            fi
            if [[ -d "${cand_dir}/postgresql" && -n "$(ls -A "${cand_dir}/postgresql" 2>/dev/null)" ]]; then
                warn "检测到独立数据盘 ${cand_dir}，但 ${cand_dir}/postgresql 已存在非空数据，已跳过自动挂载；如需复用请显式指定 --data-dir ${cand_dir}"
                DATA_DIR=""
                return 0
            fi
        fi

        info "检测到独立数据盘: ${cand_dir}（${cand_fstype}，可用 ${cand_avail} GB）"
        if [[ "$DRY_RUN" == true ]]; then
            DATA_DIR="$cand_dir"
            dim "[dry-run] 交互安装将提示是否挂载到 ${cand_dir}（--yes 模式自动启用，传 --data-dir none 可禁用）"
        elif [[ "$ASSUME_YES" == true ]]; then
            DATA_DIR="$cand_dir"
            info "  --yes 模式下将自动把数据库/备份/报告/日志挂载至 ${DATA_DIR}（传 --data-dir none 可留在系统盘）"
        else
            if confirm_default_yes "是否自动将数据库、备份、报告与日志目录挂载到 ${cand_dir}？"; then
                DATA_DIR="$cand_dir"
                info "  已启用数据盘目录: ${DATA_DIR}"
            else
                DATA_DIR=""
                info "  已跳过数据盘自动挂载，数据将保存在系统盘 /"
            fi
        fi
    }

    setup_data_dir_mounts() {
        [[ -z "$DATA_DIR" ]] && return 0
        DATA_DIR="$(normalize_and_validate_data_dir "$DATA_DIR")"

        local fstab_file="${1:-/etc/fstab}"
        local -a src_dirs=(
            "${DATA_DIR}/postgresql"
            "${DATA_DIR}/inspect-backups"
            "${DATA_DIR}/inspect-data"
            "${DATA_DIR}/inspect-logs"
        )
        local -a dst_dirs=(
            "/var/lib/postgresql"
            "${APP_ROOT}/backups"
            "${APP_DATA}"
            "${APP_LOGS}"
        )
        local -a need_mount_src=()
        local -a need_mount_dst=()
        local -a mounted_now=()
        local fstab_lines=""
        local data_root_mount="" data_root_src=""
        data_root_mount="$(findmnt -rn -o TARGET --target "$DATA_DIR" 2>/dev/null || true)"
        data_root_src="$(findmnt -rn -o SOURCE --target "$DATA_DIR" 2>/dev/null || true)"

        local i src dst cur_src rel_sub expected_src
        for i in "${!src_dirs[@]}"; do
            src="${src_dirs[$i]}"
            dst="${dst_dirs[$i]}"
            if [[ ! "$dst" =~ ^/[A-Za-z0-9._/-]+$ || "$dst" == *"//"* || "${dst}/" == *"/../"* || "${dst}/" == *"/./"* ]]; then
                die "挂载目标路径非法: ${dst}"
            fi
            if [[ -L "$src" || -L "$dst" ]]; then
                die "挂载源或目标不允许为符号链接: ${src} -> ${dst}"
            fi

            run mkdir -p "$src" "$dst"

            if [[ -n "$data_root_mount" && "$data_root_mount" != "/" ]]; then
                rel_sub="${src#"${data_root_mount}"}"
            else
                rel_sub="$src"
            fi
            expected_src=""
            [[ -n "$data_root_src" ]] && expected_src="${data_root_src}[${rel_sub}]"

            cur_src="$(findmnt -rn -o SOURCE "$dst" 2>/dev/null || true)"
            if [[ -n "$cur_src" ]]; then
                if [[ "$cur_src" == "$src" || ( -n "$expected_src" && "$cur_src" == "$expected_src" ) ]]; then
                    dim "  ${dst} 已挂载至 ${src}，保留持久化配置"
                    [[ -n "$fstab_lines" ]] && fstab_lines+=$'\n'
                    fstab_lines+="${src} ${dst} none bind,x-systemd.requires-mounts-for=${DATA_DIR} 0 0"
                else
                    warn "  ${dst} 已挂载其他存储（${cur_src}），跳过覆盖挂载"
                fi
            else
                if [[ "$DRY_RUN" != true && -n "$(ls -A "$dst" 2>/dev/null)" ]]; then
                    warn "挂载目标 ${dst} 非空，请确认不会遮盖已有文件"
                fi
                need_mount_src+=("$src")
                need_mount_dst+=("$dst")
                [[ -n "$fstab_lines" ]] && fstab_lines+=$'\n'
                fstab_lines+="${src} ${dst} none bind,x-systemd.requires-mounts-for=${DATA_DIR} 0 0"
            fi
        done

        if [[ -n "$fstab_lines" ]]; then
            if [[ "$DRY_RUN" == true ]]; then
                write_managed_block "$fstab_file" "INSPECT_DATA_DIR" "$fstab_lines"
                for i in "${!need_mount_dst[@]}"; do
                    run mount --bind "${need_mount_src[$i]}" "${need_mount_dst[$i]}"
                done
            else
                [[ -f "$fstab_file" ]] || touch "$fstab_file"
                local fstab_bak="${fstab_file}.bak.inspect.$(date +%Y%m%d_%H%M%S)"
                cp -a "$fstab_file" "$fstab_bak"
                write_managed_block "$fstab_file" "INSPECT_DATA_DIR" "$fstab_lines"

                local j mount_ok=true failed_dst=""
                for i in "${!need_mount_dst[@]}"; do
                    src="${need_mount_src[$i]}"
                    dst="${need_mount_dst[$i]}"
                    if ! mount --bind "$src" "$dst"; then
                        mount_ok=false
                        failed_dst="$dst"
                        break
                    fi
                    mounted_now+=("$dst")
                    cur_src="$(findmnt -rn -o SOURCE "$dst" 2>/dev/null || true)"
                    if [[ -n "$data_root_mount" && "$data_root_mount" != "/" ]]; then
                        rel_sub="${src#"${data_root_mount}"}"
                    else
                        rel_sub="$src"
                    fi
                    expected_src=""
                    [[ -n "$data_root_src" ]] && expected_src="${data_root_src}[${rel_sub}]"
                    if [[ -z "$cur_src" ]] || { [[ "$cur_src" != "$src" ]] && [[ -z "$expected_src" || "$cur_src" != "$expected_src" ]]; }; then
                        mount_ok=false
                        failed_dst="$dst"
                        break
                    fi
                done

                if [[ "$mount_ok" != true ]]; then
                    for ((j=${#mounted_now[@]}-1; j>=0; j--)); do
                        umount "${mounted_now[$j]}" 2>/dev/null || true
                    done
                    cp -a "$fstab_bak" "$fstab_file"
                    die "挂载失败或源核验未通过（${failed_dst}），已自动卸载本次新增挂载并还原 ${fstab_file}（备份：${fstab_bak}）"
                fi
            fi
        fi

        success "数据盘目录已挂载完成（${DATA_DIR}）"
    }

    build_cert_san() {
        local host="$1"
        if [[ "$host" =~ ^[0-9]{1,3}(\.[0-9]{1,3}){3}$ ]]; then
            printf 'IP:%s,IP:127.0.0.1,DNS:localhost' "$host"
        else
            printf 'DNS:%s,DNS:localhost,IP:127.0.0.1' "$host"
        fi
    }

    cert_san_covers() {
        local cert="$1" host="$2" san escaped
        [[ -f "$cert" ]] || return 1
        san="$(openssl x509 -in "$cert" -noout -ext subjectAltName 2>/dev/null)" || return 1
        [[ -n "$san" ]] || return 1
        escaped="${host//./\\.}"
        if [[ "$host" =~ ^[0-9]{1,3}(\.[0-9]{1,3}){3}$ ]]; then
            grep -qE "IP Address:${escaped}([^0-9]|$)" <<<"$san"
        else
            grep -qiE "DNS:${escaped}([^0-9A-Za-z.-]|$)" <<<"$san"
        fi
    }

    write_backend_unit() {
        if [[ "${DRY_RUN:-false}" == true ]]; then
            dim "[dry-run] 写入 /etc/systemd/system/${BACKEND_UNIT}.service"
            return 0
        fi
        cat >"/etc/systemd/system/${BACKEND_UNIT}.service" <<UNITEOF
[Unit]
Description=Inspect Network Device Inspection API
After=network-online.target postgresql.service redis-server.service
Wants=network-online.target
Requires=postgresql.service redis-server.service

[Service]
Type=simple
User=${APP_USER}
Group=${APP_USER}

WorkingDirectory=${APP_ROOT}
Environment="ENV_FILE=${ENV_FILE}"
ExecStart=${APP_CURRENT}/bin/inspect-api

Restart=always
RestartSec=5s

AmbientCapabilities=CAP_NET_BIND_SERVICE CAP_NET_RAW
CapabilityBoundingSet=CAP_NET_BIND_SERVICE CAP_NET_RAW

LimitNOFILE=65536
LimitNPROC=32768

NoNewPrivileges=true
PrivateTmp=true
ProtectSystem=full
ProtectHome=true
ReadWritePaths=${APP_LOGS} ${APP_DATA} ${APP_ROOT}/backups

StandardOutput=journal
StandardError=journal
SyslogIdentifier=${BACKEND_UNIT}

[Install]
WantedBy=multi-user.target
UNITEOF
    }

    write_frontend_unit() {
        local fe_port="${1:-$FRONTEND_PORT}"
        if [[ "${DRY_RUN:-false}" == true ]]; then
            dim "[dry-run] 写入 /etc/systemd/system/${FRONTEND_UNIT}.service (PORT=${fe_port})"
            return 0
        fi
        cat >"/etc/systemd/system/${FRONTEND_UNIT}.service" <<UNITEOF
[Unit]
Description=Inspect Frontend (Next.js)
After=network-online.target ${BACKEND_UNIT}.service
Wants=network-online.target

[Service]
Type=simple
User=${APP_USER}
Group=${APP_USER}
WorkingDirectory=${APP_CURRENT}/frontend

Environment="NODE_ENV=production"
Environment="PORT=${fe_port}"
Environment="HOSTNAME=127.0.0.1"
Environment="NEXT_TELEMETRY_DISABLED=1"
Environment="HOME=${APP_ROOT}"

ExecStart=/usr/bin/node server.js

Restart=always
RestartSec=5s
LimitNOFILE=16384

NoNewPrivileges=true
PrivateTmp=true
ProtectSystem=full
ProtectHome=true

StandardOutput=journal
StandardError=journal
SyslogIdentifier=${FRONTEND_UNIT}

[Install]
WantedBy=multi-user.target
UNITEOF
    }

    apply_init_sql() {
        local db_pass="$1"
        if [[ "${DRY_RUN:-false}" == true ]]; then
            dim "[dry-run] 执行 ${APP_CURRENT}/database/database-init-complete.sql"
            return 0
        fi
        local log="${APP_LOGS}/db-init.log"
        PGPASSWORD="$db_pass" psql -h 127.0.0.1 -U "$DB_ROLE" -d "$DB_NAME" \
            -v ON_ERROR_STOP=0 -q -f "${APP_CURRENT}/database/database-init-complete.sql" >"$log" 2>&1 \
            || warn "初始化 SQL 返回非零，详见 $log"
        local errs
        errs="$(grep -ci '^ERROR' "$log" 2>/dev/null || true)"
        if [[ "${errs:-0}" -gt 0 ]]; then
            dim "  初始化 SQL 有 ${errs} 条 ERROR（详见 $log）"
        fi
    }

    extract_version_from_json() {
        grep -oE '"version"[[:space:]]*:[[:space:]]*"[^"]*"' <<<"$1" | head -1 \
            | sed -E 's/^"version"[[:space:]]*:[[:space:]]*"([^"]*)"$/\1/' || true
    }

    running_version() {
        local port="${1:-$BACKEND_PORT}"
        curl -fsS --max-time 3 "http://127.0.0.1:${port}/health" 2>/dev/null \
            | grep -oE '"version"[[:space:]]*:[[:space:]]*"[^"]*"' | head -1 \
            | sed -E 's/^"version"[[:space:]]*:[[:space:]]*"([^"]*)"$/\1/' || true
    }

    get_nginx_version() {
        command -v nginx >/dev/null 2>&1 || return 0
        local banner ver
        banner="$(nginx -v 2>&1 || true)"
        ver="${banner##*nginx/}"
        ver="${ver%% *}"
        if [[ "$ver" =~ ^[0-9]+(\.[0-9]+)*$ ]]; then
            printf '%s\n' "$ver"
        fi
    }

    verify_nginx_signing_key() {
        local keyring="$1"
        [[ -f "$keyring" ]] || return 1
        local gpg_info
        gpg_info="$(gpg --dry-run --quiet --no-keyring --import --import-options import-show "$keyring" 2>/dev/null || true)"
        grep -qE '8540A6F18833A80E9C1653A42FD21310B49F6B46|9E9BE90EACBCDE69FE9B204CBCDCD8A38D88A2B3|573BFD6B3D8FBC641079A6ABABF5BD827BD9BF62' <<<"$gpg_info"
    }

    setup_nginx_official_repo() {
        if [[ "${DRY_RUN:-false}" == true ]]; then
            dim "[dry-run] 导入 nginx.org 官方签名密钥、配置稳定版 APT 源与 Pinning"
            return 0
        fi

        if ! command -v gpg >/dev/null 2>&1 || ! command -v lsb_release >/dev/null 2>&1; then
            DEBIAN_FRONTEND=noninteractive apt-get ${APT_OPTS} install -y -q gnupg2 ca-certificates lsb-release >/dev/null 2>&1 \
                || return 1
        fi

        local tmp_key tmp_keyring
        tmp_key="$(mktemp)"
        tmp_keyring="$(mktemp)"
        if ! curl -fsSL ${CURL_RETRY_OPTS} "https://nginx.org/keys/nginx_signing.key" -o "$tmp_key"; then
            rm -f "$tmp_key" "$tmp_keyring" 2>/dev/null || true
            return 1
        fi
        if ! gpg --dearmor --yes -o "$tmp_keyring" "$tmp_key" >/dev/null 2>&1; then
            rm -f "$tmp_key" "$tmp_keyring" 2>/dev/null || true
            return 1
        fi
        rm -f "$tmp_key" 2>/dev/null || true

        if ! verify_nginx_signing_key "$tmp_keyring"; then
            rm -f "$tmp_keyring" 2>/dev/null || true
            warn "nginx.org 官方签名密钥指纹校验失败"
            return 1
        fi

        mkdir -p "$(dirname "$NGINX_APT_KEYRING")" "$(dirname "$NGINX_APT_LIST")" "$(dirname "$NGINX_APT_PREF")"
        mv -f "$tmp_keyring" "$NGINX_APT_KEYRING"
        chmod 644 "$NGINX_APT_KEYRING"

        local codename
        codename="$(. /etc/os-release 2>/dev/null && printf '%s' "${VERSION_CODENAME:-}")"
        [[ -n "$codename" ]] || codename="$(lsb_release -cs 2>/dev/null || echo noble)"

        printf 'deb [signed-by=%s] https://nginx.org/packages/ubuntu %s nginx\n' \
            "$NGINX_APT_KEYRING" "$codename" > "$NGINX_APT_LIST"
        cat > "$NGINX_APT_PREF" <<'PREFEOF'
Package: *
Pin: origin nginx.org
Pin: release o=nginx
Pin-Priority: 900
PREFEOF

        DEBIAN_FRONTEND=noninteractive apt-get ${APT_OPTS} update -q || return 1

        local cand_ver
        cand_ver="$(apt-cache policy nginx 2>/dev/null | awk '/Candidate:/ {print $2; exit}' || true)"
        cand_ver="${cand_ver%%-*}"
        cand_ver="${cand_ver#*:}"
        if [[ -z "$cand_ver" ]] || ! [[ "$cand_ver" =~ ^[0-9]+(\.[0-9]+)*$ ]] || ! dpkg --compare-versions "$cand_ver" ge "$NGINX_MIN_VERSION"; then
            if [[ "$codename" != "noble" ]]; then
                warn "nginx.org 仓库暂无 ${codename} >= ${NGINX_MIN_VERSION} 候选包，回退到 noble 仓库"
                printf 'deb [signed-by=%s] https://nginx.org/packages/ubuntu noble nginx\n' \
                    "$NGINX_APT_KEYRING" > "$NGINX_APT_LIST"
                DEBIAN_FRONTEND=noninteractive apt-get ${APT_OPTS} update -q || return 1
                cand_ver="$(apt-cache policy nginx 2>/dev/null | awk '/Candidate:/ {print $2; exit}' || true)"
                cand_ver="${cand_ver%%-*}"
                cand_ver="${cand_ver#*:}"
            fi
        fi

        [[ -n "$cand_ver" && "$cand_ver" =~ ^[0-9]+(\.[0-9]+)*$ ]] \
            && dpkg --compare-versions "$cand_ver" ge "$NGINX_MIN_VERSION"
    }

    migrate_legacy_nginx_site_if_needed() {
        local reload_after="${1:-}"
        local main_conf="${NGINX_MAIN_CONF:-/etc/nginx/nginx.conf}"
        local default_conf="${NGINX_DEFAULT_CONF:-/etc/nginx/conf.d/default.conf}"

        [[ -n "${NGINX_SITE_FILE:-}" ]] || return 0
        if [[ -e "$NGINX_SITE_FILE" || -L "$NGINX_SITE_FILE" ]]; then
            return 0
        fi
        if [[ -z "${NGINX_LEGACY_SITE_AVAILABLE:-}" || ! -f "$NGINX_LEGACY_SITE_AVAILABLE" || -L "$NGINX_LEGACY_SITE_AVAILABLE" ]]; then
            return 0
        fi
        [[ -f "$main_conf" ]] || return 0
        if grep -qE '^[[:space:]]*([^#]*[[:space:];{])?include[[:space:]]+[^#;]*sites-enabled' "$main_conf" 2>/dev/null; then
            return 0
        fi
        if ! grep -qE '^[[:space:]]*([^#]*[[:space:];{])?include[[:space:]]+[^#;]*conf\.d' "$main_conf" 2>/dev/null; then
            return 0
        fi
        if [[ "${DRY_RUN:-false}" == true ]]; then
            dim "[dry-run] 迁移旧 Nginx 站点配置: ${NGINX_LEGACY_SITE_AVAILABLE} -> ${NGINX_SITE_FILE}"
            return 0
        fi

        mkdir -p "$(dirname "$NGINX_SITE_FILE")"
        cp -a "$NGINX_LEGACY_SITE_AVAILABLE" "$NGINX_SITE_FILE"
        rm -f "$default_conf" "${NGINX_LEGACY_SITE_ENABLED:-/etc/nginx/sites-enabled/inspect}" 2>/dev/null || true

        if [[ "$reload_after" == "--reload" ]]; then
            if ! nginx -t >/dev/null 2>&1; then
                rm -f "$NGINX_SITE_FILE" 2>/dev/null || true
                die "迁移旧站点配置后 nginx -t 校验失败"
            fi
            systemctl enable nginx >/dev/null 2>&1 || true
            systemctl reload-or-restart nginx || die "迁移旧站点配置后重启 Nginx 失败"
        fi
        info "已迁移旧 Nginx 站点配置至 ${NGINX_SITE_FILE}"
    }

    install_or_upgrade_nginx_package() {
        local mode="${1:-install}"
        local cur_ver
        cur_ver="$(get_nginx_version)"
        if [[ -n "$cur_ver" ]] && dpkg --compare-versions "$cur_ver" ge "$NGINX_MIN_VERSION"; then
            dim "  Nginx ${cur_ver} 已满足安全版本要求（>= ${NGINX_MIN_VERSION}）"
            if [[ "$mode" == "upgrade" ]]; then
                migrate_legacy_nginx_site_if_needed --reload
            fi
            return 0
        fi

        if [[ "${DRY_RUN:-false}" == true ]]; then
            dim "[dry-run] 配置 nginx.org 官方稳定源并安装/升级 Nginx（目标 >= ${NGINX_MIN_VERSION}）"
            return 0
        fi

        if ! setup_nginx_official_repo; then
            if [[ "$mode" == "upgrade" ]]; then
                warn "无法连接 nginx.org 官方源升级 Nginx（当前 ${cur_ver:-未知} < ${NGINX_MIN_VERSION}），已保留现有 Nginx 运行不变，请检查网络后手动升级"
                return 0
            fi
            die "无法配置 nginx.org 官方稳定源或未找到 >= ${NGINX_MIN_VERSION} 的安全版本"
        fi

        if ! DEBIAN_FRONTEND=noninteractive apt-get ${APT_OPTS} install --download-only -y -q nginx; then
            if [[ "$mode" == "upgrade" ]]; then
                warn "预下载 nginx.org 官方包失败（当前 ${cur_ver:-未知} < ${NGINX_MIN_VERSION}），已保留现有 Nginx 运行不变，请检查网络后手动升级"
                return 0
            fi
            die "下载 nginx.org 官方 Nginx 安装包失败"
        fi

        local has_ubuntu_split=false
        if dpkg-query -W -f='${Status}\n' nginx-common nginx-core nginx-full nginx-light 2>/dev/null | grep -q 'install ok installed'; then
            has_ubuntu_split=true
        fi

        if [[ "$has_ubuntu_split" == true ]]; then
            local bak_dir
            bak_dir="$(mktemp -d)"
            TEMP_DIRS+=("$bak_dir")
            if [[ -d /etc/nginx/ssl ]]; then
                cp -a /etc/nginx/ssl "$bak_dir/ssl"
            fi
            local src_site=""
            if [[ -f "$NGINX_SITE_FILE" && ! -L "$NGINX_SITE_FILE" ]]; then
                src_site="$NGINX_SITE_FILE"
            elif [[ -n "${NGINX_LEGACY_SITE_AVAILABLE:-}" && -f "$NGINX_LEGACY_SITE_AVAILABLE" && ! -L "$NGINX_LEGACY_SITE_AVAILABLE" ]]; then
                src_site="$NGINX_LEGACY_SITE_AVAILABLE"
            fi
            if [[ -n "$src_site" ]]; then
                cp -a "$src_site" "$bak_dir/inspect.conf"
            fi

            systemctl stop nginx 2>/dev/null || true
            DEBIAN_FRONTEND=noninteractive apt-get ${APT_OPTS} purge -y -q nginx nginx-common nginx-core nginx-full nginx-light \
                || die "卸载旧版 Ubuntu Nginx 拆分包失败"
            DEBIAN_FRONTEND=noninteractive apt-get ${APT_OPTS} install -y -q nginx \
                || die "安装 nginx.org 官方 Nginx 失败"

            if [[ -d "$bak_dir/ssl" && ! -f /etc/nginx/ssl/inspect.crt ]]; then
                mkdir -p /etc/nginx/ssl
                cp -a "$bak_dir/ssl/." /etc/nginx/ssl/
                [[ -f /etc/nginx/ssl/inspect.key ]] && chmod 600 /etc/nginx/ssl/inspect.key
            fi

            if [[ "$mode" == "upgrade" && -f "$bak_dir/inspect.conf" ]]; then
                mkdir -p "$(dirname "$NGINX_SITE_FILE")"
                cp -f "$bak_dir/inspect.conf" "$NGINX_SITE_FILE"
            fi
            rm -f /etc/nginx/conf.d/default.conf /etc/nginx/sites-enabled/default "${NGINX_LEGACY_SITE_ENABLED:-/etc/nginx/sites-enabled/inspect}" 2>/dev/null || true
        else
            DEBIAN_FRONTEND=noninteractive apt-get ${APT_OPTS} install -y -q nginx \
                || die "安装/升级 nginx.org 官方 Nginx 失败"
            rm -f /etc/nginx/conf.d/default.conf 2>/dev/null || true
        fi

        local new_ver
        new_ver="$(get_nginx_version)"
        if [[ -z "$new_ver" ]] || ! dpkg --compare-versions "$new_ver" ge "$NGINX_MIN_VERSION"; then
            die "Nginx 安装/升级后版本异常（当前: ${new_ver:-未知}，要求 >= ${NGINX_MIN_VERSION}）"
        fi

        if [[ "$mode" == "upgrade" ]]; then
            migrate_legacy_nginx_site_if_needed
            nginx -t >/dev/null 2>&1 || die "迁移至 nginx.org 官方包后 nginx -t 校验失败"
            systemctl enable nginx >/dev/null 2>&1 || true
            systemctl reload-or-restart nginx || die "迁移至 nginx.org 官方包后重启 Nginx 失败"
        fi
        success "Nginx 已升级/安装至 ${new_ver}（nginx.org 官方稳定版）"
    }

    # ==========================================
    # 首次安装流程 (do_install)
    # ==========================================
    do_install() {
        local ver="$1" arch="$2"
        step_banner "首次安装 Inspect v${ver} (${arch})"

        [[ -n "$DOMAIN" ]] || die "首次安装必须指定 --domain <域名或IP>（使用 --help 查看用法）"

        if [[ -f /etc/os-release ]]; then
            # shellcheck disable=SC1091
            . /etc/os-release
            [[ "${ID:-}" == "ubuntu" ]] || warn "当前系统为 ${PRETTY_NAME:-未知}，脚本按 Ubuntu 设计，可能需要调整"
            info "操作系统    : ${PRETTY_NAME:-未知}"
        else
            die "无法识别操作系统（缺少 /etc/os-release）"
        fi

        local mem_gb cpu_cores disk_gb
        mem_gb=$(awk '/MemTotal/ {printf "%.1f", $2/1024/1024}' /proc/meminfo)
        cpu_cores=$(nproc)
        disk_gb=$(df -BG --output=avail / | tail -1 | tr -dc '0-9')

        info "目标版本    : ${ver} (${arch})"
        info "目标域名    : ${DOMAIN}"
        info "CPU / 内存  : ${cpu_cores} 核 / ${mem_gb} GB（根分区可用 ${disk_gb} GB）"

        local required_mem=8
        awk -v m="$mem_gb" -v r="$required_mem" 'BEGIN{exit !(m+0 < r)}' \
            && warn "内存 ${mem_gb} GB 低于推荐的 ${required_mem} GB"
        [[ "$cpu_cores" -lt 4 ]] && warn "CPU ${cpu_cores} 核低于推荐的 4 核"
        resolve_install_data_dir

        if [[ -n "$DATA_DIR" ]]; then
            if [[ -d "$DATA_DIR" ]]; then
                local data_disk_gb
                data_disk_gb=$(df -BG --output=avail "$DATA_DIR" | tail -1 | tr -dc '0-9')
                [[ -n "$data_disk_gb" && "$data_disk_gb" -lt 60 ]] \
                    && warn "数据盘 ${DATA_DIR} 可用 ${data_disk_gb} GB 偏小，建议至少 100 GB"
            fi
            [[ "$disk_gb" -lt 20 ]] && warn "根分区可用 ${disk_gb} GB 偏小，建议至少 20 GB"
        else
            [[ "$disk_gb" -lt 60 ]] && warn "根分区可用 ${disk_gb} GB 偏小，建议至少 100 GB"
        fi

        confirm "确认开始安装 Inspect ${ver}？" || die "用户取消"

        prepare_apt_env

        # --- 1. 系统基建与防火墙 ---
        step_banner "步骤 1/6  系统基建与防火墙"
        write_managed_block /etc/apt/apt.conf.d/99-inspect-retries "INSPECT" "$(cat <<'APTCONF'
Acquire::Retries "3";
Acquire::http::Timeout "30";
Acquire::https::Timeout "30";
APTCONF
)"
        run_sh "DEBIAN_FRONTEND=noninteractive apt-get ${APT_OPTS} update -q"
        run_sh "DEBIAN_FRONTEND=noninteractive apt-get ${APT_OPTS} install -y -q \
            curl wget gnupg lsb-release ca-certificates apt-transport-https \
            software-properties-common jq unzip tar coreutils \
            htop net-tools iputils-ping chrony cron openssl acl"

        run timedatectl set-timezone Asia/Shanghai
        run systemctl enable --now chrony
        run systemctl enable --now cron

        if ! id "$APP_USER" &>/dev/null; then
            run useradd -r -m -d "$APP_ROOT" -s /bin/bash "$APP_USER"
        fi
        setup_data_dir_mounts
        run mkdir -p "$APP_RELEASES" "$APP_BIN" "$APP_CONF" \
            "$APP_LOGS/backend" "$APP_LOGS/nginx" \
            "$APP_DATA/reports/monitoring" "$BACKUP_DIR"
        run chown -R "$APP_USER:$APP_USER" "$APP_ROOT" "$APP_LOGS" "$APP_DATA" "${APP_ROOT}/backups"
        run chmod 750 "$APP_CONF"

        write_managed_block /etc/sysctl.d/99-inspect.conf "INSPECT" "$(cat <<'SYSCTL'
vm.swappiness = 10
vm.dirty_background_ratio = 5
vm.dirty_ratio = 10
vm.overcommit_memory = 2
vm.overcommit_ratio = 90
net.core.somaxconn = 4096
net.core.netdev_max_backlog = 8192
net.ipv4.tcp_max_syn_backlog = 8192
net.ipv4.ip_local_port_range = 10000 65000
net.ipv4.tcp_tw_reuse = 1
net.ipv4.tcp_fin_timeout = 15
net.ipv4.tcp_keepalive_time = 600
net.core.rmem_max = 16777216
net.core.rmem_default = 1048576
net.ipv4.udp_mem = 262144 524288 1048576
fs.file-max = 2097152
SYSCTL
)"
        run sysctl --system >/dev/null 2>&1 || true

        write_managed_block /etc/security/limits.d/99-inspect.conf "INSPECT" "$(cat <<LIMITS
${APP_USER}  soft  nofile  65536
${APP_USER}  hard  nofile  65536
${APP_USER}  soft  nproc   32768
${APP_USER}  hard  nproc   32768
postgres soft  nofile  65536
postgres hard  nofile  65536
LIMITS
)"

        if [[ "$SKIP_FIREWALL" == true ]]; then
            dim "  已指定 --skip-firewall，跳过防火墙配置"
        else
            run_sh "DEBIAN_FRONTEND=noninteractive apt-get ${APT_OPTS} install -y -q ufw"
            run ufw --force default deny incoming
            run ufw --force default allow outgoing
            run ufw allow 22/tcp comment 'SSH'
            run ufw allow 80/tcp comment 'HTTP'
            run ufw allow 443/tcp comment 'HTTPS'
            run ufw allow 5514/tcp comment 'Syslog TCP'
            run ufw allow 5514/udp comment 'Syslog UDP'
            run ufw allow 162/udp comment 'SNMP Trap'
            run_sh "ufw --force enable"
        fi

        if [[ "$DRY_RUN" != true && ! -f "$CRED_FILE" ]]; then
            {
                echo "# 企业级网络设备巡检系统 - 生成的凭据"
                echo "# 生成时间: $(date '+%Y-%m-%d %H:%M:%S')"
                echo "# ⚠️ 妥善保管，此文件权限为 600"
                echo
            } >"$CRED_FILE"
            chmod 600 "$CRED_FILE"
            chown "$APP_USER:$APP_USER" "$CRED_FILE"
        fi
        success "系统基建完成"

        # --- 2. PostgreSQL 16 + TimescaleDB ---
        step_banner "步骤 2/6  PostgreSQL ${PG_VERSION} + TimescaleDB"
        mount_pg_disk

        run_sh "DEBIAN_FRONTEND=noninteractive apt-get ${APT_OPTS} install -y -q postgresql-common"
        run_sh "/usr/share/postgresql-common/pgdg/apt.postgresql.org.sh -y"

        local codename
        codename="$(. /etc/os-release 2>/dev/null && printf '%s' "${VERSION_CODENAME:-noble}")"
        run_sh "echo 'deb https://packagecloud.io/timescale/timescaledb/ubuntu/ ${codename} main' \
            > /etc/apt/sources.list.d/timescaledb.list"
        run_sh "wget --quiet ${WGET_RETRY_OPTS} -O - https://packagecloud.io/timescale/timescaledb/gpgkey \
            | gpg --dearmor --yes -o /etc/apt/trusted.gpg.d/timescale_timescaledb.gpg"
        run_sh "DEBIAN_FRONTEND=noninteractive apt-get ${APT_OPTS} update -q"

        if [[ "$DRY_RUN" != true ]]; then
            local policy
            policy="$(apt-cache policy "timescaledb-2-postgresql-${PG_VERSION}" 2>/dev/null || true)"
            if [[ "$policy" != *"Candidate: "[0-9]* ]]; then
                warn "TimescaleDB 仓库无 ${codename} 对应包，回退到 noble (24.04) 仓库"
                echo "deb https://packagecloud.io/timescale/timescaledb/ubuntu/ noble main" \
                    >/etc/apt/sources.list.d/timescaledb.list
                DEBIAN_FRONTEND=noninteractive apt-get ${APT_OPTS} update -q
                policy="$(apt-cache policy "timescaledb-2-postgresql-${PG_VERSION}" 2>/dev/null || true)"
                [[ "$policy" == *"Candidate: "[0-9]* ]] \
                    || die "TimescaleDB 包不可用（${codename} 与 noble 均无候选版本）"
            fi
        fi

        run_sh "DEBIAN_FRONTEND=noninteractive apt-get ${APT_OPTS} install -y -q \
            postgresql-${PG_VERSION} postgresql-client-${PG_VERSION} \
            timescaledb-2-postgresql-${PG_VERSION} timescaledb-tools"

        if [[ -n "$DATA_DIR" ]] && id postgres &>/dev/null; then
            run chown postgres:postgres /var/lib/postgresql
        fi

        run_sh "timescaledb-tune --pg-config=/usr/lib/postgresql/${PG_VERSION}/bin/pg_config --quiet --yes" \
            || warn "timescaledb-tune 执行失败，将使用手动调优参数"

        run mkdir -p "${PG_CONF_DIR}/conf.d"
        if [[ "$DRY_RUN" != true ]]; then
            grep -q "include_dir = 'conf.d'" "${PG_CONF_DIR}/postgresql.conf" \
                || echo "include_dir = 'conf.d'" >>"${PG_CONF_DIR}/postgresql.conf"
        fi

        local mem_mb shared_mb cache_mb maint_mb
        if [[ "$DRY_RUN" == true ]]; then
            mem_mb=16384
        else
            mem_mb=$(awk '/MemTotal/ {printf "%d", $2/1024}' /proc/meminfo)
        fi
        shared_mb=$((mem_mb / 4))
        cache_mb=$((mem_mb * 6 / 10))
        maint_mb=$((mem_mb / 16))
        [[ $maint_mb -gt 2048 ]] && maint_mb=2048

        write_managed_block "${PG_CONF_DIR}/conf.d/99-inspect.conf" "INSPECT" "$(cat <<PGCONF
shared_preload_libraries = 'timescaledb,pg_stat_statements'
pg_stat_statements.max = 10000
pg_stat_statements.track = all
listen_addresses = 'localhost'
max_connections = 150
shared_buffers = ${shared_mb}MB
effective_cache_size = ${cache_mb}MB
work_mem = 16MB
maintenance_work_mem = ${maint_mb}MB
wal_level = replica
max_wal_size = 4GB
min_wal_size = 1GB
checkpoint_completion_target = 0.9
random_page_cost = 1.1
effective_io_concurrency = 200
timescaledb.max_background_workers = 8
timescaledb.telemetry_level = 'off'
max_worker_processes = 19
max_parallel_workers = 8
max_parallel_workers_per_gather = 4
logging_collector = on
log_directory = 'log'
log_filename = 'postgresql-%Y-%m-%d.log'
log_rotation_age = 1d
log_min_duration_statement = 1000
log_min_messages = warning
PGCONF
)"
        run systemctl enable postgresql
        run systemctl restart postgresql

        local db_pass
        if [[ "$DRY_RUN" == true ]]; then
            db_pass="<generated>"
        else
            sleep 3
            pg_isready -q || die "PostgreSQL 启动失败，请检查 journalctl -u postgresql"
            if grep -q '^POSTGRES_PASSWORD=' "$CRED_FILE" 2>/dev/null; then
                db_pass="$(grep '^POSTGRES_PASSWORD=' "$CRED_FILE" | tail -1 | cut -d= -f2-)"
            else
                db_pass="$(gen_secret 32)"
                record_credential "POSTGRES_PASSWORD=${db_pass}"
            fi

            sudo -u postgres psql -v ON_ERROR_STOP=0 <<SQL >/dev/null 2>&1 || true
DO \$\$ BEGIN
  IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname='${DB_ROLE}') THEN
    CREATE ROLE ${DB_ROLE} LOGIN PASSWORD '${db_pass}';
  ELSE
    ALTER ROLE ${DB_ROLE} WITH PASSWORD '${db_pass}';
  END IF;
END \$\$;
SQL
            if ! sudo -u postgres psql -lqt | cut -d\| -f1 | grep -qw "$DB_NAME"; then
                sudo -u postgres createdb -O "$DB_ROLE" -E UTF8 \
                    --lc-collate=C --lc-ctype=C -T template0 "$DB_NAME"
            fi
            sudo -u postgres psql -d "$DB_NAME" -v ON_ERROR_STOP=1 <<SQL >/dev/null
CREATE EXTENSION IF NOT EXISTS "uuid-ossp";
CREATE EXTENSION IF NOT EXISTS "pg_stat_statements";
CREATE EXTENSION IF NOT EXISTS "timescaledb";
GRANT ALL ON SCHEMA public TO ${DB_ROLE};
SQL
        fi
        success "PostgreSQL + TimescaleDB 就绪"

        # --- 3. Redis 7 ---
        step_banner "步骤 3/6  Redis 7"
        run_sh "DEBIAN_FRONTEND=noninteractive apt-get ${APT_OPTS} install -y -q redis-server"

        local redis_pass
        if [[ "$DRY_RUN" == true ]]; then
            redis_pass="<generated>"
        elif grep -q '^REDIS_PASSWORD=' "$CRED_FILE" 2>/dev/null; then
            redis_pass="$(grep '^REDIS_PASSWORD=' "$CRED_FILE" | tail -1 | cut -d= -f2-)"
        else
            redis_pass="$(gen_secret 32)"
            record_credential "REDIS_PASSWORD=${redis_pass}"
        fi

        write_managed_block /etc/redis/redis.conf "INSPECT" "$(cat <<REDISCONF
bind 127.0.0.1 -::1
port 6379
requirepass ${redis_pass}
maxmemory 512mb
maxmemory-policy allkeys-lru
appendonly yes
appendfsync everysec
supervised systemd
REDISCONF
)"
        run chown redis:redis /etc/redis/redis.conf
        run chmod 640 /etc/redis/redis.conf
        run systemctl enable redis-server
        run systemctl restart redis-server
        if [[ "$DRY_RUN" != true ]]; then
            sleep 2
            redis-cli -a "$redis_pass" --no-auth-warning ping 2>/dev/null | grep -q PONG \
                || die "Redis 启动失败，请检查 journalctl -u redis-server"
        fi
        success "Redis 7 就绪"

        # --- 4. Node.js 20 Runtime + Release 拉取与服务启动 ---
        step_banner "步骤 4/6  Node.js ${NODE_MAJOR} Runtime 与应用发布包"
        if command -v node &>/dev/null && node -v | grep -q "^v${NODE_MAJOR}\."; then
            dim "  Node ${NODE_MAJOR} 已安装，跳过"
        else
            run_sh "curl -fsSL ${CURL_RETRY_OPTS} https://deb.nodesource.com/setup_${NODE_MAJOR}.x | bash -"
            run_sh "DEBIAN_FRONTEND=noninteractive apt-get ${APT_OPTS} install -y -q nodejs"
        fi

        download_and_verify_release "$ver" "$arch"
        switch_current_symlink "${APP_RELEASES}/${ver}"

        local secret_key jwt_key
        if [[ "$DRY_RUN" == true ]]; then
            secret_key="<secret>"; jwt_key="<jwt>"
        else
            if grep -q '^SECRET_KEY=' "$CRED_FILE" 2>/dev/null; then
                secret_key="$(grep '^SECRET_KEY=' "$CRED_FILE" | tail -1 | cut -d= -f2-)"
                jwt_key="$(grep '^JWT_SECRET_KEY=' "$CRED_FILE" | tail -1 | cut -d= -f2-)"
            else
                secret_key="$(openssl rand -base64 64 | tr -d '\n')"
                jwt_key="$(openssl rand -base64 64 | tr -d '\n')"
                record_credential "SECRET_KEY=${secret_key}"
                record_credential "JWT_SECRET_KEY=${jwt_key}"
            fi

            cat >"$ENV_FILE" <<ENVEOF
# 由 scripts/inspect-installer.sh 生成于 $(date '+%Y-%m-%d %H:%M:%S')
SERVER_HOST=127.0.0.1
SERVER_PORT=${BACKEND_PORT}
ENVIRONMENT=production
DEBUG=false

LOG_LEVEL=info
LOG_FORMAT=json
LOG_FILE=${APP_LOGS}/backend/app.log

DATABASE_URL=postgresql://${DB_ROLE}:${db_pass}@127.0.0.1:5432/${DB_NAME}
DATABASE_POOL_SIZE=20
DATABASE_MAX_OVERFLOW=40
DATABASE_POOL_RECYCLE=3600
DB_AUTO_MIGRATE=true
TIMESCALE_ENABLED=true

REDIS_URL=redis://:${redis_pass}@127.0.0.1:6379/0
MONITORING_CACHE_ENABLED=true
MONITORING_CACHE_TTL=30s

SECRET_KEY=${secret_key}
JWT_SECRET_KEY=${jwt_key}
JWT_ALGORITHM=HS256
ACCESS_TOKEN_EXPIRE_MINUTES=30
REFRESH_TOKEN_EXPIRE_DAYS=7

CORS_ORIGINS=["https://${DOMAIN}"]
ALLOWED_HOSTS=${DOMAIN}

REPORT_OUTPUT_DIR=data/reports/monitoring
REPORTS_OUTPUT_DIR=data/reports

SNMP_TRAP_ENABLED=true
SNMP_TRAP_HOST=0.0.0.0
SNMP_TRAP_PORT=162

ENABLE_METRICS=false
HEALTH_CHECK_ENABLED=true
HEALTH_CHECK_INTERVAL=30
ENVEOF
            chmod 600 "$ENV_FILE"
            chown "$APP_USER:$APP_USER" "$ENV_FILE"
        fi

        write_backend_unit
        write_frontend_unit "$FRONTEND_PORT"
        run systemctl daemon-reload

        info "→ 初始化数据库结构（首轮）"
        apply_init_sql "$db_pass"

        run systemctl enable "$BACKEND_UNIT"
        run systemctl restart "$BACKEND_UNIT"
        if [[ "$DRY_RUN" != true ]]; then
            info "  等待后端就绪（首次迁移较慢，最多 60s）"
            local ok=false
            for _ in $(seq 1 30); do
                if curl -fsS --max-time 3 "http://127.0.0.1:${BACKEND_PORT}/health" >/dev/null 2>&1; then
                    ok=true; break
                fi
                sleep 2
            done
            [[ "$ok" == true ]] || die "后端健康检查失败，请查看 journalctl -u ${BACKEND_UNIT} -n 100"
        fi

        info "→ 初始化数据库结构（二轮，补齐外键依赖表）"
        apply_init_sql "$db_pass"

        info "→ 初始化管理员账户"
        local admin_pass
        if grep -q '^ADMIN_PASSWORD=' "$CRED_FILE" 2>/dev/null; then
            admin_pass="$(grep '^ADMIN_PASSWORD=' "$CRED_FILE" | tail -1 | cut -d= -f2-)"
        elif [[ "$DRY_RUN" == true ]]; then
            admin_pass="<generated>"
        else
            admin_pass="$(gen_secret 16)"
            record_credential "ADMIN_PASSWORD=${admin_pass}"
        fi
        if [[ "$DRY_RUN" != true && -x "${APP_CURRENT}/bin/inspect-seed" ]]; then
            run_sh "sudo -u ${APP_USER} env HOME=${APP_ROOT} ENV_FILE=${ENV_FILE} \
                INSPECT_SEED_PASSWORD='${admin_pass}' ${APP_CURRENT}/bin/inspect-seed --skip-migrate" \
                || die "admin 初始化失败"
        fi

        run systemctl enable "$FRONTEND_UNIT"
        run systemctl restart "$FRONTEND_UNIT"
        if [[ "$DRY_RUN" != true ]]; then
            local fe_ok=false
            for _ in $(seq 1 20); do
                if curl -fsS --max-time 3 -o /dev/null "http://127.0.0.1:${FRONTEND_PORT}"; then
                    fe_ok=true; break
                fi
                sleep 2
            done
            [[ "$fe_ok" == true ]] || warn "前端未在 40 秒内就绪，请查看 journalctl -u ${FRONTEND_UNIT}"
        fi
        success "前后端服务已启动"

        # --- 5. Nginx 反向代理 + SAN 证书 ---
        step_banner "步骤 5/6  Nginx 反向代理"
        install_or_upgrade_nginx_package install
        run mkdir -p /etc/nginx/ssl
        local ssl_cert=/etc/nginx/ssl/inspect.crt
        local ssl_key=/etc/nginx/ssl/inspect.key
        local cert_san
        cert_san="$(build_cert_san "$DOMAIN")"

        if [[ "$DRY_RUN" == true ]]; then
            dim "[dry-run] 签发自签证书 subjectAltName=${cert_san}"
        elif cert_san_covers "$ssl_cert" "$DOMAIN"; then
            dim "  已有证书的 SAN 已覆盖 ${DOMAIN}，保留不动"
        else
            local cert_stamp cert_err
            if [[ -f "$ssl_cert" ]]; then
                cert_stamp="$(date +%Y%m%d%H%M%S)"
                mv "$ssl_cert" "${ssl_cert}.bak.${cert_stamp}"
                [[ -f "$ssl_key" ]] && mv "$ssl_key" "${ssl_key}.bak.${cert_stamp}"
            fi
            if ! cert_err="$(openssl req -x509 -nodes -days 3650 -newkey rsa:2048 \
                    -keyout "$ssl_key" -out "$ssl_cert" \
                    -subj "/CN=${DOMAIN}" -addext "subjectAltName=${cert_san}" 2>&1)"; then
                die "自签证书生成失败: ${cert_err}"
            fi
            chmod 600 "$ssl_key"
        fi

        local http2_listen="" http2_directive="" nginx_banner nginx_ver
        nginx_banner="$(nginx -v 2>&1 || true)"
        nginx_ver="${nginx_banner##*nginx/}"
        nginx_ver="${nginx_ver%% *}"
        [[ "$nginx_ver" =~ ^[0-9]+(\.[0-9]+)*$ ]] || nginx_ver=""
        if [[ -n "$nginx_ver" ]] && dpkg --compare-versions "$nginx_ver" ge 1.25.1; then
            http2_directive="    http2 on;"
        else
            http2_listen=" http2"
        fi

        if [[ "$DRY_RUN" != true ]]; then
            mkdir -p /etc/nginx/conf.d
            cat >"$NGINX_SITE_FILE" <<NGINXEOF
upstream inspect_backend  { server 127.0.0.1:${BACKEND_PORT}; keepalive 32; }
upstream inspect_frontend { server 127.0.0.1:${FRONTEND_PORT}; keepalive 32; }

server {
    listen 80;
    server_name ${DOMAIN};
    server_tokens off;
    add_header X-Permitted-Cross-Domain-Policies "none" always;
    add_header X-Download-Options "noopen" always;
    add_header Content-Security-Policy "default-src 'none'; frame-ancestors 'none'" always;
    return 301 https://\$host\$request_uri;
}

server {
    listen 443 ssl${http2_listen};
${http2_directive}
    server_name ${DOMAIN};
    server_tokens off;

    ssl_certificate     /etc/nginx/ssl/inspect.crt;
    ssl_certificate_key /etc/nginx/ssl/inspect.key;
    ssl_protocols       TLSv1.2 TLSv1.3;
    ssl_ciphers         HIGH:!aNULL:!MD5;
    ssl_session_cache   shared:SSL:10m;

    proxy_hide_header X-Powered-By;
    proxy_hide_header X-Frame-Options;
    add_header X-Frame-Options SAMEORIGIN always;
    proxy_hide_header X-Content-Type-Options;
    add_header X-Content-Type-Options nosniff always;
    add_header Strict-Transport-Security "max-age=31536000" always;
    proxy_hide_header X-Permitted-Cross-Domain-Policies;
    add_header X-Permitted-Cross-Domain-Policies "none" always;
    proxy_hide_header X-Download-Options;
    add_header X-Download-Options "noopen" always;
    proxy_hide_header Content-Security-Policy;
    add_header Content-Security-Policy "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; font-src 'self' data:; connect-src 'self' wss:; frame-src 'self' blob:; child-src 'self' blob:; worker-src 'self' blob:; manifest-src 'self'; media-src 'self'; object-src 'none'; base-uri 'self'; form-action 'self'; frame-ancestors 'self'" always;

    client_max_body_size 64M;

    access_log ${APP_LOGS}/nginx/access.log;
    error_log  ${APP_LOGS}/nginx/error.log;

    location /api/ {
        proxy_pass http://inspect_backend;
        proxy_http_version 1.1;
        proxy_set_header Host              \$host;
        proxy_set_header X-Real-IP         \$remote_addr;
        proxy_set_header X-Forwarded-For   \$proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto \$scheme;
        proxy_connect_timeout 60s;
        proxy_send_timeout    300s;
        proxy_read_timeout    300s;
    }

    location /health {
        proxy_pass http://inspect_backend/health;
    }

    location /api/v1/ws/ {
        proxy_pass http://inspect_backend;
        proxy_http_version 1.1;
        proxy_set_header Upgrade    \$http_upgrade;
        proxy_set_header Connection "upgrade";
        proxy_set_header Host       \$host;
        proxy_read_timeout 3600s;
        proxy_send_timeout 3600s;
    }

    location / {
        proxy_pass http://inspect_frontend;
        proxy_http_version 1.1;
        proxy_set_header Host              \$host;
        proxy_set_header X-Real-IP         \$remote_addr;
        proxy_set_header X-Forwarded-For   \$proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto \$scheme;
        proxy_set_header Upgrade           \$http_upgrade;
        proxy_set_header Connection        "upgrade";
    }
}
NGINXEOF
            rm -f /etc/nginx/conf.d/default.conf /etc/nginx/sites-enabled/default "$NGINX_LEGACY_SITE_ENABLED"
            chown -R "$APP_USER:adm" "${APP_LOGS}/nginx" 2>/dev/null || true
        fi
        run nginx -t
        run systemctl enable nginx
        run systemctl reload-or-restart nginx
        success "Nginx 已配置"

        # --- 6. 运维配置与部署验收 ---
        step_banner "步骤 6/6  运维配置与安装验收"
        write_managed_block /etc/logrotate.d/inspect "INSPECT" "$(cat <<LOGROTATE
${APP_LOGS}/**/*.log {
    daily
    rotate 30
    dateext
    dateformat -%Y%m%d_%H%M%S
    compress
    delaycompress
    missingok
    notifempty
    copytruncate
    su ${APP_USER} ${APP_USER}
}
LOGROTATE
)"
        if [[ "$DRY_RUN" != true ]]; then
            cat >"${APP_BIN}/backup-db.sh" <<BACKUPEOF
#!/usr/bin/env bash
set -euo pipefail
BACKUP_DIR=${BACKUP_DIR}
RETENTION_DAYS=7
STAMP=\$(date +%Y%m%d_%H%M%S)

mkdir -p "\$BACKUP_DIR"
export PGPASSWORD='${db_pass}'
pg_dump -h 127.0.0.1 -U ${DB_ROLE} -d ${DB_NAME} -Fc \\
  -f "\${BACKUP_DIR}/inspect_\${STAMP}.dump"
find "\$BACKUP_DIR" -name 'inspect_*.dump' -mtime +\${RETENTION_DAYS} -delete
echo "[\$(date '+%F %T')] backup completed: inspect_\${STAMP}.dump"
BACKUPEOF
            chmod 700 "${APP_BIN}/backup-db.sh"
            chown "$APP_USER:$APP_USER" "${APP_BIN}/backup-db.sh"

            local cron_line="30 2 * * * ${APP_BIN}/backup-db.sh >> ${APP_LOGS}/backup.log 2>&1"
            ( sudo -u "$APP_USER" crontab -l 2>/dev/null | grep -vF 'backup-db.sh' || true
              echo "$cron_line" ) | sudo -u "$APP_USER" crontab -
        fi

        if [[ "$DRY_RUN" == true ]]; then
            dim "[dry-run] 跳过服务验收"
            return 0
        fi

        local failed=0
        verify_check() {
            local desc="$1"; shift
            if "$@" >/dev/null 2>&1; then
                success "$desc"
            else
                error "$desc"
                failed=$((failed + 1))
            fi
        }

        verify_check "PostgreSQL 运行中"  systemctl is-active --quiet postgresql
        verify_check "Redis 运行中"       systemctl is-active --quiet redis-server
        verify_check "后端运行中"         systemctl is-active --quiet "$BACKEND_UNIT"
        verify_check "前端运行中"         systemctl is-active --quiet "$FRONTEND_UNIT"
        verify_check "Nginx 运行中"       systemctl is-active --quiet nginx
        verify_check "后端 /health"       curl -fsS --max-time 5 "http://127.0.0.1:${BACKEND_PORT}/health"
        verify_check "前端首页"           curl -fsS --max-time 5 -o /dev/null "http://127.0.0.1:${FRONTEND_PORT}"
        verify_check "HTTPS 入口"         curl -fskS --max-time 5 -o /dev/null "https://127.0.0.1/"
        verify_check "admin 账户已初始化" \
            bash -c "sudo -u postgres psql -d ${DB_NAME} -tAc \"SELECT 1 FROM users WHERE username='admin' AND is_active\" | grep -q 1"

        local ext_count ht_count job_count
        ext_count=$(sudo -u postgres psql -d "$DB_NAME" -tAc \
            "SELECT count(*) FROM pg_extension WHERE extname IN ('timescaledb','pg_stat_statements','uuid-ossp');" 2>/dev/null || echo 0)
        ht_count=$(sudo -u postgres psql -d "$DB_NAME" -tAc \
            "SELECT count(*) FROM timescaledb_information.hypertables;" 2>/dev/null || echo 0)
        job_count=$(sudo -u postgres psql -d "$DB_NAME" -tAc \
            "SELECT count(*) FROM timescaledb_information.jobs WHERE proc_name IN ('policy_compression','policy_retention');" 2>/dev/null || echo 0)

        [[ "$ext_count" == "3" ]] && success "数据库扩展齐全 (3/3)" \
            || { error "扩展不全 (${ext_count}/3)"; failed=$((failed + 1)); }
        [[ "$ht_count" -ge 5 ]] && success "hypertable ${ht_count} 张" \
            || { error "hypertable 仅 ${ht_count} 张"; failed=$((failed + 1)); }
        [[ "$job_count" -ge 10 ]] && success "TimescaleDB 策略 ${job_count} 条" \
            || { error "TimescaleDB 策略仅 ${job_count} 条"; failed=$((failed + 1)); }

        [[ $failed -eq 0 ]] || die "验收未通过: ${failed} 项失败"

        step_banner "安装完成（版本 ${ver}，用时 $(fmt_dur $(( SECONDS - START_TS )))）"
        echo "访问地址 : https://${DOMAIN}"
        echo "默认账号 : admin（初始密码见 ${CRED_FILE} 的 ADMIN_PASSWORD，权限 600）"
        echo "当前版本 : ${APP_CURRENT} -> $(readlink -f "$APP_CURRENT" 2>/dev/null || true)"
        if [[ -n "$DATA_DIR" ]]; then
            echo "数据目录 : ${DATA_DIR}（数据库/备份/报告/日志）"
        fi
    }

    # ==========================================
    # 原地秒级升级流程 (do_upgrade)
    # ==========================================
    rollback_upgrade() {
        local reason="$1"
        error "升级失败（${reason}），正在执行原子回滚……"

        if command -v journalctl >/dev/null 2>&1; then
            journalctl -u "$BACKEND_UNIT" -n 30 --no-pager >&2 2>/dev/null || true
        fi

        if [[ -n "${PREV_TARGET:-}" ]]; then
            ln -sfn "$PREV_TARGET" "$APP_CURRENT" \
                || warn "恢复软链 ${APP_CURRENT} -> ${PREV_TARGET} 失败"
            warn "已将 ${APP_CURRENT} 切回 ${PREV_TARGET}"
        elif [[ "${PREV_HAD_CURRENT:-false}" == false && -L "$APP_CURRENT" ]]; then
            rm -f "$APP_CURRENT" \
                || warn "清理新建软链 ${APP_CURRENT} 失败"
            warn "已清理首次迁移新建的软链 ${APP_CURRENT}"
        fi

        if [[ "${UNITS_MODIFIED:-false}" == true ]]; then
            [[ -n "${BACKEND_UNIT_BAK:-}" && -f "${BACKEND_UNIT_BAK}" ]] \
                && cp -f "$BACKEND_UNIT_BAK" "/etc/systemd/system/${BACKEND_UNIT}.service" || true
            [[ -n "${FRONTEND_UNIT_BAK:-}" && -f "${FRONTEND_UNIT_BAK}" ]] \
                && cp -f "$FRONTEND_UNIT_BAK" "/etc/systemd/system/${FRONTEND_UNIT}.service" || true
            systemctl daemon-reload 2>/dev/null || true
            warn "已还原 systemd 单元配置"
        fi

        if [[ "${NGINX_MODIFIED:-false}" == true && -n "${NGINX_SITE_BAK:-}" && -f "${NGINX_SITE_BAK}" ]]; then
            cp -f "$NGINX_SITE_BAK" "$NGINX_SITE_FILE" 2>/dev/null || true
            if nginx -t >/dev/null 2>&1; then
                systemctl reload-or-restart nginx 2>/dev/null || true
            fi
            warn "已还原 Nginx 站点配置"
        fi

        systemctl restart "$BACKEND_UNIT" 2>/dev/null || warn "回滚后重启 ${BACKEND_UNIT} 失败"
        systemctl restart "$FRONTEND_UNIT" 2>/dev/null || warn "回滚后重启 ${FRONTEND_UNIT} 失败"
        die "升级失败并已回滚：${reason}"
    }

    backup_before_upgrade() {
        if [[ "$SKIP_BACKUP" == true ]]; then
            warn "已指定 --skip-backup，跳过升级前数据库备份"
            return 0
        fi
        local db_pass=""
        if [[ -f "$CRED_FILE" ]]; then
            db_pass="$(grep '^POSTGRES_PASSWORD=' "$CRED_FILE" | tail -1 | cut -d= -f2- || true)"
        fi
        if [[ -z "$db_pass" && -f "$ENV_FILE" ]]; then
            db_pass="$(grep '^DATABASE_URL=' "$ENV_FILE" | tail -1 | sed -E 's#^DATABASE_URL=postgresql://[^:]+:([^@]+)@.*#\1#' || true)"
        fi
        [[ -n "$db_pass" ]] || die "未找到数据库密码，无法执行升级前备份（可用 --skip-backup 跳过）"

        local stamp
        stamp="$(date +%Y%m%d_%H%M%S)"
        BACKUP_FILE="${BACKUP_DIR}/inspect-pre-upgrade-${stamp}.dump"

        if [[ "$DRY_RUN" == true ]]; then
            dim "[dry-run] pg_dump -h 127.0.0.1 -U ${DB_ROLE} -d ${DB_NAME} -Fc > ${BACKUP_FILE}"
            return 0
        fi

        sudo -u "$APP_USER" mkdir -p "$BACKUP_DIR"
        info "→ 正在执行升级前数据库备份（数据量较大时耗时较长，可传 --skip-backup 跳过）..."
        heartbeat_start "升级前数据库备份 (pg_dump)"
        if ! (
            export PGPASSWORD="$db_pass"
            with_timeout "$CMD_TIMEOUT" "pg_dump" bash -o pipefail -c \
                'pg_dump -h 127.0.0.1 -U "$1" -d "$2" -Fc | sudo -u "$3" bash -c "umask 077; set -o noclobber; cat > \"\$1\"" _ "$4"' \
                _ "$DB_ROLE" "$DB_NAME" "$APP_USER" "$BACKUP_FILE"
        ); then
            heartbeat_stop
            sudo -u "$APP_USER" rm -f "$BACKUP_FILE" 2>/dev/null || true
            die "数据库备份失败，中止升级"
        fi
        heartbeat_stop
        sudo -u "$APP_USER" test -s "$BACKUP_FILE" \
            || { sudo -u "$APP_USER" rm -f "$BACKUP_FILE" 2>/dev/null || true; die "备份文件为空: ${BACKUP_FILE}"; }
        sudo -u "$APP_USER" chmod 600 "$BACKUP_FILE"

        if command -v pg_restore >/dev/null 2>&1; then
            if ! sudo -u "$APP_USER" pg_restore --list "$BACKUP_FILE" >/dev/null 2>&1; then
                sudo -u "$APP_USER" rm -f "$BACKUP_FILE" 2>/dev/null || true
                die "数据库备份校验失败（pg_restore --list 异常）"
            fi
        fi
        success "升级前数据库备份已校验: ${BACKUP_FILE}"
    }

    ensure_upgrade_units_compatible() {
        local be_unit="/etc/systemd/system/${BACKEND_UNIT}.service"
        local fe_unit="/etc/systemd/system/${FRONTEND_UNIT}.service"
        local fe_port="$FRONTEND_PORT"
        local changed=false

        if [[ -f "$fe_unit" ]]; then
            local old_port
            old_port="$(grep -oE 'PORT=[0-9]+' "$fe_unit" | head -1 | cut -d= -f2 || true)"
            if is_valid_port "${old_port:-}"; then
                fe_port="$old_port"
            fi
        fi

        if [[ ! -f "$be_unit" ]] \
            || ! grep -q "ExecStart=${APP_CURRENT}/bin/inspect-api" "$be_unit" \
            || ! grep -q "CAP_NET_RAW" "$be_unit"; then
            if [[ "$DRY_RUN" != true ]]; then
                if [[ -f "$be_unit" ]]; then
                    BACKEND_UNIT_BAK="$(mktemp)"
                    cp -f "$be_unit" "$BACKEND_UNIT_BAK"
                fi
                write_backend_unit
                changed=true
            else
                dim "[dry-run] 更新 ${be_unit} 指向 ${APP_CURRENT}/bin/inspect-api"
            fi
        fi

        if [[ ! -f "$fe_unit" ]] \
            || ! grep -q "WorkingDirectory=${APP_CURRENT}/frontend" "$fe_unit" \
            || ! grep -q "ExecStart=/usr/bin/node server.js" "$fe_unit"; then
            if [[ "$DRY_RUN" != true ]]; then
                if [[ -f "$fe_unit" ]]; then
                    FRONTEND_UNIT_BAK="$(mktemp)"
                    cp -f "$fe_unit" "$FRONTEND_UNIT_BAK"
                fi
                write_frontend_unit "$fe_port"
                changed=true
            else
                dim "[dry-run] 更新 ${fe_unit} 指向 ${APP_CURRENT}/frontend (node server.js, PORT=${fe_port})"
            fi
        fi

        if [[ "$changed" == true && "$DRY_RUN" != true ]]; then
            UNITS_MODIFIED=true
            systemctl daemon-reload
        fi
    }

    ensure_upgrade_nginx_security_headers() {
        local site_file="${1:-}"
        if [[ -z "$site_file" ]]; then
            if [[ -f "$NGINX_SITE_FILE" && ! -L "$NGINX_SITE_FILE" ]]; then
                site_file="$NGINX_SITE_FILE"
            elif [[ -n "${NGINX_LEGACY_SITE_AVAILABLE:-}" && -f "$NGINX_LEGACY_SITE_AVAILABLE" && ! -L "$NGINX_LEGACY_SITE_AVAILABLE" ]]; then
                site_file="$NGINX_LEGACY_SITE_AVAILABLE"
            else
                site_file="$NGINX_SITE_FILE"
            fi
        fi
        [[ -f "$site_file" && ! -L "$site_file" ]] || return 0
        NGINX_SITE_FILE="$site_file"

        local http_csp="default-src 'none'; frame-ancestors 'none'"
        local https_csp="default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; font-src 'self' data:; connect-src 'self' wss:; frame-src 'self' blob:; child-src 'self' blob:; worker-src 'self' blob:; manifest-src 'self'; media-src 'self'; object-src 'none'; base-uri 'self'; form-action 'self'; frame-ancestors 'self'"

        local block_80 block_443
        block_80="$(awk '
            /^[[:space:]]*server[[:space:]]*\{/ { in_srv = 1; depth = 0; buf = "" }
            in_srv {
                buf = buf $0 "\n"
                tmp = $0; n_open = gsub(/\{/, "{", tmp)
                tmp = $0; n_close = gsub(/\}/, "}", tmp)
                depth += n_open - n_close
                if (depth <= 0) {
                    if (buf ~ /listen[[:space:]]+80([[:space:];]|$)/) {
                        printf "%s", buf
                        exit
                    }
                    in_srv = 0; buf = ""
                }
            }
        ' "$site_file")"

        block_443="$(awk '
            /^[[:space:]]*server[[:space:]]*\{/ { in_srv = 1; depth = 0; buf = "" }
            in_srv {
                buf = buf $0 "\n"
                tmp = $0; n_open = gsub(/\{/, "{", tmp)
                tmp = $0; n_close = gsub(/\}/, "}", tmp)
                depth += n_open - n_close
                if (depth <= 0) {
                    if (buf ~ /listen[[:space:]]+443[[:space:]]+ssl([[:space:];]|$)/) {
                        printf "%s", buf
                        exit
                    }
                    in_srv = 0; buf = ""
                }
            }
        ' "$site_file")"

        local need_80_tokens=0 has_80_tokens_line=0 need_80_xperm=0 need_80_xdown=0 need_80_csp=0
        if [[ -n "$block_80" ]]; then
            grep -qE '^[[:space:]]*server_tokens[[:space:]]+off([[:space:];]|$)' <<<"$block_80" || need_80_tokens=1
            grep -qE '^[[:space:]]*server_tokens([[:space:]]|$)' <<<"$block_80" && has_80_tokens_line=1
            grep -qE '^[[:space:]]*add_header[[:space:]]+X-Permitted-Cross-Domain-Policies([[:space:]]|$)' <<<"$block_80" || need_80_xperm=1
            grep -qE '^[[:space:]]*add_header[[:space:]]+X-Download-Options([[:space:]]|$)' <<<"$block_80" || need_80_xdown=1
            grep -qE '^[[:space:]]*add_header[[:space:]]+Content-Security-Policy([[:space:]]|$)' <<<"$block_80" || need_80_csp=1
        fi

        local need_443_tokens=0 has_443_tokens_line=0 need_443_hide_xpb=0
        local need_http2_upgrade=0 has_443_http2_on=0
        local need_443_hide_xfo=0 need_443_add_xfo=0
        local need_443_hide_xcto=0 need_443_add_xcto=0
        local need_443_add_hsts=0
        local need_443_hide_xperm=0 need_443_add_xperm=0
        local need_443_hide_xdown=0 need_443_add_xdown=0
        local need_443_hide_csp=0 need_443_add_csp=0
        if [[ -n "$block_443" ]]; then
            grep -qE '^[[:space:]]*server_tokens[[:space:]]+off([[:space:];]|$)' <<<"$block_443" || need_443_tokens=1
            grep -qE '^[[:space:]]*server_tokens([[:space:]]|$)' <<<"$block_443" && has_443_tokens_line=1
            grep -qE '^[[:space:]]*http2[[:space:]]+on([[:space:];]|$)' <<<"$block_443" && has_443_http2_on=1
            if grep -qE '^[[:space:]]*listen[[:space:]]+443[[:space:]]+ssl[[:space:]]+http2([[:space:];]|$)' <<<"$block_443"; then
                local cur_ng_banner cur_ng_ver
                cur_ng_banner="$(nginx -v 2>&1 || true)"
                cur_ng_ver="${cur_ng_banner##*nginx/}"
                cur_ng_ver="${cur_ng_ver%% *}"
                if [[ "$cur_ng_ver" =~ ^[0-9]+(\.[0-9]+)*$ ]] && dpkg --compare-versions "$cur_ng_ver" ge 1.25.1; then
                    need_http2_upgrade=1
                fi
            fi
            grep -qE '^[[:space:]]*proxy_hide_header[[:space:]]+X-Powered-By([[:space:];]|$)' <<<"$block_443" || need_443_hide_xpb=1
            grep -qE '^[[:space:]]*proxy_hide_header[[:space:]]+X-Frame-Options([[:space:];]|$)' <<<"$block_443" || need_443_hide_xfo=1
            grep -qE '^[[:space:]]*add_header[[:space:]]+X-Frame-Options([[:space:]]|$)' <<<"$block_443" || need_443_add_xfo=1
            grep -qE '^[[:space:]]*proxy_hide_header[[:space:]]+X-Content-Type-Options([[:space:];]|$)' <<<"$block_443" || need_443_hide_xcto=1
            grep -qE '^[[:space:]]*add_header[[:space:]]+X-Content-Type-Options([[:space:]]|$)' <<<"$block_443" || need_443_add_xcto=1
            grep -qE '^[[:space:]]*add_header[[:space:]]+Strict-Transport-Security([[:space:]]|$)' <<<"$block_443" || need_443_add_hsts=1
            grep -qE '^[[:space:]]*proxy_hide_header[[:space:]]+X-Permitted-Cross-Domain-Policies([[:space:];]|$)' <<<"$block_443" || need_443_hide_xperm=1
            grep -qE '^[[:space:]]*add_header[[:space:]]+X-Permitted-Cross-Domain-Policies([[:space:]]|$)' <<<"$block_443" || need_443_add_xperm=1
            grep -qE '^[[:space:]]*proxy_hide_header[[:space:]]+X-Download-Options([[:space:];]|$)' <<<"$block_443" || need_443_hide_xdown=1
            grep -qE '^[[:space:]]*add_header[[:space:]]+X-Download-Options([[:space:]]|$)' <<<"$block_443" || need_443_add_xdown=1
            grep -qE '^[[:space:]]*proxy_hide_header[[:space:]]+Content-Security-Policy([[:space:];]|$)' <<<"$block_443" || need_443_hide_csp=1
            grep -qE '^[[:space:]]*add_header[[:space:]]+Content-Security-Policy([[:space:]]|$)' <<<"$block_443" || need_443_add_csp=1
        fi

        local missing=$(( need_80_tokens + need_80_xperm + need_80_xdown + need_80_csp + need_443_tokens + need_http2_upgrade + need_443_hide_xpb + need_443_hide_xfo + need_443_add_xfo + need_443_hide_xcto + need_443_add_xcto + need_443_add_hsts + need_443_hide_xperm + need_443_add_xperm + need_443_hide_xdown + need_443_add_xdown + need_443_hide_csp + need_443_add_csp ))
        [[ "$missing" -eq 0 ]] && return 0

        if [[ "${DRY_RUN:-false}" == true ]]; then
            dim "[dry-run] 补齐 ${site_file} 的 Nginx 安全响应头并执行 nginx -t && reload"
            return 0
        fi

        local tmp_out
        tmp_out="$(mktemp)"
        if ! awk \
            -v need_80_tokens="$need_80_tokens" \
            -v has_80_tokens_line="$has_80_tokens_line" \
            -v need_80_xperm="$need_80_xperm" \
            -v need_80_xdown="$need_80_xdown" \
            -v need_80_csp="$need_80_csp" \
            -v need_443_tokens="$need_443_tokens" \
            -v has_443_tokens_line="$has_443_tokens_line" \
            -v need_http2_upgrade="$need_http2_upgrade" \
            -v has_443_http2_on="$has_443_http2_on" \
            -v need_443_hide_xpb="$need_443_hide_xpb" \
            -v need_443_hide_xfo="$need_443_hide_xfo" \
            -v need_443_add_xfo="$need_443_add_xfo" \
            -v need_443_hide_xcto="$need_443_hide_xcto" \
            -v need_443_add_xcto="$need_443_add_xcto" \
            -v need_443_add_hsts="$need_443_add_hsts" \
            -v need_443_hide_xperm="$need_443_hide_xperm" \
            -v need_443_add_xperm="$need_443_add_xperm" \
            -v need_443_hide_xdown="$need_443_hide_xdown" \
            -v need_443_add_xdown="$need_443_add_xdown" \
            -v need_443_hide_csp="$need_443_hide_csp" \
            -v need_443_add_csp="$need_443_add_csp" \
            -v http_csp="$http_csp" \
            -v https_csp="$https_csp" '
            function emit_80() {
                if (need_80_tokens && !has_80_tokens_line) { printf "    server_tokens off;\n"; need_80_tokens = 0 }
                if (need_80_xperm) { printf "    add_header X-Permitted-Cross-Domain-Policies \"none\" always;\n"; need_80_xperm = 0 }
                if (need_80_xdown) { printf "    add_header X-Download-Options \"noopen\" always;\n"; need_80_xdown = 0 }
                if (need_80_csp)   { printf "    add_header Content-Security-Policy \"%s\" always;\n", http_csp; need_80_csp = 0 }
                inserted_80 = 1
            }
            function emit_443() {
                if (need_443_tokens && !has_443_tokens_line) { printf "    server_tokens off;\n"; need_443_tokens = 0 }
                if (need_443_hide_xpb)   { printf "    proxy_hide_header X-Powered-By;\n"; need_443_hide_xpb = 0 }
                if (need_443_hide_xfo)   { printf "    proxy_hide_header X-Frame-Options;\n"; need_443_hide_xfo = 0 }
                if (need_443_add_xfo)    { printf "    add_header X-Frame-Options SAMEORIGIN always;\n"; need_443_add_xfo = 0 }
                if (need_443_hide_xcto)  { printf "    proxy_hide_header X-Content-Type-Options;\n"; need_443_hide_xcto = 0 }
                if (need_443_add_xcto)   { printf "    add_header X-Content-Type-Options nosniff always;\n"; need_443_add_xcto = 0 }
                if (need_443_add_hsts)   { printf "    add_header Strict-Transport-Security \"max-age=31536000\" always;\n"; need_443_add_hsts = 0 }
                if (need_443_hide_xperm) { printf "    proxy_hide_header X-Permitted-Cross-Domain-Policies;\n"; need_443_hide_xperm = 0 }
                if (need_443_add_xperm)  { printf "    add_header X-Permitted-Cross-Domain-Policies \"none\" always;\n"; need_443_add_xperm = 0 }
                if (need_443_hide_xdown) { printf "    proxy_hide_header X-Download-Options;\n"; need_443_hide_xdown = 0 }
                if (need_443_add_xdown)  { printf "    add_header X-Download-Options \"noopen\" always;\n"; need_443_add_xdown = 0 }
                if (need_443_hide_csp)   { printf "    proxy_hide_header Content-Security-Policy;\n"; need_443_hide_csp = 0 }
                if (need_443_add_csp)    { printf "    add_header Content-Security-Policy \"%s\" always;\n", https_csp; need_443_add_csp = 0 }
                inserted_443 = 1
            }
            {
                prev_depth = depth
                if (!in_srv && $0 ~ /^[[:space:]]*server[[:space:]]*\{/) {
                    in_srv = 1
                    srv_type = ""
                    inserted_80 = 0
                    inserted_443 = 0
                }

                tmp = $0; n_open = gsub(/\{/, "{", tmp)
                tmp = $0; n_close = gsub(/\}/, "}", tmp)
                new_depth = depth + n_open - n_close

                if (in_srv && prev_depth == 1) {
                    if ($0 ~ /^[[:space:]]*listen[[:space:]]+80([[:space:];]|$)/) {
                        srv_type = "80"
                    } else if ($0 ~ /^[[:space:]]*listen[[:space:]]+443[[:space:]]+ssl([[:space:];]|$)/) {
                        srv_type = "443"
                    }
                }

                if (in_srv && srv_type == "80" && prev_depth == 1 && need_80_tokens && $0 ~ /^[[:space:]]*server_tokens([[:space:]]|$)/) {
                    $0 = "    server_tokens off;"
                    need_80_tokens = 0
                }

                if (in_srv && srv_type == "443" && prev_depth == 1 && need_443_tokens && $0 ~ /^[[:space:]]*server_tokens([[:space:]]|$)/) {
                    $0 = "    server_tokens off;"
                    need_443_tokens = 0
                }

                emit_http2_after = 0
                if (in_srv && srv_type == "443" && prev_depth == 1 && need_http2_upgrade && $0 ~ /^[[:space:]]*listen[[:space:]]+443[[:space:]]+ssl[[:space:]]+http2([[:space:];]|$)/) {
                    sub(/[[:space:]]+http2/, "", $0)
                    need_http2_upgrade = 0
                    if (!has_443_http2_on) {
                        emit_http2_after = 1
                        has_443_http2_on = 1
                    }
                }

                if (in_srv && srv_type == "80" && prev_depth == 1 && !inserted_80) {
                    if ($0 ~ /^[[:space:]]*return[[:space:]]+301([[:space:]]|$)/ || new_depth <= 0) {
                        emit_80()
                    }
                }

                if (in_srv && srv_type == "443" && prev_depth == 1) {
                    if (need_443_hide_xfo && $0 ~ /^[[:space:]]*add_header[[:space:]]+X-Frame-Options([[:space:]]|$)/) {
                        printf "    proxy_hide_header X-Frame-Options;\n"
                        need_443_hide_xfo = 0
                    }
                    if (need_443_hide_xcto && $0 ~ /^[[:space:]]*add_header[[:space:]]+X-Content-Type-Options([[:space:]]|$)/) {
                        printf "    proxy_hide_header X-Content-Type-Options;\n"
                        need_443_hide_xcto = 0
                    }
                    if (!inserted_443 && ($0 ~ /^[[:space:]]*(client_max_body_size([[:space:]]|$)|location[[:space:]])/ || new_depth <= 0)) {
                        emit_443()
                    }
                }

                print $0
                if (emit_http2_after) {
                    printf "    http2 on;\n"
                }

                if (in_srv && srv_type == "443" && prev_depth == 1 && !inserted_443 && $0 ~ /^[[:space:]]*add_header[[:space:]]+Strict-Transport-Security([[:space:]]|$)/) {
                    emit_443()
                }

                depth = new_depth
                if (in_srv && depth <= 0) {
                    in_srv = 0
                    srv_type = ""
                    depth = 0
                }
            }
        ' "$site_file" > "$tmp_out"; then
            rm -f "$tmp_out" 2>/dev/null || true
            warn "生成 Nginx 安全响应头配置失败，保持原站点配置不变"
            return 0
        fi

        NGINX_SITE_BAK="$(mktemp)"
        cp -f "$site_file" "$NGINX_SITE_BAK"
        cat "$tmp_out" > "$site_file"
        rm -f "$tmp_out"

        if ! nginx -t >/dev/null 2>&1; then
            cp -f "$NGINX_SITE_BAK" "$site_file" 2>/dev/null || true
            rm -f "$NGINX_SITE_BAK" 2>/dev/null || true
            NGINX_SITE_BAK=""
            warn "Nginx 配置校验（nginx -t）未通过，已还原原站点配置（${site_file}）"
            return 0
        fi

        NGINX_MODIFIED=true
        if ! systemctl reload-or-restart nginx >/dev/null 2>&1; then
            cp -f "$NGINX_SITE_BAK" "$site_file" 2>/dev/null || true
            rm -f "$NGINX_SITE_BAK" 2>/dev/null || true
            NGINX_SITE_BAK=""
            NGINX_MODIFIED=false
            warn "重载 Nginx 失败，已还原原站点配置（${site_file}）"
            return 0
        fi

        success "已同步补齐 Nginx 安全响应头并重载配置（${site_file}）"
    }

    do_upgrade() {
        local ver="$1" arch="$2"
        step_banner "原地升级 Inspect -> v${ver} (${arch})"

        if [[ -n "$DATA_DIR" || "$DATA_DIR_DISABLED" == true ]]; then
            warn "--data-dir 仅在首次安装生效，升级模式保持现有目录挂载不变"
        fi

        [[ -f "$ENV_FILE" ]] || die "未检测到配置文件 ${ENV_FILE}，请使用 --mode install 执行首次安装"

        if [[ -d /run && -w /run ]]; then
            exec 9>"$LOCK_FILE"
            flock -n 9 || die "已有另一个升级进程正在运行（锁文件: ${LOCK_FILE}），请等待其完成后重试"
        fi

        local avail_mb
        avail_mb="$(df -Pm "$APP_ROOT" 2>/dev/null | awk 'NR==2 {print $4}')"
        if [[ -n "$avail_mb" && "$avail_mb" =~ ^[0-9]+$ ]]; then
            [[ "$avail_mb" -ge "$MIN_DISK_MB" ]] \
                || die "${APP_ROOT} 可用磁盘空间仅 ${avail_mb} MB（低于 ${MIN_DISK_MB} MB）"
            [[ "$avail_mb" -lt "$WARN_DISK_MB" ]] \
                && warn "${APP_ROOT} 可用磁盘空间较紧张（${avail_mb} MB）"
        fi

        # 兼容旧源码部署机器的端口探测（绝不修改 .env）
        local effective_be_port="$BACKEND_PORT"
        local env_port
        env_port="$(grep '^SERVER_PORT=' "$ENV_FILE" 2>/dev/null | tail -1 | cut -d= -f2- | tr -d ' \t\r"' || true)"
        if is_valid_port "${env_port:-}"; then
            effective_be_port="$env_port"
        fi

        local effective_fe_port="$FRONTEND_PORT"
        if [[ -f "/etc/systemd/system/${FRONTEND_UNIT}.service" ]]; then
            local unit_fe_port
            unit_fe_port="$(grep -oE 'PORT=[0-9]+' "/etc/systemd/system/${FRONTEND_UNIT}.service" | head -1 | cut -d= -f2 || true)"
            if is_valid_port "${unit_fe_port:-}"; then
                effective_fe_port="$unit_fe_port"
            fi
        fi

        if [[ -f "${APP_CURRENT}/VERSION" ]]; then
            OLD_VERSION="$(trim_version "$(cat "${APP_CURRENT}/VERSION" 2>/dev/null || true)")"
        fi
        if [[ -z "$OLD_VERSION" ]]; then
            OLD_VERSION="$(running_version "$effective_be_port")"
        fi
        if [[ -z "$OLD_VERSION" && -f "${APP_ROOT}/app/VERSION" ]]; then
            OLD_VERSION="$(trim_version "$(cat "${APP_ROOT}/app/VERSION" 2>/dev/null || true)")"
        fi
        [[ -n "$OLD_VERSION" ]] || OLD_VERSION="未知"

        info "当前版本    : ${OLD_VERSION}"
        info "目标版本    : ${ver}"

        if [[ "$OLD_VERSION" == "$ver" && "$FORCE" != true ]]; then
            success "当前已运行目标版本 ${ver}，无需升级（如需强制重新安装请追加 --force）"
            return 0
        fi

        confirm "确认将 Inspect 从 ${OLD_VERSION} 升级到 ${ver}？" || die "用户取消"

        download_and_verify_release "$ver" "$arch"
        backup_before_upgrade

        PREV_HAD_CURRENT=false
        PREV_TARGET=""
        if [[ "$DRY_RUN" != true ]]; then
            mkdir -p "${APP_DATA}/reports/monitoring"
            chown -R "${APP_USER}:${APP_USER}" "${APP_DATA}" 2>/dev/null || true
            if [[ -L "$APP_CURRENT" ]]; then
                PREV_HAD_CURRENT=true
                PREV_TARGET="$(readlink "$APP_CURRENT" || true)"
            fi
        fi

        info "→ 原子切换软链 ${APP_CURRENT} -> ${APP_RELEASES}/${ver}"
        switch_current_symlink "${APP_RELEASES}/${ver}"

        ensure_upgrade_units_compatible
        if command -v nginx >/dev/null 2>&1; then
            install_or_upgrade_nginx_package upgrade
        fi
        ensure_upgrade_nginx_security_headers

        if [[ "$DRY_RUN" == true ]]; then
            dim "[dry-run] systemctl restart ${BACKEND_UNIT} && 校验 /health version=${ver}"
            dim "[dry-run] systemctl restart ${FRONTEND_UNIT}"
            cleanup_old_releases "$KEEP_RELEASES"
            cleanup_old_upgrade_backups "$KEEP_BACKUPS"
            return 0
        fi

        info "→ 重启后端服务 (${BACKEND_UNIT})"
        systemctl restart "$BACKEND_UNIT" || rollback_upgrade "systemctl restart ${BACKEND_UNIT} 失败"

        local ok=false health_body=""
        for _ in $(seq 1 45); do
            if health_body="$(curl -fsS --max-time 3 "http://127.0.0.1:${effective_be_port}/health" 2>/dev/null)"; then
                ok=true; break
            fi
            sleep 2
        done
        [[ "$ok" == true ]] || rollback_upgrade "后端 90 秒内健康检查未就绪（http://127.0.0.1:${effective_be_port}/health）"

        local live
        live="$(extract_version_from_json "$health_body")"
        [[ -n "$live" ]] || live="$(running_version "$effective_be_port")"
        [[ "$live" == "$ver" ]] || rollback_upgrade "运行版本 (${live:-未知}) ≠ 目标版本 (${ver})"
        success "后端运行版本已确认为 ${ver}"

        info "→ 重启前端服务 (${FRONTEND_UNIT})"
        systemctl restart "$FRONTEND_UNIT" || rollback_upgrade "systemctl restart ${FRONTEND_UNIT} 失败"
        local fe_ok=false
        for _ in $(seq 1 20); do
            if curl -fsS --max-time 3 -o /dev/null "http://127.0.0.1:${effective_fe_port}" 2>/dev/null; then
                fe_ok=true; break
            fi
            sleep 2
        done
        [[ "$fe_ok" == true ]] || warn "前端未在 40 秒内响应，请检查 journalctl -u ${FRONTEND_UNIT}"

        cleanup_old_releases "$KEEP_RELEASES"
        cleanup_old_upgrade_backups "$KEEP_BACKUPS"

        step_banner "升级完成: ${OLD_VERSION} → ${ver}（用时 $(fmt_dur $(( SECONDS - START_TS )))）"
        dim "  当前软链: ${APP_CURRENT} -> $(readlink -f "$APP_CURRENT" 2>/dev/null || true)"
        [[ -n "$BACKUP_FILE" ]] && dim "  数据库备份: ${BACKUP_FILE}"
    }

    # ==========================================
    # 主入口流程
    # ==========================================
    trap cleanup EXIT
    trap 'on_signal SIGINT' INT
    trap 'on_signal SIGTERM' TERM

    parse_args "$@"
    if [[ "$HELP" == true ]]; then
        show_help
        exit 0
    fi

    if [[ "$ASSUME_YES" == true || "$DRY_RUN" == true ]]; then
        exec </dev/null
    elif [[ ! -t 0 ]] || [[ "$(ps -o stat= -p $$ 2>/dev/null)" != *+* ]]; then
        die "未检测到可交互的控制终端（或当前不在前台进程组）；请追加 --yes 显式确认非交互执行（或使用 --dry-run 预演）"
    fi

    [[ "$(id -u)" -eq 0 ]] || die "需要 root 权限，请使用 sudo 执行"

    ensure_base_cli
    TARGET_ARCH="$(detect_arch)"
    EFFECTIVE_MODE="$(detect_mode)"
    info "Inspect 安装/升级器启动（模式: ${EFFECTIVE_MODE}，架构: ${TARGET_ARCH}，请求版本: ${REQUESTED_VERSION}）"
    if [[ "$REQUESTED_VERSION" == "latest" ]]; then
        info "→ 正在查询最新 Release 版本（可通过 --version vX.Y.Z 跳过查询）..."
    fi
    TARGET_VERSION="$(resolve_release_version "$REQUESTED_VERSION")"

    case "$EFFECTIVE_MODE" in
        install) do_install "$TARGET_VERSION" "$TARGET_ARCH" ;;
        upgrade) do_upgrade "$TARGET_VERSION" "$TARGET_ARCH" ;;
    esac
}

main "$@"
