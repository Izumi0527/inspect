#!/usr/bin/env bash
# Inspect 生产环境磁盘空间占用与快速增长只读排查脚本（适配 Ubuntu 24.04 原生与 Docker 部署）
set -Eeuo pipefail

readonly DEFAULT_TOP=20 DEFAULT_MIN_SIZE="50M" DEFAULT_RECENT_HOURS=24 DEFAULT_RECENT_MIN_SIZE="10M"
readonly DEFAULT_SCAN_ROOT="/" DEFAULT_APP_ROOT="/opt/inspect" DEFAULT_WATCH_SEC=0
readonly DEFAULT_DB_NAME="inspect_system" PG_HOST_DIR="/var/lib/postgresql"
readonly PG_CONTAINER="inspect-postgres-prod" PG_STMT_TIMEOUT_MS=10000

TOP_N="$DEFAULT_TOP" MIN_SIZE="$DEFAULT_MIN_SIZE" RECENT_HOURS="$DEFAULT_RECENT_HOURS"
RECENT_MIN_SIZE="$DEFAULT_RECENT_MIN_SIZE" SCAN_ROOT="$DEFAULT_SCAN_ROOT" APP_ROOT="$DEFAULT_APP_ROOT"
WATCH_SEC="$DEFAULT_WATCH_SEC" SKIP_DB=false NO_COLOR=false OUTPUT_FILE=""
C_BOLD="" C_CYAN="" C_YELLOW="" C_GREEN="" C_RESET="" PG_ERR_TMP=""

cleanup_tmp() { [[ -n "${PG_ERR_TMP:-}" ]] && rm -f -- "$PG_ERR_TMP" || true; }
trap cleanup_tmp EXIT
trap 'cleanup_tmp; exit 130' INT
trap 'cleanup_tmp; exit 143' TERM

init_colors() {
    [[ "$NO_COLOR" == true || ! -t 1 ]] && return 0
    C_BOLD=$'\033[1m' C_CYAN=$'\033[36m' C_YELLOW=$'\033[33m' C_GREEN=$'\033[32m' C_RESET=$'\033[0m'
}

