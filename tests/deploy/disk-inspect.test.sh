#!/usr/bin/env bash
# scripts/disk-inspect.sh 回归测试

set -uo pipefail

SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_ROOT="$(cd -- "$SCRIPT_DIR/../.." && pwd)"
TARGET="$PROJECT_ROOT/scripts/disk-inspect.sh"

PASS=0
FAIL=0

ok() { PASS=$((PASS + 1)); printf '  \033[32m✓\033[0m %s\n' "$1"; }
ng() { FAIL=$((FAIL + 1)); printf '  \033[31m✗\033[0m %s\n' "$1"; [[ $# -gt 1 ]] && printf '      %s\n' "$2"; }

[[ -f "$TARGET" ]] || { printf '未找到被测脚本: %s\n' "$TARGET" >&2; exit 1; }

printf '\n\033[36m基础语法、单文件结构与 --help 校验\033[0m\n'

# 1. bash -n 语法检查
bash -n "$TARGET" >/dev/null 2>&1 \
    && ok "disk-inspect.sh 通过 bash -n 语法检查" \
    || ng "disk-inspect.sh 语法检查失败"

# 2. 纯 LF 检查、末尾换行符与零外部 source 依赖
if grep -q $'\r' "$TARGET" || grep -q $'\r' "${BASH_SOURCE[0]}"; then
    ng "脚本包含 CRLF 回车符"
else
    ok "disk-inspect.sh 与测试脚本均为纯 LF 换行符"
fi

if [[ "$(tail -c 1 "$TARGET" | wc -l | tr -d ' ')" -eq 1 ]] \
    && [[ "$(tail -c 1 "${BASH_SOURCE[0]}" | wc -l | tr -d ' ')" -eq 1 ]]; then
    ok "disk-inspect.sh 与测试脚本末尾均包含 LF 换行符"
else
    ng "脚本末尾缺少 LF 换行符"
fi

if grep -qE '^\s*(source|\.)\s+' "$TARGET"; then
    ng "disk-inspect.sh 存在外部 source 依赖"
else
    ok "disk-inspect.sh 零外部 source 依赖"
fi

# 3. 严格模式、行数上限与 main "$@" 末尾调用
line_count="$(wc -l <"$TARGET" | tr -d ' ')"
if grep -q '^set -Eeuo pipefail' "$TARGET" \
    && grep -q '^main() {' "$TARGET" \
    && [[ "$(tail -n 1 "$TARGET")" == 'main "$@"' ]] \
    && [[ "$line_count" -le 300 ]]; then
    ok "启用 set -Eeuo pipefail、末尾仅调用 main \"\$@\" 且总行数 ${line_count} <= 300"
else
    ng "结构或行数约束不满足" "lines=$line_count"
fi

# 4. --help 输出与退出码 0
help_out="$(bash "$TARGET" --help 2>&1)"; rc=$?
if [[ $rc -eq 0 ]] \
    && grep -q -- '--top' <<<"$help_out" \
    && grep -q -- '--min-size' <<<"$help_out" \
    && grep -q -- '--recent-hours' <<<"$help_out" \
    && grep -q -- '--watch' <<<"$help_out" \
    && grep -q -- '--no-db' <<<"$help_out" \
    && grep -q -- '--output' <<<"$help_out"; then
    ok "--help 退出码为 0 且包含关键选项说明"
else
    ng "--help 输出或退出码异常" "rc=$rc"
fi

printf '\n\033[36m非法参数拦截校验\033[0m\n'

for bad in "--top abc" "--top 0" "--min-size ../bad" "--min-size 0M" "--recent-hours 999" "--watch 999" "--root /nonexistent_dir_xyz" "--unknown-flag"; do
    # shellcheck disable=SC2086
    out="$(bash "$TARGET" $bad 2>&1)"; rc=$?
    if [[ $rc -ne 0 ]]; then
        ok "拒绝非法参数: ${bad}"
    else
        ng "未拒绝非法参数: ${bad}" "rc=$rc out=$out"
    fi
done

printf '\n\033[36m临时 Fixture 目录只读扫描与 --watch 实时增量采样\033[0m\n'

TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TMP_DIR"' EXIT

mkdir -p "$TMP_DIR/app/logs/backend" "$TMP_DIR/app/backups/postgres" "$TMP_DIR/app/data/reports" "$TMP_DIR/nested"
dd if=/dev/zero of="$TMP_DIR/nested/big file with spaces.log" bs=1024 count=64 2>/dev/null
dd if=/dev/zero of="$TMP_DIR/app/backups/postgres/inspect_test.dump" bs=1024 count=32 2>/dev/null
printf 'tiny\n' >"$TMP_DIR/app/logs/backend/app.log"
before_cksum="$(sha256sum "$TMP_DIR/nested/big file with spaces.log" "$TMP_DIR/app/backups/postgres/inspect_test.dump" "$TMP_DIR/app/logs/backend/app.log")"

out_file="$TMP_DIR/report.txt"
scan_out="$(bash "$TARGET" \
    --root "$TMP_DIR" \
    --app-root "$TMP_DIR/app" \
    --no-db \
    --no-color \
    --min-size 1c \
    --recent-min-size 1c \
    --top 5 \
    --output "$out_file" 2>&1)"; rc=$?
after_cksum="$(sha256sum "$TMP_DIR/nested/big file with spaces.log" "$TMP_DIR/app/backups/postgres/inspect_test.dump" "$TMP_DIR/app/logs/backend/app.log")"

if [[ $rc -eq 0 ]] \
    && grep -q 'big file with spaces.log' <<<"$scan_out" \
    && grep -q 'inspect_test.dump' <<<"$scan_out" \
    && grep -q 'logs/backend' <<<"$scan_out" \
    && [[ -s "$out_file" ]] \
    && [[ "$before_cksum" == "$after_cksum" ]]; then
    ok "fixture 扫描退出码 0、正确命中含空格大文件与 Inspect 目录，且未改动任何文件"
else
    ng "fixture 扫描或只读校验失败" "rc=$rc"
fi

# --watch 1 实时增长采样：后台持续追加写入确保采样窗口内必有正增长
(
    for _ in 1 2 3 4 5 6 7 8 9 10 11 12; do
        dd if=/dev/zero bs=1024 count=4 2>/dev/null >>"$TMP_DIR/app/logs/backend/growth.bin" || break
        sleep 0.25
    done
) &
writer_pid=$!

watch_out="$(bash "$TARGET" \
    --root "$TMP_DIR" \
    --app-root "$TMP_DIR/app" \
    --no-db \
    --no-color \
    --min-size 1c \
    --recent-min-size 1c \
    --top 5 \
    --watch 1 2>&1)"; rc=$?
kill "$writer_pid" 2>/dev/null || true
wait "$writer_pid" 2>/dev/null || true

if [[ $rc -eq 0 ]] \
    && grep -q '实时增长采样' <<<"$watch_out" \
    && grep -qE '\+[0-9]+ bytes' <<<"$watch_out"; then
    ok "--watch 1 成功捕获实时正增长字节变化"
else
    ng "--watch 1 未能捕获正增长字节变化" "rc=$rc"
fi

printf '\n\033[36m安全加固与生产边界回归校验\033[0m\n'

# 前导零十进制参数不触发八进制报错
octal_out="$(bash "$TARGET" \
    --root "$TMP_DIR" --app-root "$TMP_DIR/app" --no-db --no-color \
    --top 08 --recent-hours 08 --min-size 08c --recent-min-size 08c 2>&1)"; rc=$?
if [[ $rc -eq 0 ]] && grep -q 'Top 8 最大文件' <<<"$octal_out"; then
    ok "前导零参数（--top 08 等）按十进制正确解析"
else
    ng "前导零参数解析失败" "rc=$rc"
fi

# --output 异常路径（不存在父目录、目录、符号链接）返回非 0 且不重复输出报告
ln -s "$TMP_DIR/out_target.txt" "$TMP_DIR/out_link.txt" 2>/dev/null || true
for bad_out_path in "$TMP_DIR/no_such_parent/r.txt" "$TMP_DIR/app" "$TMP_DIR/out_link.txt"; do
    [[ "$bad_out_path" == "$TMP_DIR/out_link.txt" && ! -L "$bad_out_path" ]] && continue
    err_out="$(bash "$TARGET" --root "$TMP_DIR" --no-db --no-color --output "$bad_out_path" 2>&1)"; rc=$?
    if [[ $rc -ne 0 ]] && ! grep -q '=== 1\. 系统与文件系统概览 ===' <<<"$err_out"; then
        ok "--output 拒绝非法目标且不重复执行报告: $(basename "$bad_out_path")"
    else
        ng "--output 非法目标处理异常: $bad_out_path" "rc=$rc"
    fi
done

# 以 - 开头的相对目录名作为 --root 不触发 find/du 选项注入
mkdir -p "$TMP_DIR/-dash-root/sub"
dd if=/dev/zero of="$TMP_DIR/-dash-root/sub/dash.bin" bs=1024 count=4 2>/dev/null
dash_out="$( (cd "$TMP_DIR" && bash "$TARGET" --root "-dash-root" --app-root "$TMP_DIR/app" --no-db --no-color --min-size 1c --recent-min-size 1c --top 5) 2>&1 )"; rc=$?
if [[ $rc -eq 0 ]] && grep -q 'dash\.bin' <<<"$dash_out"; then
    ok "以 - 开头的相对 --root 目录未触发 find/du 选项注入"
else
    ng "以 - 开头的 --root 目录处理失败" "rc=$rc"
fi

# Mock docker + DATABASE_URL 解析 custom_db + POSTGRES_USER:-inspect_user + job_stats JOIN
mkdir -p "$TMP_DIR/mockbin" "$TMP_DIR/app/config"
printf 'DATABASE_URL=postgresql://u:p@localhost:5432/custom_db?sslmode=disable\n' >"$TMP_DIR/app/config/.env"
MOCK_LOG="$TMP_DIR/docker_mock.log"
cat >"$TMP_DIR/mockbin/docker" <<'EOF'
#!/usr/bin/env bash
printf '%s\n' "$*" >>"$MOCK_DOCKER_LOG"
case "$1" in
    ps) printf 'inspect-postgres-prod\n' ;;
    system) printf 'TYPE\tTOTAL\nImages\t0B\n' ;;
    exec)
        if [[ "$*" == *"pg_extension"* ]]; then
            printf ' 1\n'
        else
            printf ' mock_ok\n'
        fi
        ;;
