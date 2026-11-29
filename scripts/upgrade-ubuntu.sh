#!/usr/bin/env bash
# ============================================
# 企业级网络设备巡检系统 - Ubuntu 原生部署升级脚本
#
# 面向已按 deploy-ubuntu.sh 完成部署的机器：升级应用到指定 git ref（默认 main
# 最新），带并发互斥锁、磁盘检查、目标工具链校验、升级前数据库备份与校验、
# 阶段性原子替换、版本号注入构建、服务分步重启健康检查与失败全量回滚。
#
# 为什么独立于 deploy-ubuntu.sh --steps backend,frontend：
#   那条路径面向部署调试（要求 --domain、重生成 ENV_FILE、重跑 seed），没有
#   升级前备份、版本对比与回滚——对生产升级而言安全网不足。本脚本只做四件事：
#   备份、换代码、换二进制/构建产物、验证版本，其余一概不碰。
#
# 版本号约定：仓库根 VERSION 文件是版本权威源（README 声明），构建时经
# ldflags 注入 backend-go/internal/config.buildInjectedVersion、经
# NEXT_PUBLIC_APP_VERSION 注入前端，升级成功与否以 /health 返回的 version
# 是否等于目标版本号为准。
# ============================================
set -euo pipefail

APP_USER="inspect"
APP_ROOT="/opt/inspect"
APP_SRC="$APP_ROOT/app"
APP_BIN="$APP_ROOT/bin"
APP_CONF="$APP_ROOT/config"
APP_LOGS="$APP_ROOT/logs"
ENV_FILE="$APP_CONF/.env"
CRED_FILE="$APP_CONF/credentials.txt"
BACKUP_DIR="$APP_ROOT/backups/postgres"
LOCK_FILE="/run/inspect-upgrade.lock"

BACKEND_PORT="${BACKEND_PORT:-9000}"
FRONTEND_PORT="${FRONTEND_PORT:-13000}"
BACKEND_UNIT="inspect-backend"
FRONTEND_UNIT="inspect-frontend"

# 后端单元能力兜底的 drop-in。主单元由 deploy-ubuntu.sh 渲染、本脚本不重写，
# 单元层面的修复（如探测 ping 所需的 CAP_NET_RAW）要靠 drop-in 才能随升级落地。
BACKEND_UNIT_DROPIN_DIR="/etc/systemd/system/${BACKEND_UNIT}.service.d"
BACKEND_UNIT_DROPIN="${BACKEND_UNIT_DROPIN_DIR}/10-net-raw.conf"

# 与 build-release.sh / deploy-ubuntu.sh 保持一致的注入路径与构建环境默认值
GO_CONFIG_PKG="github.com/your-org/inspect-system/backend-go/internal/config"
GOPROXY_URL="${GOPROXY_URL:-https://goproxy.cn,direct}"
NPM_REGISTRY="${NPM_REGISTRY:-https://registry.npmmirror.com}"
BUILD_MEM_MB="${BUILD_MEM_MB:-4096}"
CMD_TIMEOUT="${CMD_TIMEOUT:-1800}"
BUILD_TIMEOUT="${BUILD_TIMEOUT:-3600}"
BACKUP_KEEP="${BACKUP_KEEP:-0}"
MIN_DISK_MB=512
WARN_DISK_MB=2048

# git fetch 的网络重试次数、单次超时（秒）与 GitHub 镜像前缀。
# 跨境链路下载含大体积资源（如内嵌字体）的 packfile 可能需数分钟，故默认单次硬超时放宽至 600s
# （与 deploy-ubuntu.sh 对齐），配合 git http.lowSpeedLimit / http.lowSpeedTime 快速甄别真正断流卡死，
# 并支持 GH_PROXY 镜像回退（置空即直连 github.com）。
FETCH_RETRIES="${FETCH_RETRIES:-3}"
FETCH_TIMEOUT="${FETCH_TIMEOUT:-600}"
GH_PROXY="${GH_PROXY:-https://ghfast.top/}"

TARGET_REF="main"
FORCE=false
SKIP_BACKUP=false
DRY_RUN=false
ASSUME_YES=false
HELP=false

# 产物暂存与回滚路径
PREV_BIN="${APP_BIN}/inspect-api.prev"
STAGE_BIN="${APP_BIN}/inspect-api.new"
SEED_BIN="${APP_BIN}/inspect-seed"
SEED_STAGE_BIN="${APP_BIN}/inspect-seed.new"
SEED_PREV_BIN="${APP_BIN}/inspect-seed.prev"
FRONTEND_NEXT_DIR="${APP_SRC}/frontend/.next"
FRONTEND_NEXT_PREV="${APP_SRC}/frontend/.next.prev"

# 升级过程状态（跨步骤传递）
OLD_COMMIT=""
OLD_FULL_COMMIT=""
NEW_COMMIT=""
NEW_FULL_COMMIT=""
OLD_VERSION=""
NEW_VERSION=""
GO_BIN="/usr/local/go/bin/go"
BACKUP_FILE=""
FETCH_ERR_FILE=""
PNPM_ERR_FILE=""
SOURCE_UPDATED=false
FRONTEND_BACKED_UP=false
FRONTEND_BUILT=false
LOCKFILE_CHANGED=false
BIN_SWAPPED=false
SEED_SWAPPED=false
FRONTEND_RESTARTED=false
CAPS_DROPIN_CREATED=false
UPGRADE_START_TS=0
CURRENT_STAGE=""
HEARTBEAT_PID=""

# ==========================================
# 输出与执行 helper（与 uninstall.sh / deploy-ubuntu.sh 保持一致）
# ==========================================
color() {
    local code="$1"; shift
    if [[ -t 1 ]]; then printf '\033[%sm%s\033[0m\n' "$code" "$*"; else printf '%s\n' "$*"; fi
}
info()    { color "36" "$*"; }
success() { color "32" "✅ $*"; }
warn()    { color "33" "⚠️  $*"; }
error()   { color "31" "❌ $*"; }
dim()     { color "90" "$*"; }
die()     { error "$*"; exit 1; }

step_banner() {
    echo
    color "35" "==========================================================="
    color "35" "  $*"
    color "35" "==========================================================="
}

fmt_dur() {
    printf '%dm%02ds' $(( $1 / 60 )) $(( $1 % 60 ))
}