die() { printf '错误: %s\n' "$*" >&2; exit 1; }
section() { printf '\n%s=== %s ===%s\n' "${C_BOLD}${C_CYAN}" "$1" "${C_RESET}"; }
warn_msg() { printf '%s[提示]%s %s\n' "${C_YELLOW}" "${C_RESET}" "$1"; }
safe_path() { [[ "$1" == -* ]] && printf './%s\n' "$1" || printf '%s\n' "$1"; }
is_int_range() { [[ "$1" =~ ^[0-9]+$ ]] && (( 10#"$1" >= 10#"$2" && 10#"$1" <= 10#"$3" )); }
is_size_spec() { [[ "$1" =~ ^[0-9]+[ckMG]$ ]] && (( 10#"${1%[ckMG]}" > 0 )); }

usage() {
    cat <<EOF
用法: $(basename -- "$0") [选项]
纯只读排查磁盘空间占用、近期大文件增长、幽灵文件、Inspect 目录与 PostgreSQL/TimescaleDB 存储状态。

选项:
  --top <N>              Top N 列表条数（默认 ${DEFAULT_TOP}，范围 1..200）
  --min-size <SPEC>      大文件最小阈值，如 50M / 100M / 1G（默认 ${DEFAULT_MIN_SIZE}）
  --recent-hours <N>     最近修改窗口小时数（默认 ${DEFAULT_RECENT_HOURS}，范围 1..720）
  --recent-min-size <S>  最近修改大文件最小阈值（默认 ${DEFAULT_RECENT_MIN_SIZE}）
  --root <DIR>           文件系统扫描根目录（默认 ${DEFAULT_SCAN_ROOT}）
  --app-root <DIR>       Inspect 部署根目录（默认 ${DEFAULT_APP_ROOT}）
  --watch <SEC>          实时增长采样秒数（默认 ${DEFAULT_WATCH_SEC}，范围 1..300）
  --no-db                跳过 PostgreSQL / TimescaleDB 查询
  --no-color             关闭 ANSI 颜色输出
  --output <FILE>        将报告同时保存到指定路径（拒绝符号链接）
  -h, --help             显示帮助信息

示例:
  sudo bash $0 --top 30 --min-size 100M --recent-hours 6 --watch 10
  bash $0 --root /data --app-root /opt/inspect --no-db --output /tmp/disk.txt
EOF
}

parse_args() {
    while [[ $# -gt 0 ]]; do
        case "$1" in
            --top) [[ $# -ge 2 ]] || die "--top 需要参数"; TOP_N="$2"; shift 2 ;;
            --min-size) [[ $# -ge 2 ]] || die "--min-size 需要参数"; MIN_SIZE="$2"; shift 2 ;;
            --recent-hours) [[ $# -ge 2 ]] || die "--recent-hours 需要参数"; RECENT_HOURS="$2"; shift 2 ;;
            --recent-min-size) [[ $# -ge 2 ]] || die "--recent-min-size 需要参数"; RECENT_MIN_SIZE="$2"; shift 2 ;;
            --root) [[ $# -ge 2 ]] || die "--root 需要参数"; SCAN_ROOT="$2"; shift 2 ;;
            --app-root) [[ $# -ge 2 ]] || die "--app-root 需要参数"; APP_ROOT="$2"; shift 2 ;;
            --watch) [[ $# -ge 2 ]] || die "--watch 需要参数"; WATCH_SEC="$2"; shift 2 ;;
            --no-db) SKIP_DB=true; shift ;;
            --no-color) NO_COLOR=true; shift ;;
            --output) [[ $# -ge 2 ]] || die "--output 需要参数"; OUTPUT_FILE="$2"; shift 2 ;;
            -h|--help) usage; exit 0 ;;
            *) die "未知参数: $1（使用 --help 查看用法）" ;;
        esac
    done
    is_int_range "$TOP_N" 1 200 || die "--top 必须为 1..200 的整数: $TOP_N"
    is_size_spec "$MIN_SIZE" || die "--min-size 格式非法（如 50M、1G）: $MIN_SIZE"
    is_int_range "$RECENT_HOURS" 1 720 || die "--recent-hours 必须为 1..720 的整数: $RECENT_HOURS"
    is_size_spec "$RECENT_MIN_SIZE" || die "--recent-min-size 格式非法: $RECENT_MIN_SIZE"
    [[ -n "$SCAN_ROOT" && -d "$(safe_path "$SCAN_ROOT")" ]] || die "--root 目录不存在: $SCAN_ROOT"
    is_int_range "$WATCH_SEC" 0 300 || die "--watch 必须为 0..300 的整数: $WATCH_SEC"
    TOP_N=$((10#$TOP_N)); RECENT_HOURS=$((10#$RECENT_HOURS)); WATCH_SEC=$((10#$WATCH_SEC))
    SCAN_ROOT="$(safe_path "$SCAN_ROOT")"; [[ -n "$APP_ROOT" ]] && APP_ROOT="$(safe_path "$APP_ROOT")"
    if [[ -n "$OUTPUT_FILE" ]]; then
        [[ -L "$OUTPUT_FILE" ]] && die "--output 拒绝写入符号链接: $OUTPUT_FILE"
        [[ -d "$OUTPUT_FILE" ]] && die "--output 不能为目录: $OUTPUT_FILE"
        [[ -d "$(dirname -- "$OUTPUT_FILE")" ]] || die "--output 父目录不存在: $OUTPUT_FILE"
    fi
}

format_file_list() {
    local limit="$1"
    awk -v RS='\0' -v FS='\t' -v top="$limit" '
        function human(b,   u, i) {
            split("B K M G T", u, " "); i = 1
            while (b >= 1024 && i < 5) { b /= 1024; i++ }
            return (i == 1) ? sprintf("%dB", b) : sprintf("%.1f%s", b, u[i])
        }
        NF >= 3 {
            path = $0; sub(/^[^\t]*\t[^\t]*\t/, "", path); gsub(/\n/, "\\n", path)
            printf "  %-9s  %-16s  %s\n", human($1), $2, path
            if (++n >= top) exit
        }
    '
}

show_system_overview() {
    section "1. 系统与文件系统概览"
    printf '主机: %s | 时间: %s | 扫描根: %s\n' \
        "$(hostname 2>/dev/null || echo unknown)" "$(date '+%Y-%m-%d %H:%M:%S %Z')" "$SCAN_ROOT"
    if [[ "${EUID:-$(id -u)}" -ne 0 ]]; then
        warn_msg "当前非 root 用户，部分系统目录、/proc/*/fd 或 PostgreSQL 查询可能受限，建议使用 sudo 运行"
    fi
    printf '\n[磁盘空间 df -hT]\n'
    df -hT 2>/dev/null || df -h 2>/dev/null || warn_msg "df 执行失败"
    printf '\n[Inode 使用率 df -i]\n'
    df -i 2>/dev/null || warn_msg "df -i 执行失败"
}

show_dir_usage() {
    section "2. 一级目录与热点子目录占用"
    printf '[%s 下同文件系统一级目录 Top %s]\n' "$SCAN_ROOT" "$TOP_N"
    du -x -h --max-depth=1 -- "$SCAN_ROOT" 2>/dev/null | sort -hr | head -n "$TOP_N" || true
    [[ "$SCAN_ROOT" == "/" ]] || return 0
    local hot_dirs=() d
    for d in /var /opt /usr /home /tmp; do [[ -d "$d" ]] && hot_dirs+=("$d"); done
    if [[ ${#hot_dirs[@]} -gt 0 ]]; then
        printf '\n[系统热点目录深度 2~3 Top %s]\n' "$TOP_N"
        du -x -h --max-depth=3 -- "${hot_dirs[@]}" 2>/dev/null | sort -hr | head -n "$TOP_N" || true
    fi
}

find_large_files() {
    local title="$1" size_spec="$2" mmin_val="${3:-}"
    section "$title"
    local find_args=("$SCAN_ROOT" -xdev -type f)
    [[ -n "$mmin_val" ]] && find_args+=(-mmin "-${mmin_val}")
    find_args+=(-size "+${size_spec}" -printf '%s\t%TY-%Tm-%Td %TH:%TM\t%p\0')
    local out
    out="$(find "${find_args[@]}" 2>/dev/null | sort -z -rn -k1,1 | format_file_list "$TOP_N" || true)"
    [[ -n "$out" ]] && printf '%s\n' "$out" || printf '  （未命中符合条件的文件）\n'
}

show_deleted_open_files() {
    section "5. 已删除但仍被进程占用的幽灵文件"
    if command -v lsof >/dev/null 2>&1; then
        local out
        out="$(lsof -b +L1 2>/dev/null | head -n "$((TOP_N + 1))" || true)"
        [[ -n "$out" ]] && printf '%s\n' "$out" || printf '  （未发现链接数为 0 的已打开文件）\n'
        return 0
    fi
    local count=0 fd target pid comm
    for fd in /proc/[0-9]*/fd/*; do
        [[ -L "$fd" ]] || continue
        target="$(readlink -- "$fd" 2>/dev/null || true)"
        [[ "$target" == *" (deleted)"* ]] || continue
        pid="${fd#/proc/}"; pid="${pid%%/*}"
        comm="$(tr -d '\0' <"/proc/${pid}/comm" 2>/dev/null || echo unknown)"
        printf '  PID %-7s (%-16s) -> %s\n' "$pid" "$comm" "$target"
        count=$((count + 1)); (( count >= TOP_N )) && break
    done
    (( count == 0 )) && printf '  （未发现可见的已删除打开句柄；若非 root 请使用 sudo）\n'
    return 0
}

show_inspect_and_common() {
    section "6. Inspect 与常见系统膨胀源排查"
    printf '[Inspect 目录占用: %s]\n' "$APP_ROOT"
    if [[ -d "$APP_ROOT" ]]; then
        local sub
        for sub in logs logs/backend logs/nginx backups backups/postgres data data/reports releases config; do
            [[ -d "${APP_ROOT}/${sub}" ]] && du -sh -- "${APP_ROOT}/${sub}" 2>/dev/null || true
        done
        if [[ -d "${APP_ROOT}/backups" ]]; then
            printf '\n[backups/ 下最大文件 Top 10]\n'
            find "${APP_ROOT}/backups" -type f -printf '%s\t%TY-%Tm-%Td %TH:%TM\t%p\0' 2>/dev/null \
                | sort -z -rn -k1,1 | format_file_list 10 || true
        fi
    else
        printf '  （未检测到 %s）\n' "$APP_ROOT"
    fi
    printf '\n[系统常见膨胀源]\n'
    command -v journalctl >/dev/null 2>&1 && journalctl --disk-usage 2>/dev/null || true
    [[ -d /var/log ]] && du -x -h --max-depth=1 -- /var/log 2>/dev/null | sort -hr | head -n 10 || true
    local p
    for p in /var/lib/redis /var/lib/redis/appendonly.aof /var/lib/redis/dump.rdb /var/cache/apt /var/lib/snapd; do
        [[ -e "$p" ]] && du -sh -- "$p" 2>/dev/null || true
    done
    if command -v docker >/dev/null 2>&1; then
        printf '\n[Docker 空间占用]\n'
        docker system df 2>/dev/null || warn_msg "docker system df 执行失败（可能无权限或 daemon 未运行）"
    fi
}

resolve_pg_db_name() {
    local f db_name="" url=""
    for f in "${APP_ROOT}/config/.env" "${APP_ROOT}/.env"; do
        [[ -r "$f" ]] || continue
        db_name="$(grep -E '^[[:space:]]*POSTGRES_DB=' "$f" 2>/dev/null \
            | tail -n 1 | sed -E "s/^[^=]+=//; s/^[[:space:]]*['\"]?//; s/['\"]?[[:space:]]*$//; s/\r$//" || true)"
        if [[ -z "$db_name" ]]; then
            url="$(grep -E '^[[:space:]]*DATABASE_URL=' "$f" 2>/dev/null \
                | tail -n 1 | sed -E "s/^[^=]+=//; s/^[[:space:]]*['\"]?//; s/['\"]?[[:space:]]*$//; s/\r$//" || true)"
            db_name="$(printf '%s' "$url" | sed -E 's#^[^/]+//[^/]+/##; s#\?.*$##')"
        fi
        [[ "$db_name" =~ ^[A-Za-z0-9_]+$ ]] && { printf '%s\n' "$db_name"; return 0; }
    done
    printf '%s\n' "$DEFAULT_DB_NAME"
}

run_pg_query() {
    local db="$1" sql="$2" err_file="${3:-/dev/null}"
    local opts="-c default_transaction_read_only=on -c statement_timeout=${PG_STMT_TIMEOUT_MS}"
    local safe_path="/usr/local/sbin:/usr/local/bin:/usr/sbin:/bin:/usr/bin"
    if command -v docker >/dev/null 2>&1 && docker ps --format '{{.Names}}' 2>/dev/null | grep -qx "$PG_CONTAINER"; then
        docker exec -e "PGOPTIONS=${opts}" "$PG_CONTAINER" \
            sh -c 'exec psql -U "${POSTGRES_USER:-inspect_user}" -d "$1" -X --pset=pager=off -c "$2"' _ "$db" "$sql" 2>"$err_file"
        return $?
    fi
    if id postgres >/dev/null 2>&1 && command -v psql >/dev/null 2>&1; then
        if [[ "${EUID:-$(id -u)}" -eq 0 ]]; then
            (
                cd / || exit 1
                if command -v runuser >/dev/null 2>&1; then
                    runuser -u postgres -- env -i "PATH=${safe_path}" "PGOPTIONS=${opts}" psql -d "$db" -X --pset=pager=off -c "$sql"
                elif command -v sudo >/dev/null 2>&1; then
                    sudo -u postgres -- env -i "PATH=${safe_path}" "PGOPTIONS=${opts}" psql -d "$db" -X --pset=pager=off -c "$sql"
                else
                    printf '%s\n' "$sql" | env -i "PATH=${safe_path}" "PGOPTIONS=${opts}" "PGDATABASE=${db}" su -s /bin/sh postgres -c 'exec psql -X --pset=pager=off -f -'
                fi
            ) 2>"$err_file"
        elif [[ "$(id -un 2>/dev/null || true)" == "postgres" ]]; then
            ( cd / && env -i "PATH=${safe_path}" "PGOPTIONS=${opts}" psql -d "$db" -X --pset=pager=off -c "$sql" ) 2>"$err_file"
        elif command -v sudo >/dev/null 2>&1 && sudo -n -u postgres true 2>/dev/null; then
            ( cd / && sudo -n -u postgres -- env -i "PATH=${safe_path}" "PGOPTIONS=${opts}" psql -d "$db" -X --pset=pager=off -c "$sql" ) 2>"$err_file"
        else
            env -i "PATH=${safe_path}" "PGOPTIONS=${opts}" psql -U postgres -d "$db" -X --pset=pager=off -c "$sql" 2>"$err_file"
        fi
        return $?
    fi
    printf '%s\n' "未检测到本机 psql 或 postgres 用户" >"$err_file"
    return 1
}

show_postgres_inspect() {
    section "7. PostgreSQL & TimescaleDB 只读存储排查"
    [[ "$SKIP_DB" == true ]] && { printf '  （已指定 --no-db，跳过数据库排查）\n'; return 0; }
    if [[ -d "$PG_HOST_DIR" ]]; then
        printf '[宿主机 PostgreSQL 目录]\n'
        du -sh -- "$PG_HOST_DIR" 2>/dev/null || true
        find "$PG_HOST_DIR" -maxdepth 3 -type d \( -name base -o -name pg_wal -o -name log \) -exec du -sh -- {} + 2>/dev/null || true
    fi
    local db err_file="" err_hint="" suffix=""
    db="$(resolve_pg_db_name)"
    printf '\n[数据库只读统计 (目标库: %s)]\n' "$db"
    err_file="$(mktemp 2>/dev/null || true)"
    PG_ERR_TMP="$err_file"
    if ! run_pg_query "$db" "SELECT datname, pg_size_pretty(pg_database_size(datname)) AS size FROM pg_database ORDER BY pg_database_size(datname) DESC;" "${err_file:-/dev/null}"; then
        if [[ -n "$err_file" && -r "$err_file" ]]; then
            err_hint="$(awk '{ gsub(/\033\[[0-9;?]*[A-Za-z]/, "") } 1' <"$err_file" 2>/dev/null | tr -d '\000-\010\013-\037\177' | awk 'NF { gsub(/^[[:space:]]+|[[:space:]]+$/, ""); print substr($0, 1, 160); exit }' || true)"
        fi
        cleanup_tmp; PG_ERR_TMP=""
        [[ "${EUID:-$(id -u)}" -ne 0 ]] && suffix="，建议加 sudo 运行"
        warn_msg "未能连接 PostgreSQL（${err_hint:-未运行或权限不足}${suffix}），跳过 SQL 级排查"
        return 0
    fi
    cleanup_tmp; PG_ERR_TMP=""
    run_pg_query "$db" "SELECT relname AS table, pg_size_pretty(pg_total_relation_size(relid)) AS total, pg_size_pretty(pg_relation_size(relid)) AS heap, pg_size_pretty(pg_indexes_size(relid)) AS idx, n_dead_tup, last_autovacuum FROM pg_stat_user_tables ORDER BY pg_total_relation_size(relid) DESC LIMIT 15;" || true
    if run_pg_query "$db" "SELECT 1 FROM pg_extension WHERE extname='timescaledb';" | grep -q '1'; then
        run_pg_query "$db" "SELECT hypertable_name, num_chunks, compression_enabled, pg_size_pretty(hypertable_size(format('%I.%I', hypertable_schema, hypertable_name)::regclass)) AS total_size FROM timescaledb_information.hypertables ORDER BY hypertable_size(format('%I.%I', hypertable_schema, hypertable_name)::regclass) DESC;" || true
        run_pg_query "$db" "SELECT hypertable_name, count(*) AS chunks, count(*) FILTER (WHERE is_compressed) AS compressed FROM timescaledb_information.chunks GROUP BY hypertable_name ORDER BY chunks DESC;" || true
        run_pg_query "$db" "SELECT j.job_id, j.proc_name, j.hypertable_name, j.schedule_interval, s.last_run_status, j.next_start FROM timescaledb_information.jobs j LEFT JOIN timescaledb_information.job_stats s ON j.job_id = s.job_id WHERE j.proc_name IN ('policy_compression','policy_retention') ORDER BY j.job_id;" || true
    fi
    run_pg_query "$db" "SELECT slot_name, active, pg_size_pretty(pg_wal_lsn_diff(pg_current_wal_lsn(), restart_lsn)) AS retained_wal FROM pg_replication_slots;" || true
    run_pg_query "$db" "SELECT count(*) AS wal_files, pg_size_pretty(coalesce(sum(size),0)) AS wal_total FROM pg_ls_waldir();" || true
}

dir_bytes() {
    local b; b="$(du -x -sb -- "$1" 2>/dev/null | awk 'NR==1 {print $1}' || true)"
    printf '%s\n' "${b:-0}"
}

show_watch_delta() {
    (( WATCH_SEC > 0 )) || return 0
    section "8. 实时增长采样（间隔 ${WATCH_SEC} 秒）"
    local dirs=() d candidates=()
    [[ "$SCAN_ROOT" != "/" ]] && candidates+=("$SCAN_ROOT")
    candidates+=("${APP_ROOT}/logs" "${APP_ROOT}/backups" "${APP_ROOT}/data" /var/log "$PG_HOST_DIR" /var/lib/redis /var/lib/docker /tmp)
    for d in "${candidates[@]}"; do [[ -d "$d" ]] && dirs+=("$d"); done
    local -A before=()
    for d in "${dirs[@]}"; do before["$d"]="$(dir_bytes "$d")"; done
    sleep "$WATCH_SEC"
    local after delta rate found=0
    for d in "${dirs[@]}"; do
        after="$(dir_bytes "$d")"
        delta=$(( ${after:-0} - ${before[$d]:-0} ))
        if (( delta > 0 )); then
            rate="$(awk -v d="$delta" -v s="$WATCH_SEC" 'BEGIN { printf "%.1f", d / s }')"
            printf '  %s+%d bytes%s (%s B/s)  %s\n' "${C_GREEN}" "$delta" "${C_RESET}" "$rate" "$d"
            found=1
        fi
    done
    (( found == 0 )) && printf '  （采样期间关键目录无正增长）\n'
    return 0
}

show_recommendations() {
    section "9. 只读排查建议摘要"
    printf '  - 本脚本全程只读，未修改或删除任何业务/系统数据。\n'
    printf '  - 日志膨胀：检查 /var/log、%s/logs 与 logrotate；journald 可用 journalctl --vacuum-size=500M。\n' "$APP_ROOT"
    printf '  - 备份/版本：检查 %s/backups 与 %s/releases 历史保留数量。\n' "$APP_ROOT" "$APP_ROOT"
    printf '  - 幽灵文件：若 lsof -b +L1 命中已删大文件，平滑 reload/restart 对应进程释放句柄。\n'
    printf '  - Redis/PG：AOF 膨胀可评估 BGREWRITEAOF；PG 关注 pg_wal、dead_tup 与 TimescaleDB 压缩/保留策略。\n'
}

run_report() {
    show_system_overview; show_dir_usage
    find_large_files "3. Top ${TOP_N} 最大文件（>${MIN_SIZE}）" "$MIN_SIZE"
    find_large_files "4. 最近 ${RECENT_HOURS} 小时内修改的大文件（>${RECENT_MIN_SIZE}）" "$RECENT_MIN_SIZE" "$((RECENT_HOURS * 60))"
    show_deleted_open_files; show_inspect_and_common; show_postgres_inspect; show_watch_delta; show_recommendations
}

main() {
    parse_args "$@"; init_colors
    if [[ -n "$OUTPUT_FILE" ]]; then run_report | tee -- "$OUTPUT_FILE"; else run_report; fi
}

main "$@"