esac
EOF
chmod +x "$TMP_DIR/mockbin/docker"
pg_out="$(MOCK_DOCKER_LOG="$MOCK_LOG" PATH="$TMP_DIR/mockbin:$PATH" bash "$TARGET" \
    --root "$TMP_DIR" --app-root "$TMP_DIR/app" --no-color --min-size 1c --recent-min-size 1c --top 5 2>&1)"; rc=$?
if [[ $rc -eq 0 ]] \
    && grep -q '目标库: custom_db' <<<"$pg_out" \
    && grep -q 'POSTGRES_USER:-inspect_user' "$MOCK_LOG" \
    && grep -q 'custom_db' "$MOCK_LOG" \
    && grep -q 'timescaledb_information\.job_stats' "$MOCK_LOG"; then
    ok "Mock Docker 验证 DATABASE_URL 解析 custom_db、POSTGRES_USER:-inspect_user 与 job_stats JOIN"
else
    ng "Mock Docker / PostgreSQL 查询校验失败" "rc=$rc"
fi

printf '\n'
if [[ "$FAIL" -gt 0 ]]; then
    printf '\033[31m失败 %d 项\033[0m，通过 %d 项\n' "$FAIL" "$PASS"
    exit 1
fi
printf '\033[32m全部通过\033[0m（%d 项）\n' "$PASS"