heartbeat_start() {
    local label="$1"
    [[ "$DRY_RUN" == true ]] && return 0
    heartbeat_stop
    (
        # 关闭锁句柄并代理 sleep 信号，避免父进程中断后孤儿进程持有 flock 阻塞重跑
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

heartbeat_stop() {
    [[ -n "$HEARTBEAT_PID" ]] || return 0
    kill "$HEARTBEAT_PID" 2>/dev/null || true
    wait "$HEARTBEAT_PID" 2>/dev/null || true
    HEARTBEAT_PID=""
}

cleanup() {
    heartbeat_stop
    sudo -u "$APP_USER" rm -f "$STAGE_BIN" "$SEED_STAGE_BIN" 2>/dev/null || true
    rm -f "${FETCH_ERR_FILE:-}" "${PNPM_ERR_FILE:-}" 2>/dev/null || true
}

on_interrupt() {
    heartbeat_stop
    echo >&2
    error "升级在「${CURRENT_STAGE:-未知阶段}」被信号中断"
    if [[ "$SOURCE_UPDATED" == true || "$BIN_SWAPPED" == true || "$FRONTEND_BACKED_UP" == true ]]; then
        warn "检测到已进入变更阶段，请检查服务状态或手动核对源码/二进制后重新执行本脚本"
    fi
    exit 130
}

# 构建类命令的硬超时。timeout 必须带 --foreground：GNU timeout 默认 setpgid
# 把被管命令挪进后台进程组，命令对终端 tcsetattr 会触发 SIGTTOU 静默停摆
# （deploy-ubuntu.sh 的 with_timeout 同款教训，详见其注释）。
with_timeout() {
    local secs="$1"; shift
    local rc=0
    timeout --foreground --signal=TERM --kill-after=30 "$secs" "$@" 9>&- || rc=$?
    if [[ $rc -eq 124 || $rc -eq 137 ]]; then
        printf '\n' >&2
        warn "命令超过 ${secs}s 未完成，已超时终止: $*"
    fi
    return "$rc"
}

run() {
    if [[ "$DRY_RUN" == true ]]; then dim "[dry-run] $*"; return 0; fi
    with_timeout "$CMD_TIMEOUT" "$@"
}

run_build_cmd() {
    if [[ "$DRY_RUN" == true ]]; then dim "[dry-run] $*"; return 0; fi
    with_timeout "$BUILD_TIMEOUT" "$@"
}

run_sh() {
    if [[ "$DRY_RUN" == true ]]; then dim "[dry-run] $*"; return 0; fi
    # 必须显式 pipefail：父 shell 的该选项不跨 bash -c 继承
    with_timeout "$CMD_TIMEOUT" bash -o pipefail -c "$*"
}

# 构建专用（pnpm install 在慢速链路上可能远超普通命令）
run_build() {
    if [[ "$DRY_RUN" == true ]]; then dim "[dry-run] $*"; return 0; fi
    with_timeout "$BUILD_TIMEOUT" bash -o pipefail -c "$*"
}

confirm() {
    [[ "$ASSUME_YES" == true || "$DRY_RUN" == true ]] && return 0
    local reply
    read -r -p "$1 [y/N] " reply
    [[ "$reply" =~ ^[Yy]$ ]]
}

is_positive_int() {
    [[ "$1" =~ ^[1-9][0-9]*$ ]]
}

is_non_negative_int() {
    [[ "$1" =~ ^(0|[1-9][0-9]*)$ ]]
}

is_valid_port() {
    is_positive_int "$1" && [[ "$1" -le 65535 ]]
}

validate_config() {
    is_positive_int "$FETCH_TIMEOUT" || die "FETCH_TIMEOUT 必须为正整数（当前: ${FETCH_TIMEOUT}）"
    is_positive_int "$FETCH_RETRIES" || die "FETCH_RETRIES 必须为正整数（当前: ${FETCH_RETRIES}）"
    is_positive_int "$BUILD_MEM_MB"  || die "BUILD_MEM_MB 必须为正整数（当前: ${BUILD_MEM_MB}）"
    is_positive_int "$CMD_TIMEOUT"   || die "CMD_TIMEOUT 必须为正整数（当前: ${CMD_TIMEOUT}）"
    is_positive_int "$BUILD_TIMEOUT" || die "BUILD_TIMEOUT 必须为正整数（当前: ${BUILD_TIMEOUT}）"
    is_non_negative_int "$BACKUP_KEEP" || die "BACKUP_KEEP 必须为非负整数（当前: ${BACKUP_KEEP}）"
    is_valid_port "$BACKEND_PORT"    || die "BACKEND_PORT 必须为 1-65535 的整数（当前: ${BACKEND_PORT}）"
    is_valid_port "$FRONTEND_PORT"   || die "FRONTEND_PORT 必须为 1-65535 的整数（当前: ${FRONTEND_PORT}）"

    if [[ -z "$TARGET_REF" || "$TARGET_REF" == -* || "$TARGET_REF" =~ [[:space:]] ]]; then
        die "TARGET_REF 非法（不得为空、含空白或以 '-' 开头）: ${TARGET_REF}"
    fi
    if [[ -n "$GH_PROXY" && ! "$GH_PROXY" =~ ^https?:// ]]; then
        die "GH_PROXY 必须为 http:// 或 https:// 前缀（或空串直连）: ${GH_PROXY}"
    fi
}

trim_version() {
    printf '%s' "$1" | tr -d ' \t\r\n'
}

validate_version() {
    [[ -n "$1" && "$1" =~ ^[0-9A-Za-z._+-]+$ ]]
}

# 数值版本比较：$1 >= $2 时返回 0（sort -V 处理 1.23.5 与 1.23 的语义比较）
version_ge() {
    [[ "$(printf '%s\n%s\n' "$1" "$2" | sort -V | head -1)" == "$2" ]]
}

extract_version_from_json() {
    grep -oE '"version"[[:space:]]*:[[:space:]]*"[^"]*"' <<<"$1" | head -1 \
        | sed -E 's/^"version"[[:space:]]*:[[:space:]]*"([^"]*)"$/\1/' || true
}

# 从 /health 提取运行中版本。不用 jq：目标机不保证安装。
# 服务未运行/未就绪时返回空串，调用方按「未知」展示。
running_version() {
    curl -fsS --max-time 3 "http://127.0.0.1:${BACKEND_PORT}/health" 2>/dev/null \
        | grep -oE '"version"[[:space:]]*:[[:space:]]*"[^"]*"' | head -1 \
        | sed -E 's/^"version"[[:space:]]*:[[:space:]]*"([^"]*)"$/\1/' || true
}

# ==========================================
# 各阶段
# ==========================================
preflight() {
    CURRENT_STAGE="前置检查"
    step_banner "前置检查"

    validate_config
    [[ "$(id -u)" -eq 0 ]] || die "需要 root 权限，请使用 sudo 执行"

    local missing=""
    [[ -x "$APP_BIN/inspect-api" ]]                         || missing+="  - ${APP_BIN}/inspect-api（后端二进制）"$'\n'
    [[ -f "/etc/systemd/system/${BACKEND_UNIT}.service" ]]  || missing+="  - /etc/systemd/system/${BACKEND_UNIT}.service"$'\n'
    [[ -f "/etc/systemd/system/${FRONTEND_UNIT}.service" ]] || missing+="  - /etc/systemd/system/${FRONTEND_UNIT}.service"$'\n'
    [[ -f "$ENV_FILE" ]]                                    || missing+="  - ${ENV_FILE}"$'\n'
    [[ -d "$APP_SRC/.git" ]]                                || missing+="  - ${APP_SRC}（git 源码目录）"$'\n'
    [[ -z "$missing" ]] || die "未检测到已完成的原生部署，缺少：
${missing}请先执行 scripts/deploy-ubuntu.sh"

    local req_cmds=(git curl timeout flock)
    if [[ "$SKIP_BACKUP" != true ]]; then
        req_cmds+=(pg_dump)
    fi
    local cmd
    for cmd in "${req_cmds[@]}"; do
        command -v "$cmd" >/dev/null 2>&1 || die "缺少命令 $cmd"
    done

    # 锁文件放在 root 属主目录 (/run)，避免在 $APP_USER 可写目录被 symlink 截断；
    # --dry-run 同样持锁，避免与并发正式升级竞争写 FETCH_HEAD。
    if [[ -d /run && -w /run ]]; then
        exec 9>"$LOCK_FILE"
        flock -n 9 || die "已有另一个升级进程正在运行（锁文件: ${LOCK_FILE}），请等待其完成后重试"
    fi

    if [[ -f "$APP_SRC/.git/index.lock" ]]; then
        die "检测到残留 Git 锁文件 ${APP_SRC}/.git/index.lock，请确认无 Git 进程运行后手动清理"
    fi

    if [[ ! -f "${APP_SRC}/frontend/.env.production" ]]; then
        warn "未检测到 ${APP_SRC}/frontend/.env.production，前端构建可能缺少 API/WS 地址配置"
    fi

    local avail_mb
    avail_mb="$(df -Pm "$APP_ROOT" 2>/dev/null | awk 'NR==2 {print $4}')"
    if [[ -n "$avail_mb" && "$avail_mb" =~ ^[0-9]+$ ]]; then
        if [[ "$avail_mb" -lt "$MIN_DISK_MB" ]]; then
            die "${APP_ROOT} 可用磁盘空间仅 ${avail_mb} MB（低于最低要求 ${MIN_DISK_MB} MB），请先清理磁盘"
        elif [[ "$avail_mb" -lt "$WARN_DISK_MB" ]]; then
            warn "${APP_ROOT} 可用磁盘空间较紧张（${avail_mb} MB，建议预留 >= ${WARN_DISK_MB} MB）"
        fi
    fi

    # 脱离调用者家目录（Ubuntu 默认 /home/<user> 权限 0750，降权为 APP_USER
    # 执行 corepack/pnpm 等会扫描 cwd 的命令时将触发 EACCES）
    cd "$APP_ROOT" || die "无法切换到应用根目录 ${APP_ROOT}"

    success "前置检查通过"
}

probe_current() {
    CURRENT_STAGE="探测当前版本"
    step_banner "当前版本"

    OLD_FULL_COMMIT="$(sudo -u "$APP_USER" git -C "$APP_SRC" rev-parse HEAD)"
    OLD_COMMIT="$(sudo -u "$APP_USER" git -C "$APP_SRC" rev-parse --short HEAD)"
    local raw_ver
    raw_ver="$(cat "$APP_SRC/VERSION" 2>/dev/null || true)"
    OLD_VERSION="$(trim_version "$raw_ver")"
    [[ -n "$OLD_VERSION" ]] || OLD_VERSION="未知"

    local live dirty
    live="$(running_version)"
    info "  源码版本   : ${OLD_VERSION}"
    info "  源码 commit: ${OLD_COMMIT}"
    if [[ -n "$live" ]]; then
        info "  运行中版本 : ${live}"
        [[ "$live" == "$OLD_VERSION" ]] || warn "运行中版本 (${live}) 与源码版本 (${OLD_VERSION}) 不一致，可能存在未完成的升级"
    else
        dim "  运行中版本 : 未知（后端 /health 不可达，服务可能未运行）"
    fi

    dirty="$(sudo -u "$APP_USER" git -C "$APP_SRC" status --porcelain --untracked-files=no 2>/dev/null || true)"
    if [[ -n "$dirty" ]]; then
        warn "检测到源码目录存在已跟踪文件的本地改动，更新源码阶段（git reset --hard）将覆盖这些改动"
    fi
}

fetch_ref() {
    local ref="$1" attempt rc=1
    local origin_url proxy_url="" remote_target err_out=""
    origin_url="$(sudo -u "$APP_USER" git -C "$APP_SRC" remote get-url origin 2>/dev/null || true)"
    if [[ "$origin_url" == -* ]]; then
        die "origin 远端地址格式非法: ${origin_url}"
    fi
    if [[ -n "$GH_PROXY" && "$origin_url" =~ ^https://github\.com/ ]]; then
        proxy_url="${GH_PROXY%/}/${origin_url}"
    fi

    for attempt in $(seq 1 "$FETCH_RETRIES"); do
        remote_target="origin"
        if [[ $attempt -gt 1 && -n "$proxy_url" ]]; then
            remote_target="$proxy_url"
            info "→ 拉取 ${ref}（第 ${attempt}/${FETCH_RETRIES} 次，使用镜像: ${remote_target}）"
        else
            info "→ 拉取 ${ref}（第 ${attempt}/${FETCH_RETRIES} 次）"
        fi

        # fetch 只更新远程跟踪引用，对工作区无破坏——不纳入 dry-run 跳过范围，
        # 否则 dry-run 的版本对比与目标解析（rev-parse FETCH_HEAD）没有数据来源。
        # 仅将 stderr 落盘以便识别永久性非网络错误，不重定向 stdout、不用子 shell。
        FETCH_ERR_FILE="$(mktemp)"
        rc=0
        with_timeout "$FETCH_TIMEOUT" \
            sudo -u "$APP_USER" git -C "$APP_SRC" \
            -c http.lowSpeedLimit=1024 -c http.lowSpeedTime=30 \
            fetch --depth=1 "$remote_target" "$ref" 2>"$FETCH_ERR_FILE" || rc=$?

        if [[ $rc -eq 0 ]]; then
            rm -f "$FETCH_ERR_FILE"
            FETCH_ERR_FILE=""
            break
        fi

        err_out="$(cat "$FETCH_ERR_FILE" 2>/dev/null || true)"
        rm -f "$FETCH_ERR_FILE"
        FETCH_ERR_FILE=""
        if [[ -n "$err_out" ]]; then
            printf '%s\n' "$err_out" >&2
        fi

        if grep -qiE "couldn't find remote ref|no such ref|repository .* not found|authentication failed|could not read username|invalid refspec" <<<"$err_out"; then
            die "拉取 ${ref} 失败（目标不存在或认证失败），请检查 --version 参数"
        fi

        printf '\n' >&2
        if [[ $attempt -lt $FETCH_RETRIES ]]; then
            warn "拉取 ${ref} 失败（第 ${attempt}/${FETCH_RETRIES} 次），2 秒后重试……"
            sleep 2
        fi
    done
    [[ $rc -eq 0 ]] || die "git fetch origin ${ref} 连续 ${FETCH_RETRIES} 次失败，请检查网络或使用 --gh-proxy 指定可用镜像后重试"
}

resolve_target() {
    CURRENT_STAGE="解析目标版本"
    step_banner "解析目标版本"
    fetch_ref "$TARGET_REF"

    NEW_FULL_COMMIT="$(sudo -u "$APP_USER" git -C "$APP_SRC" rev-parse FETCH_HEAD)"
    NEW_COMMIT="$(sudo -u "$APP_USER" git -C "$APP_SRC" rev-parse --short FETCH_HEAD)"
    local raw_ver
    raw_ver="$(sudo -u "$APP_USER" git -C "$APP_SRC" show "FETCH_HEAD:VERSION" 2>/dev/null)" \
        || die "目标 ${TARGET_REF} (${NEW_COMMIT}) 缺少 VERSION 文件——版本权威源约定被破坏，中止升级"
    NEW_VERSION="$(trim_version "$raw_ver")"
    validate_version "$NEW_VERSION" \
        || die "目标 ${TARGET_REF} (${NEW_COMMIT}) 的 VERSION (${NEW_VERSION:-空}) 格式非法，中止升级"

    info "  目标版本   : ${NEW_VERSION} (${NEW_COMMIT})"
    info "  目标 ref   : ${TARGET_REF}"

    local commit_meta diff_stat
    commit_meta="$(sudo -u "$APP_USER" git -C "$APP_SRC" show -s --format='%ad %s' --date=short FETCH_HEAD 2>/dev/null || true)"
    [[ -n "$commit_meta" ]] && dim "  目标提交   : ${commit_meta}"

    if [[ "$NEW_FULL_COMMIT" == "$OLD_FULL_COMMIT" && "$NEW_VERSION" == "$OLD_VERSION" && "$FORCE" != true ]]; then
        die "当前已位于 ${TARGET_REF} 最新提交 (${NEW_COMMIT})，无需升级；如需强制重建请加 --force"
    fi

    if [[ -n "$OLD_FULL_COMMIT" && "$OLD_FULL_COMMIT" != "$NEW_FULL_COMMIT" ]]; then
        diff_stat="$(sudo -u "$APP_USER" git -C "$APP_SRC" diff --shortstat "$OLD_FULL_COMMIT" FETCH_HEAD 2>/dev/null || true)"
        [[ -n "$diff_stat" ]] && dim "  变更统计   :${diff_stat}"
        if ! sudo -u "$APP_USER" git -C "$APP_SRC" diff --quiet "$OLD_FULL_COMMIT" FETCH_HEAD -- frontend/pnpm-lock.yaml 2>/dev/null; then
            LOCKFILE_CHANGED=true
        fi
        if ! sudo -u "$APP_USER" git -C "$APP_SRC" diff --quiet "$OLD_FULL_COMMIT" FETCH_HEAD -- scripts/upgrade-ubuntu.sh 2>/dev/null; then
            info "提示：目标版本包含 scripts/upgrade-ubuntu.sh 自身更新，本次仍按当前运行脚本继续；如有需要可在升级完成后复核差异"
        fi
    fi
}

backup_database() {
    CURRENT_STAGE="升级前备份"
    step_banner "升级前备份"

    if [[ "$SKIP_BACKUP" == true ]]; then
        warn "已指定 --skip-backup，跳过数据库备份（不建议在生产环境使用）"
        return 0
    fi

    [[ -f "$CRED_FILE" ]] || die "未找到凭据文件 ${CRED_FILE}，无法备份数据库"

    local db_pass stamp t0
    db_pass="$(grep '^POSTGRES_PASSWORD=' "$CRED_FILE" | tail -1 | cut -d= -f2- || true)"
    [[ -n "$db_pass" ]] || die "未在 ${CRED_FILE} 找到 POSTGRES_PASSWORD，无法备份数据库"

    stamp="$(date +%Y%m%d_%H%M%S)"
    BACKUP_FILE="${BACKUP_DIR}/inspect-pre-upgrade-${stamp}.dump"
    run sudo -u "$APP_USER" mkdir -p "$BACKUP_DIR"

    if [[ "$DRY_RUN" == true ]]; then
        dim "[dry-run] PGPASSWORD=*** pg_dump -h 127.0.0.1 -U inspect_user -d inspect_system -Fc > ${BACKUP_FILE}"
        success "数据库已备份: ${BACKUP_FILE}"
        return 0
    fi

    t0=$SECONDS
    # root 仅读取凭据与向 stdout 导出（PGPASSWORD 走环境继承、不进任何 argv，
    # sudo env_reset 会将其从非特权子进程环境中剥离）；所有磁盘建文件、写入、
    # 权限设置与完整性校验均降权为 APP_USER 执行，杜绝 root 在 APP_USER 可写目录跟随 symlink。
    if ! (
        export PGPASSWORD="$db_pass"
        with_timeout "$CMD_TIMEOUT" bash -o pipefail -c \
            'pg_dump -h 127.0.0.1 -U inspect_user -d inspect_system -Fc | sudo -u "$1" bash -c "umask 077; set -o noclobber; cat > \"\$1\"" _ "$2"' \
            _ "$APP_USER" "$BACKUP_FILE"
    ); then
        sudo -u "$APP_USER" rm -f "$BACKUP_FILE" 2>/dev/null || true
        die "数据库备份失败，中止升级（未做任何改动）"
    fi

    if ! sudo -u "$APP_USER" test -s "$BACKUP_FILE"; then
        sudo -u "$APP_USER" rm -f "$BACKUP_FILE" 2>/dev/null || true
        die "数据库备份文件为空或缺失: ${BACKUP_FILE}"
    fi
    sudo -u "$APP_USER" chmod 600 "$BACKUP_FILE"

    if command -v pg_restore >/dev/null 2>&1; then
        if ! sudo -u "$APP_USER" pg_restore --list "$BACKUP_FILE" >/dev/null 2>&1; then
            sudo -u "$APP_USER" rm -f "$BACKUP_FILE" 2>/dev/null || true
            die "数据库备份归档完整性校验失败（pg_restore --list 异常），已清理损坏文件"
        fi
    fi

    local size_str
    size_str="$(ls -lh "$BACKUP_FILE" | awk '{print $5}')"
    success "数据库已备份并校验: ${BACKUP_FILE} (${size_str}, 用时 $(fmt_dur $(( SECONDS - t0 ))))"
}

check_toolchain() {
    CURRENT_STAGE="检查工具链"
    if [[ "$DRY_RUN" == true ]]; then
        dim "[dry-run] 跳过工具链检查"
        return 0
    fi

    local gomod_content required installed go_candidate=""
    gomod_content="$(sudo -u "$APP_USER" git -C "$APP_SRC" show "FETCH_HEAD:backend-go/go.mod" 2>/dev/null || true)"
    if [[ -n "$gomod_content" ]]; then
        required="$(awk '/^go [0-9]/{print $2; exit}' <<<"$gomod_content")"
    else
        required="$(grep -E '^go [0-9]' "$APP_SRC/backend-go/go.mod" 2>/dev/null | awk '{print $2}' | head -1 || true)"
    fi

    if [[ -x "/usr/local/go/bin/go" ]]; then
        go_candidate="/usr/local/go/bin/go"
    else
        go_candidate="$(command -v go 2>/dev/null || true)"
    fi
    [[ -n "$go_candidate" ]] || die "未检测到 Go 工具链 (/usr/local/go)——升级脚本不负责安装依赖，请先完成初始部署"
    GO_BIN="$go_candidate"

    installed="$("$GO_BIN" env GOVERSION 2>/dev/null | sed 's/^go//' || true)"
    [[ -n "$installed" ]] || die "无法读取 Go 版本 (${GO_BIN})——请确认 Go 工具链正常"
    if [[ -n "$required" ]] && ! version_ge "$installed" "$required"; then
        die "Go ${installed} 低于目标版本 go.mod 要求的 ${required}，请先升级 Go 工具链后重试"
    fi

    command -v node >/dev/null 2>&1 || die "未检测到 node——请先完成初始部署"
    local node_ver
    node_ver="$(node -v 2>/dev/null || true)"
    node_ver="${node_ver#v}"
    if [[ -z "$node_ver" ]] || ! version_ge "$node_ver" "20.0.0"; then
        die "Node.js ${node_ver:-未知} 低于最低要求 20.0.0，请先升级 Node.js 后重试"
    fi

    command -v pnpm >/dev/null 2>&1 || die "未检测到 pnpm——请先完成初始部署（corepack enable）"
    local pnpm_cwd="" pnpm_ver="" pnpm_err="" pnpm_rc=0
    if [[ -d "${APP_SRC}/frontend" ]]; then
        pnpm_cwd="${APP_SRC}/frontend"
    elif [[ -d "$APP_ROOT" ]]; then
        pnpm_cwd="$APP_ROOT"
    fi
    PNPM_ERR_FILE="$(mktemp)"
    pnpm_ver="$(
        if [[ -n "$pnpm_cwd" ]]; then
            cd "$pnpm_cwd" || exit 1
        fi
        sudo -u "$APP_USER" env HOME="$APP_ROOT" pnpm --version 2>"$PNPM_ERR_FILE"
    )" || pnpm_rc=$?
    pnpm_err="$(cat "$PNPM_ERR_FILE" 2>/dev/null || true)"
    rm -f "$PNPM_ERR_FILE"
    PNPM_ERR_FILE=""
    if [[ $pnpm_rc -ne 0 || -z "$pnpm_ver" ]]; then
        if [[ -n "$pnpm_err" ]]; then
            printf '%s\n' "$pnpm_err" >&2
        fi
        die "用户 ${APP_USER} 执行 pnpm 失败（请检查 corepack 激活状态及目录权限）"
    fi

    success "工具链就绪 (go ${installed}, node ${node_ver}, pnpm ${pnpm_ver})"
}

update_source() {
    CURRENT_STAGE="更新源码"
    step_banner "更新源码"

    if [[ "$DRY_RUN" != true && -n "$NEW_FULL_COMMIT" ]]; then
        local fetched_head
        fetched_head="$(sudo -u "$APP_USER" git -C "$APP_SRC" rev-parse FETCH_HEAD 2>/dev/null || true)"
        [[ "$fetched_head" == "$NEW_FULL_COMMIT" ]] \
            || die "FETCH_HEAD (${fetched_head:-无}) 与已解析目标 (${NEW_FULL_COMMIT}) 不一致，中止更新"
    fi

    # reset --hard 而非 clone：APP_SRC/data 是运行时数据目录
    # （systemd ReadWritePaths 与报告输出都指向这里），任何 clean 类操作都会把它清空
    run sudo -u "$APP_USER" git -C "$APP_SRC" reset --hard FETCH_HEAD \
        || die "源码更新失败（git reset），数据库未受影响，可安全重试"
    if [[ "$DRY_RUN" != true ]]; then
        SOURCE_UPDATED=true
    fi

    run sudo -u "$APP_USER" mkdir -p "$APP_SRC/data/reports/monitoring" \
        || rollback_before_swap "创建运行时数据目录失败，已还原源码"
    run sudo -u "$APP_USER" git -C "$APP_SRC" log --oneline -1 \
        || rollback_before_swap "读取新提交日志失败，已还原源码"
}

rollback_before_swap() {
    local reason="$1"
    warn "构建或准备阶段失败，正在清理临时产物并还原源码……"
    sudo -u "$APP_USER" rm -f "$STAGE_BIN" "$SEED_STAGE_BIN" 2>/dev/null || true

    if [[ "$FRONTEND_BACKED_UP" == true && -d "$FRONTEND_NEXT_PREV" ]]; then
        sudo -u "$APP_USER" rm -rf "$FRONTEND_NEXT_DIR" 2>/dev/null || true
        sudo -u "$APP_USER" mv -f "$FRONTEND_NEXT_PREV" "$FRONTEND_NEXT_DIR" 2>/dev/null \
            || warn "还原旧版 .next 目录失败，请手动检查 ${FRONTEND_NEXT_PREV}"
        warn "已还原旧版前端构建产物 (.next)"
    elif [[ "$FRONTEND_BUILT" == true && "$FRONTEND_BACKED_UP" != true ]]; then
        sudo -u "$APP_USER" rm -rf "$FRONTEND_NEXT_DIR" 2>/dev/null || true
    fi

    if [[ "$SOURCE_UPDATED" == true && -n "$OLD_FULL_COMMIT" ]]; then
        sudo -u "$APP_USER" git -C "$APP_SRC" reset --hard "$OLD_FULL_COMMIT" >/dev/null 2>&1 \
            || warn "源码回退至 ${OLD_COMMIT} 失败，请手动处理"
        warn "已还原源码至 ${OLD_COMMIT}"
    fi

    if [[ "$LOCKFILE_CHANGED" == true && "$FRONTEND_BUILT" == true ]]; then
        (
            cd "${APP_SRC}/frontend" || exit 1
            with_timeout "$CMD_TIMEOUT" sudo -u "$APP_USER" env HOME="$APP_ROOT" npm_config_registry="$NPM_REGISTRY" \
                pnpm --dir "${APP_SRC}/frontend" install --frozen-lockfile --prefer-offline >/dev/null 2>&1
        ) || warn "回滚还原前端依赖失败，请手动检查 node_modules"
    fi

    if [[ "$FRONTEND_BACKED_UP" == true ]]; then
        systemctl restart "$FRONTEND_UNIT" 2>/dev/null \
            || warn "回滚后重启 ${FRONTEND_UNIT} 失败，请手动排查"
    fi

    die "$reason"
}

build_backend() {
    CURRENT_STAGE="构建后端"
    step_banner "构建后端 ${NEW_VERSION}"

    local t0=$SECONDS
    local ldflags="-s -w -X ${GO_CONFIG_PKG}.buildInjectedVersion=${NEW_VERSION}"
    local go_path="/usr/local/go/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"

    # 版本注入与 build-release.sh 同一机制：ldflags -X 覆盖 config 包默认值，
    # /health 返回的 version 随之变为真实发布版本。
    # 仅编译至暂存文件 STAGE_BIN，待前后端全部构建成功后再原子替换。
    heartbeat_start "后端编译"
    local build_rc=0
    run_build_cmd sudo -u "$APP_USER" env \
        "HOME=${APP_ROOT}" \
        "GOCACHE=${APP_ROOT}/.cache/go-build" \
        "GOMODCACHE=${APP_ROOT}/.cache/go-mod" \
        "GOPROXY=${GOPROXY_URL}" \
        "PATH=${go_path}" \
        "CGO_ENABLED=0" \
        "$GO_BIN" -C "${APP_SRC}/backend-go" build -trimpath \
        "-ldflags=${ldflags}" \
        -o "$STAGE_BIN" ./cmd/api || build_rc=$?
    heartbeat_stop
    [[ $build_rc -eq 0 ]] || rollback_before_swap "后端构建失败（已还原源码，旧版服务仍在运行，未受影响）"

    run sudo -u "$APP_USER" chmod 755 "$STAGE_BIN" \
        || rollback_before_swap "设置后端暂存产物权限失败"

    if [[ -d "${APP_SRC}/backend-go/cmd/seed" ]]; then
        local seed_rc=0
        run_build_cmd sudo -u "$APP_USER" env \
            "HOME=${APP_ROOT}" \
            "GOCACHE=${APP_ROOT}/.cache/go-build" \
            "GOMODCACHE=${APP_ROOT}/.cache/go-mod" \
            "GOPROXY=${GOPROXY_URL}" \
            "PATH=${go_path}" \
            "CGO_ENABLED=0" \
            "$GO_BIN" -C "${APP_SRC}/backend-go" build -trimpath \
            "-ldflags=${ldflags}" \
            -o "$SEED_STAGE_BIN" ./cmd/seed || seed_rc=$?
        [[ $seed_rc -eq 0 ]] || rollback_before_swap "后端 seed 工具构建失败（已还原源码，旧版服务仍在运行，未受影响）"
        run sudo -u "$APP_USER" chmod 755 "$SEED_STAGE_BIN" \
            || rollback_before_swap "设置 seed 暂存产物权限失败"
    fi

    success "后端暂存构建完成: ${STAGE_BIN}（用时 $(fmt_dur $(( SECONDS - t0 ))))"
}

build_frontend() {
    CURRENT_STAGE="构建前端"
    step_banner "构建前端 ${NEW_VERSION}"

    local t0=$SECONDS
    if [[ "$DRY_RUN" != true && -d "$FRONTEND_NEXT_DIR" ]]; then
        sudo -u "$APP_USER" rm -rf "$FRONTEND_NEXT_PREV" \
            || rollback_before_swap "清理历史前端 .next 备份失败（已还原源码，旧版服务未受影响）"
        sudo -u "$APP_USER" cp -a "$FRONTEND_NEXT_DIR" "$FRONTEND_NEXT_PREV" \
            || rollback_before_swap "备份旧版前端 .next 产物失败（已还原源码，旧版服务未受影响）"
        FRONTEND_BACKED_UP=true
    elif [[ "$DRY_RUN" == true ]]; then
        dim "[dry-run] 备份 ${FRONTEND_NEXT_DIR} → ${FRONTEND_NEXT_PREV}"
    fi

    if [[ "$DRY_RUN" != true ]]; then
        FRONTEND_BUILT=true
    fi

    heartbeat_start "前端依赖安装"
    local install_rc=0
    (
        if [[ "$DRY_RUN" != true ]]; then
            cd "${APP_SRC}/frontend" || exit 1
        fi
        run_build_cmd sudo -u "$APP_USER" env \
            "HOME=${APP_ROOT}" \
            "npm_config_registry=${NPM_REGISTRY}" \
            pnpm --dir "${APP_SRC}/frontend" install --frozen-lockfile --prefer-offline
    ) || install_rc=$?
    heartbeat_stop
    [[ $install_rc -eq 0 ]] || rollback_before_swap "前端依赖安装失败（已还原源码与旧版 .next 产物，旧版服务仍在运行，未受影响）"

    heartbeat_start "前端 Next.js 构建"
    local build_rc=0
    (
        if [[ "$DRY_RUN" != true ]]; then
            cd "${APP_SRC}/frontend" || exit 1
        fi
        run_build_cmd sudo -u "$APP_USER" env \
            "HOME=${APP_ROOT}" \
            "npm_config_registry=${NPM_REGISTRY}" \
            "NODE_OPTIONS=--max-old-space-size=${BUILD_MEM_MB}" \
            "NEXT_TELEMETRY_DISABLED=1" \
            "NEXT_PUBLIC_APP_VERSION=${NEW_VERSION}" \
            pnpm --dir "${APP_SRC}/frontend" run build
    ) || build_rc=$?
    heartbeat_stop
    [[ $build_rc -eq 0 ]] || rollback_before_swap "前端构建失败（已还原源码与旧版 .next 产物，旧版服务未受影响）"

    success "前端构建完成（用时 $(fmt_dur $(( SECONDS - t0 ))))"
}

# 探测（devices/probe.go）经 exec 调系统 ping；Ubuntu 的 ping 无 setuid、仅靠文件能力
# cap_net_raw=ep，而 net.ipv4.ping_group_range 默认关闭。单元 CapabilityBoundingSet 若不含
# CAP_NET_RAW，exec 后 permitted 集合为空；即便放开 bounding，NoNewPrivileges 也会把
# exec 新获得的能力压回父进程集合——两道屏蔽都要靠 Ambient 能力绕过，实测报
# 「ping: socket: Operation not permitted」。
# 判定用 systemctl show 的实际生效值（drop-in 与主单元任一携带都算已修），不 grep 单元文本。
ensure_backend_unit_caps() {
    step_banner "校验后端单元能力"

    local ambient
    ambient="$(systemctl show "$BACKEND_UNIT" -p AmbientCapabilities --value 2>/dev/null || true)"
    if [[ "${ambient,,}" == *cap_net_raw* ]]; then
        success "后端单元已持有 cap_net_raw（探测 ping 可用）"
        return 0
    fi

    warn "后端单元缺少 cap_net_raw：服务进程无法执行 ping，设备探测 ICMP 必然判离线"
    info "→ 写入 drop-in ${BACKEND_UNIT_DROPIN}（不改动 deploy 渲染的主单元）"
    if [[ "$DRY_RUN" == true ]]; then
        dim "[dry-run] mkdir -p ${BACKEND_UNIT_DROPIN_DIR} && 写入 AmbientCapabilities/CapabilityBoundingSet 含 CAP_NET_RAW"
        dim "[dry-run] systemctl daemon-reload"
        return 0
    fi

    mkdir -p "$BACKEND_UNIT_DROPIN_DIR" || return 1
    if ! cat >"$BACKEND_UNIT_DROPIN" <<'DROPIN'
[Service]
# 由 upgrade-ubuntu.sh 写入：探测经 exec 调系统 ping，Ubuntu 的 ping 仅靠 cap_net_raw
# 文件能力，NoNewPrivileges + 受限 CapabilityBoundingSet 会将其屏蔽。两项与主单元合并生效。
AmbientCapabilities=CAP_NET_BIND_SERVICE CAP_NET_RAW
CapabilityBoundingSet=CAP_NET_BIND_SERVICE CAP_NET_RAW
DROPIN
    then
        rm -f "$BACKEND_UNIT_DROPIN" 2>/dev/null || true
        return 1
    fi
    if ! run systemctl daemon-reload; then
        rm -f "$BACKEND_UNIT_DROPIN" 2>/dev/null || true
        return 1
    fi
    CAPS_DROPIN_CREATED=true
    success "已补齐 CAP_NET_RAW（随后的重启即生效）"
}

rollback_and_die() {
    local reason="${1:-后端健康检查未通过，请查看 journalctl -u ${BACKEND_UNIT} -n 100}"
    error "升级验证失败（${reason}），正在执行全量回滚……"

    if command -v journalctl >/dev/null 2>&1; then
        warn "最近后端日志（${BACKEND_UNIT}）："
        journalctl -u "$BACKEND_UNIT" -n 30 --no-pager >&2 2>/dev/null || true
    fi

    if [[ "$CAPS_DROPIN_CREATED" == true && -f "$BACKEND_UNIT_DROPIN" ]]; then
        rm -f "$BACKEND_UNIT_DROPIN" 2>/dev/null || true
        systemctl daemon-reload 2>/dev/null || true
        warn "已撤回本次新增的 systemd drop-in (${BACKEND_UNIT_DROPIN})"
    fi

    if [[ "$BIN_SWAPPED" == true && -f "$PREV_BIN" ]]; then
        sudo -u "$APP_USER" mv -f "$PREV_BIN" "${APP_BIN}/inspect-api" \
            || warn "恢复旧版后端二进制失败，请手动检查 ${PREV_BIN}"
        sudo -u "$APP_USER" chmod 755 "${APP_BIN}/inspect-api" \
            || warn "设置旧版后端二进制权限失败"
        warn "已恢复旧版后端二进制（版本 ${OLD_VERSION}）"
    fi

    if [[ "$SEED_SWAPPED" == true && -f "$SEED_PREV_BIN" ]]; then
        sudo -u "$APP_USER" mv -f "$SEED_PREV_BIN" "$SEED_BIN" \
            || warn "恢复旧版 inspect-seed 失败"
        sudo -u "$APP_USER" chmod 755 "$SEED_BIN" \
            || warn "设置旧版 inspect-seed 权限失败"
        warn "已恢复旧版 inspect-seed 二进制"
    fi

    if [[ "$FRONTEND_BACKED_UP" == true && -d "$FRONTEND_NEXT_PREV" ]]; then
        sudo -u "$APP_USER" rm -rf "$FRONTEND_NEXT_DIR" 2>/dev/null || true
        sudo -u "$APP_USER" mv -f "$FRONTEND_NEXT_PREV" "$FRONTEND_NEXT_DIR" \
            || warn "恢复旧版 .next 失败，请手动检查 ${FRONTEND_NEXT_PREV}"
        warn "已恢复旧版前端构建产物 (.next)"
    fi

    if [[ "$SOURCE_UPDATED" == true && -n "$OLD_FULL_COMMIT" ]]; then
        sudo -u "$APP_USER" git -C "$APP_SRC" reset --hard "$OLD_FULL_COMMIT" >/dev/null 2>&1 \
            || warn "恢复源码至 ${OLD_COMMIT} 失败"
        warn "已恢复源码至 ${OLD_COMMIT}"
    fi

    if [[ "$LOCKFILE_CHANGED" == true && "$FRONTEND_BUILT" == true ]]; then
        (
            cd "${APP_SRC}/frontend" || exit 1
            with_timeout "$CMD_TIMEOUT" sudo -u "$APP_USER" env HOME="$APP_ROOT" npm_config_registry="$NPM_REGISTRY" \
                pnpm --dir "${APP_SRC}/frontend" install --frozen-lockfile --prefer-offline >/dev/null 2>&1
        ) || warn "回滚还原前端依赖失败，请手动检查 node_modules"
    fi

    systemctl restart "$BACKEND_UNIT" 2>/dev/null || warn "回滚后重启 ${BACKEND_UNIT} 失败"
    if [[ "$FRONTEND_RESTARTED" == true || "$FRONTEND_BACKED_UP" == true ]]; then
        systemctl restart "$FRONTEND_UNIT" 2>/dev/null || warn "回滚后重启 ${FRONTEND_UNIT} 失败"
    fi

    local restored=false i
    for i in $(seq 1 10); do
        if curl -fsS --max-time 2 "http://127.0.0.1:${BACKEND_PORT}/health" >/dev/null 2>&1; then
            restored=true
            break
        fi
        sleep 2
    done
    if [[ "$restored" == true ]]; then
        warn "回滚后后端服务已恢复响应（运行版本: $(running_version)）"
    else
        error "回滚后后端服务仍未就绪，请立即排查: journalctl -u ${BACKEND_UNIT} -n 100"
    fi

    die "升级失败：${reason}"
}

prune_old_backups() {
    [[ "$DRY_RUN" == true || "$SKIP_BACKUP" == true ]] && return 0
    is_non_negative_int "$BACKUP_KEEP" || return 0
    [[ "$BACKUP_KEEP" -gt 0 && -d "$BACKUP_DIR" ]] || return 0

    local backups=() old_file removed=0
    mapfile -t backups < <(ls -1t "${BACKUP_DIR}"/inspect-pre-upgrade-*.dump 2>/dev/null || true)
    if [[ ${#backups[@]} -gt "$BACKUP_KEEP" ]]; then
        for old_file in "${backups[@]:$BACKUP_KEEP}"; do
            if sudo -u "$APP_USER" rm -f "$old_file" 2>/dev/null; then
                removed=$(( removed + 1 ))
            else
                warn "清理过期备份失败: ${old_file}"
            fi
        done
        if [[ $removed -gt 0 ]]; then
            dim "  已清理 ${removed} 份过期备份（保留最新 ${BACKUP_KEEP} 份）"
        fi
    fi
}

restart_and_verify() {
    CURRENT_STAGE="切换产物并重启验证"
    step_banner "切换产物并重启验证"

    run sudo -u "$APP_USER" cp --remove-destination -f "$APP_BIN/inspect-api" "$PREV_BIN" \
        || rollback_before_swap "备份旧版后端二进制失败，尚未切换运行文件"
    run sudo -u "$APP_USER" mv -f "$STAGE_BIN" "$APP_BIN/inspect-api" \
        || rollback_before_swap "替换新版后端二进制失败"
    if [[ "$DRY_RUN" != true ]]; then
        BIN_SWAPPED=true
    fi

    if [[ "$DRY_RUN" != true && -f "$SEED_STAGE_BIN" ]]; then
        if [[ -f "$SEED_BIN" ]]; then
            sudo -u "$APP_USER" cp --remove-destination -f "$SEED_BIN" "$SEED_PREV_BIN" \
                || rollback_and_die "备份旧版 inspect-seed 失败"
        fi
        sudo -u "$APP_USER" mv -f "$SEED_STAGE_BIN" "$SEED_BIN" \
            || rollback_and_die "替换新版 inspect-seed 失败"
        SEED_SWAPPED=true
    fi

    info "→ 重启后端服务 (${BACKEND_UNIT})"
    run systemctl restart "$BACKEND_UNIT" \
        || rollback_and_die "systemctl restart ${BACKEND_UNIT} 执行失败"

    info "  等待后端就绪（最多 60 秒）"
    local ok=false i health_body=""
    if [[ "$DRY_RUN" != true ]]; then
        for i in $(seq 1 30); do
            if health_body="$(curl -fsS --max-time 3 "http://127.0.0.1:${BACKEND_PORT}/health" 2>/dev/null)"; then
                ok=true; break
            fi
            sleep 2
        done
        [[ "$ok" == true ]] || rollback_and_die "后端 60 秒内未就绪"
    else
        dim "[dry-run] 跳过后端健康检查"
    fi

    # 版本断言：/health 的 version 必须等于目标版本号。这是「升级成功」的
    # 硬证据——进程活着不代表跑的是新版本（旧二进制残留、启动失败被
    # Restart=always 掩盖等形态都靠这一步识别）。
    if [[ "$DRY_RUN" != true ]]; then
        local live
        live="$(extract_version_from_json "$health_body")"
        [[ -n "$live" ]] || live="$(running_version)"
        [[ "$live" == "$NEW_VERSION" ]] || rollback_and_die "运行版本 (${live:-未知}) ≠ 目标版本 (${NEW_VERSION})"
        success "运行版本已确认为 ${NEW_VERSION}"
    fi

    info "→ 后端验证通过，重启前端服务 (${FRONTEND_UNIT})"
    run systemctl restart "$FRONTEND_UNIT" \
        || warn "systemctl restart ${FRONTEND_UNIT} 失败，请查看 journalctl -u ${FRONTEND_UNIT}"
    if [[ "$DRY_RUN" != true ]]; then
        FRONTEND_RESTARTED=true
        ok=false
        for i in $(seq 1 30); do
            if curl -fsS --max-time 3 -o /dev/null "http://127.0.0.1:${FRONTEND_PORT}" 2>/dev/null; then
                ok=true; break
            fi
            sleep 2
        done
        if [[ "$ok" == true ]]; then
            success "前端服务已就绪"
        else
            warn "前端未在 60 秒内就绪，最近日志如下："
            journalctl -u "$FRONTEND_UNIT" -n 20 --no-pager >&2 2>/dev/null || true
        fi

        if [[ "$FRONTEND_BACKED_UP" == true && -d "$FRONTEND_NEXT_PREV" ]]; then
            sudo -u "$APP_USER" rm -rf "$FRONTEND_NEXT_PREV" 2>/dev/null || true
        fi
        prune_old_backups
    else
        dim "[dry-run] 跳过前端健康检查与备份清理"
    fi
}

final_banner() {
    echo
    local elapsed=""
    if [[ "$UPGRADE_START_TS" -gt 0 ]]; then
        elapsed="（总用时 $(fmt_dur $(( SECONDS - UPGRADE_START_TS )))）"
    fi

    if [[ "$DRY_RUN" == true ]]; then
        color "33" "==========================================================="
        warn "预演完成（--dry-run），未做任何实际改动${elapsed}"
        color "33" "==========================================================="
    else
        color "32" "==========================================================="
        success "升级完成: ${OLD_VERSION} (${OLD_COMMIT}) → ${NEW_VERSION} (${NEW_COMMIT})${elapsed}"
        color "32" "==========================================================="
        dim "  数据库备份: ${BACKUP_FILE:-（--skip-backup 未备份）}"
        dim "  旧版后端二进制保留于 ${PREV_BIN}（确认稳定后可删除）"
        dim "  回退到本版之前: 还原 ${PREV_BIN}、git reset --hard ${OLD_COMMIT} 并用数据库备份恢复"
    fi
}

usage() {
    cat <<'USAGE'
企业级网络设备巡检系统 - Ubuntu 原生部署升级脚本

用法: sudo ./scripts/upgrade-ubuntu.sh [选项]

流程: 并发锁与磁盘检查 → 探测当前版本 → 拉取目标版本 → 目标工具链校验 →
      升级前数据库备份与归档校验 → 更新源码 → 暂存编译后端与构建前端 →
      校验后端单元能力（缺 CAP_NET_RAW 则写 drop-in 补齐）→ 原子切换 →
      分步重启与 /health 版本断言；失败时自动全量回滚代码/产物/二进制。

选项:
  --version <ref>     升级目标：分支 / tag / commit（默认 main 最新）
  --gh-proxy <url>    GitHub 镜像前缀（默认 https://ghfast.top/，传 '' 则仅直连）
  --build-mem <MB>    前端构建 Node 堆内存上限（默认 4096）
  --backup-keep <N>   升级成功后保留最新 N 份升级前备份（默认 0 不自动清理）
  --force             目标与当前一致时仍强制重建
  --skip-backup       跳过升级前数据库备份（不建议在生产环境使用）
  --dry-run           仅打印将要执行的操作，不做任何改动
  --yes, -y           跳过交互确认
  --help, -h          显示本帮助

环境变量（与 deploy-ubuntu.sh 同名同义）:
  GOPROXY_URL / NPM_REGISTRY / BUILD_MEM_MB / GH_PROXY / FETCH_TIMEOUT / FETCH_RETRIES
  CMD_TIMEOUT / BUILD_TIMEOUT / BACKUP_KEEP / BACKEND_PORT / FRONTEND_PORT

说明:
  - 仅适用于已按 deploy-ubuntu.sh 完成部署的机器；不安装/升级 Go、Node 等依赖，
    目标版本要求更高工具链时会在构建前明确报错
  - 数据库结构变更由后端启动迁移（DB_AUTO_MIGRATE）自动完成；
    .env 与 credentials.txt 全程保留不动
  - 跨多个版本升级前请先阅读发布说明：迁移只增不减，降级需用备份恢复数据库
USAGE
}

parse_args() {
    while [[ $# -gt 0 ]]; do
        case "$1" in
            --version)     TARGET_REF="${2:-}"; [[ -n "$TARGET_REF" ]] || die "--version 需要一个分支/tag/commit 参数"; shift 2 ;;
            --gh-proxy)    [[ $# -ge 2 ]] || die "--gh-proxy 需要一个参数（传 '' 表示直连）"; GH_PROXY="$2"; shift 2 ;;
            --build-mem)   BUILD_MEM_MB="${2:-}"; [[ -n "$BUILD_MEM_MB" ]] || die "--build-mem 需要一个正整数参数"; shift 2 ;;
            --backup-keep) BACKUP_KEEP="${2:-}"; [[ -n "$BACKUP_KEEP" ]] || die "--backup-keep 需要一个非负整数参数"; shift 2 ;;
            --force)       FORCE=true; shift ;;
            --skip-backup) SKIP_BACKUP=true; shift ;;
            --dry-run)     DRY_RUN=true; shift ;;
            --yes|-y)      ASSUME_YES=true; shift ;;
            --help|-h)     HELP=true; shift ;;
            *) die "未知参数: $1（使用 --help 查看用法）" ;;
        esac
    done
}

main() {
    UPGRADE_START_TS=$SECONDS
    trap cleanup EXIT
    trap on_interrupt INT TERM

    parse_args "$@"
    if [[ "$HELP" == true ]]; then usage; exit 0; fi

    preflight

    step_banner "巡检系统升级"
    info "目标:   ${TARGET_REF}"
    if [[ "$DRY_RUN" == true ]]; then info "模式:   预演（不做任何改动）"; fi
    if [[ "$SKIP_BACKUP" == true ]]; then warn "备份:   已跳过（--skip-backup）"; fi

    probe_current
    resolve_target
    check_toolchain

    confirm "确认升级到 ${NEW_VERSION} (${NEW_COMMIT})？" || die "用户取消"

    backup_database
    update_source
    build_backend
    build_frontend
    ensure_backend_unit_caps || rollback_before_swap "更新后端 systemd 单元能力失败，已回滚源码与前端产物"
    restart_and_verify
    final_banner
}

# 非交互环境（CI/管道）必须显式 -y / --dry-run / --help，避免 confirm 的 read
# 阻塞或误读输入。逐参数精确匹配而非 *-y* 通配，防止参数值撞上子串。
need_tty=true
for arg in "$@"; do
    case "$arg" in
        -y|--yes|--dry-run|-h|--help) need_tty=false ;;
    esac
done
if [[ ! -t 0 && "$need_tty" == true ]]; then
    echo "非交互环境请显式使用 --yes（或 --dry-run）执行" >&2
    exit 1
fi

main "$@"
