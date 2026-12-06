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
    && [[ "$line_count" -le 325 ]]; then
    ok "启用 set -Eeuo pipefail、末尾仅调用 main \"\$@\" 且总行数 ${line_count} <= 325"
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

printf '\n\033[36m宿主机 PostgreSQL 只读连接与错误摘要单元测试\033[0m\n'

CLEAN_BIN="$TMP_DIR/clean_bin"
mkdir -p "$CLEAN_BIN"
for cmd in awk bash cat dirname du env find grep id ls mktemp printf rm sed sh tail tr; do
    cmd_path="$(command -v "$cmd" 2>/dev/null || true)"
    [[ -n "$cmd_path" ]] && ln -sf "$cmd_path" "$CLEAN_BIN/$cmd"
done

make_pg_mock_id() {
    local dir="$1" uid="$2" uname="$3"
    cat >"$dir/id" <<EOF
#!/usr/bin/env bash
case "\${1:-}" in
    postgres) printf 'uid=115(postgres) gid=123(postgres)\n' ;;
    -u) printf '%s\n' "$uid" ;;
    -un) printf '%s\n' "$uname" ;;
    *) exit 1 ;;
esac
EOF
    chmod +x "$dir/id"
}

run_pg_unit() {
    local case_bin="$1" case_tmp="$2" log_file="$3" body="$4"
    mkdir -p "$case_tmp"
    TMPDIR="$case_tmp" MOCK_PG_LOG="$log_file" PATH="$case_bin:$CLEAN_BIN" bash -c '
        source <(sed -e "\$d" -e "s/\${EUID:-\$(id -u)}/\$(id -u)/g" "$1")
        eval "$2"
    ' _ "$TARGET" "$body"
}

# 1) root 模式优先使用 runuser（不调用 sudo / su）
c1_bin="$TMP_DIR/pg_c1/bin"; mkdir -p "$c1_bin"
make_pg_mock_id "$c1_bin" 0 root
cat >"$c1_bin/psql" <<'EOF'
#!/usr/bin/env bash
exit 0
EOF
cat >"$c1_bin/runuser" <<'EOF'
#!/usr/bin/env bash
printf 'RUNUSER pwd=%s args=%s\n' "$(pwd)" "$*" >>"$MOCK_PG_LOG"
EOF
cat >"$c1_bin/sudo" <<'EOF'
#!/usr/bin/env bash
printf 'SUDO_CALLED\n' >>"$MOCK_PG_LOG"
EOF
cat >"$c1_bin/su" <<'EOF'
#!/usr/bin/env bash
printf 'SU_CALLED\n' >>"$MOCK_PG_LOG"
EOF
chmod +x "$c1_bin/psql" "$c1_bin/runuser" "$c1_bin/sudo" "$c1_bin/su"
c1_log="$TMP_DIR/pg_c1/mock.log"
run_pg_unit "$c1_bin" "$TMP_DIR/pg_c1/tmp" "$c1_log" 'run_pg_query "custom_db" "SELECT 1;"' >/dev/null 2>&1; rc=$?
if [[ $rc -eq 0 ]] \
    && grep -q 'RUNUSER pwd=/ args=-u postgres -- env -i PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/bin:/usr/bin PGOPTIONS=-c default_transaction_read_only=on -c statement_timeout=10000 psql -d custom_db -X --pset=pager=off -c SELECT 1;' "$c1_log" \
    && ! grep -qE 'SUDO_CALLED|SU_CALLED' "$c1_log"; then
    ok "root 模式下优先调用 runuser -u postgres 且启用 env -i 白名单隔离"
else
    ng "root 模式 runuser 优先级或参数异常" "rc=$rc log=$(cat "$c1_log" 2>/dev/null || true)"
fi

# 2) root 模式无 runuser 时回退 sudo
c2_bin="$TMP_DIR/pg_c2/bin"; mkdir -p "$c2_bin"
make_pg_mock_id "$c2_bin" 0 root
cp "$c1_bin/psql" "$c1_bin/su" "$c2_bin/"
cat >"$c2_bin/sudo" <<'EOF'
#!/usr/bin/env bash
printf 'SUDO pwd=%s args=%s\n' "$(pwd)" "$*" >>"$MOCK_PG_LOG"
EOF
chmod +x "$c2_bin/sudo"
c2_log="$TMP_DIR/pg_c2/mock.log"
run_pg_unit "$c2_bin" "$TMP_DIR/pg_c2/tmp" "$c2_log" 'run_pg_query "custom_db" "SELECT 1;"' >/dev/null 2>&1; rc=$?
if [[ $rc -eq 0 ]] \
    && grep -q 'SUDO pwd=/ args=-u postgres -- env -i PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/bin:/usr/bin PGOPTIONS=-c default_transaction_read_only=on -c statement_timeout=10000 psql -d custom_db -X --pset=pager=off -c SELECT 1;' "$c2_log" \
    && ! grep -q 'SU_CALLED' "$c2_log"; then
    ok "root 模式无 runuser 时正确回退 sudo -u postgres 且启用 env -i 隔离"
else
    ng "root 模式 sudo 回退异常" "rc=$rc log=$(cat "$c2_log" 2>/dev/null || true)"
fi

# 3) root 模式仅 su 时走 env -i + stdin (-f -) 且不含 -m、不透传 PGPASSWORD/PGUSER
c3_bin="$TMP_DIR/pg_c3/bin"; mkdir -p "$c3_bin"
c3_log="$TMP_DIR/pg_c3/mock.log"
real_env_bin="$(command -v env)"
make_pg_mock_id "$c3_bin" 0 root
cp "$c1_bin/psql" "$c3_bin/"
cat >"$c3_bin/env" <<EOF
#!/usr/bin/env bash
printf 'ENV args=%s\n' "\$*" >>"$c3_log"
args=()
for a in "\$@"; do
    if [[ "\$a" == "su" ]]; then args+=("$c3_bin/su"); else args+=("\$a"); fi
done
exec "$real_env_bin" "\${args[@]}"
EOF
cat >"$c3_bin/su" <<EOF
#!/usr/bin/env bash
stdin_sql="\$(cat)"
printf 'SU pwd=%s path=%s db=%s opts=%s pgpass=%s pguser=%s args=%s stdin=%s\n' \
    "\$(pwd)" "\${PATH:-}" "\${PGDATABASE:-}" "\${PGOPTIONS:-}" "\${PGPASSWORD:-<unset>}" "\${PGUSER:-<unset>}" "\$*" "\$stdin_sql" >>"$c3_log"
EOF
chmod +x "$c3_bin/env" "$c3_bin/su"
PGPASSWORD="caller_secret" PGUSER="caller_user" run_pg_unit "$c3_bin" "$TMP_DIR/pg_c3/tmp" "$c3_log" 'run_pg_query "custom_db" "SELECT 1;"' >/dev/null 2>&1; rc=$?
if [[ $rc -eq 0 ]] \
    && grep -q 'ENV args=-i PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/bin:/usr/bin PGOPTIONS=-c default_transaction_read_only=on -c statement_timeout=10000 PGDATABASE=custom_db su -s /bin/sh postgres -c exec psql -X --pset=pager=off -f -' "$c3_log" \
    && grep -q 'SU pwd=/ path=/usr/local/sbin:/usr/local/bin:/usr/sbin:/bin:/usr/bin db=custom_db opts=-c default_transaction_read_only=on -c statement_timeout=10000 pgpass=<unset> pguser=<unset> args=-s /bin/sh postgres -c exec psql -X --pset=pager=off -f - stdin=SELECT 1;' "$c3_log" \
    && ! grep -q -- ' -m ' "$c3_log"; then
    ok "root 模式仅 su 时走 env -i + stdin (-f -)、不含 -m 且不透传 PGPASSWORD/PGUSER"
else
    ng "root 模式 su 降级路径或隔离异常" "rc=$rc log=$(cat "$c3_log" 2>/dev/null || true)"
fi

# 4) 非 root 但免密 sudo -n -u postgres 可用时走 sudo -n -u postgres
c4_bin="$TMP_DIR/pg_c4/bin"; mkdir -p "$c4_bin"
make_pg_mock_id "$c4_bin" 1000 ubuntu
cp "$c1_bin/psql" "$c4_bin/"
cat >"$c4_bin/sudo" <<'EOF'
#!/usr/bin/env bash
printf 'SUDO_N pwd=%s args=%s\n' "$(pwd)" "$*" >>"$MOCK_PG_LOG"
EOF
chmod +x "$c4_bin/sudo"
c4_log="$TMP_DIR/pg_c4/mock.log"
run_pg_unit "$c4_bin" "$TMP_DIR/pg_c4/tmp" "$c4_log" 'run_pg_query "custom_db" "SELECT 1;"' >/dev/null 2>&1; rc=$?
if [[ $rc -eq 0 ]] \
    && grep -q 'SUDO_N pwd=/ args=-n -u postgres -- env -i PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/bin:/usr/bin PGOPTIONS=-c default_transaction_read_only=on -c statement_timeout=10000 psql -d custom_db -X --pset=pager=off -c SELECT 1;' "$c4_log"; then
    ok "非 root 且免密 sudo -n -u postgres 可用时正确通过 sudo -n + env -i 执行"
else
    ng "非 root 免密 sudo -n 路径异常" "rc=$rc log=$(cat "$c4_log" 2>/dev/null || true)"
fi

# 5) 探活失败时输出真实错误摘要（裁剪控制字符）且清理临时 err_file
c5_bin="$TMP_DIR/pg_c5/bin"; mkdir -p "$c5_bin"
make_pg_mock_id "$c5_bin" 0 root
cp "$c1_bin/psql" "$c5_bin/"
cat >"$c5_bin/runuser" <<'EOF'
#!/usr/bin/env bash
printf '\r\033[31mpsql: error: FATAL: database "custom_db" does not exist\033[0m\n' >&2
exit 2
EOF
chmod +x "$c5_bin/runuser"
c5_tmp="$TMP_DIR/pg_c5/tmp"
c5_out="$(run_pg_unit "$c5_bin" "$c5_tmp" "$TMP_DIR/pg_c5/mock.log" "APP_ROOT='$TMP_DIR/app'; show_postgres_inspect" 2>&1)"; rc=$?
if [[ $rc -eq 0 ]] \
    && grep -q '未能连接 PostgreSQL（psql: error: FATAL: database "custom_db" does not exist），跳过 SQL 级排查' <<<"$c5_out" \
    && [[ -z "$(ls -A "$c5_tmp")" ]]; then
    ok "探活失败时输出真实错误摘要并自动清理临时 err_file"
else
    ng "探活失败错误摘要或临时文件清理异常" "rc=$rc out=$c5_out files=$(ls -A "$c5_tmp" 2>/dev/null || true)"
fi

# 6) mktemp 失败（模拟 /tmp 满盘）时 show_postgres_inspect 不崩溃并降级输出默认提示
c6_bin="$TMP_DIR/pg_c6/bin"; mkdir -p "$c6_bin"
make_pg_mock_id "$c6_bin" 0 root
cp "$c1_bin/psql" "$c6_bin/"
cat >"$c6_bin/mktemp" <<'EOF'
#!/usr/bin/env bash
exit 1
EOF
cat >"$c6_bin/runuser" <<'EOF'
#!/usr/bin/env bash
printf 'should not appear\n' >&2
exit 2
EOF
chmod +x "$c6_bin/mktemp" "$c6_bin/runuser"
c6_out="$(run_pg_unit "$c6_bin" "$TMP_DIR/pg_c6/tmp" "$TMP_DIR/pg_c6/mock.log" "APP_ROOT='$TMP_DIR/app'; show_postgres_inspect" 2>&1)"; rc=$?
if [[ $rc -eq 0 ]] \
    && grep -q '未能连接 PostgreSQL（未运行或权限不足），跳过 SQL 级排查' <<<"$c6_out"; then
    ok "mktemp 失败时 show_postgres_inspect 安全降级输出默认提示且不崩溃"
else
    ng "mktemp 失败降级处理异常" "rc=$rc out=$c6_out"
fi

# 7) 非 root 连接失败时输出包含“建议加 sudo 运行”
c7_bin="$TMP_DIR/pg_c7/bin"; mkdir -p "$c7_bin"
make_pg_mock_id "$c7_bin" 1000 ubuntu
cat >"$c7_bin/psql" <<'EOF'
#!/usr/bin/env bash
printf 'psql: error: connection failed\n' >&2
exit 2
EOF
chmod +x "$c7_bin/psql"
c7_out="$(run_pg_unit "$c7_bin" "$TMP_DIR/pg_c7/tmp" "$TMP_DIR/pg_c7/mock.log" "APP_ROOT='$TMP_DIR/app'; show_postgres_inspect" 2>&1)"; rc=$?
if [[ $rc -eq 0 ]] \
    && grep -q '未能连接 PostgreSQL（.*，建议加 sudo 运行），跳过 SQL 级排查' <<<"$c7_out"; then
    ok "非 root 连接失败时提示包含“建议加 sudo 运行”"
else
    ng "非 root 连接失败提示异常" "rc=$rc out=$c7_out"
fi

# 8) 探活成功路径后 PG_ERR_TMP 临时文件已清理
c8_bin="$TMP_DIR/pg_c8/bin"; mkdir -p "$c8_bin"
make_pg_mock_id "$c8_bin" 0 root
cp "$c1_bin/psql" "$c8_bin/"
cat >"$c8_bin/runuser" <<'EOF'
#!/usr/bin/env bash
printf ' mock_pg_ok\n'
EOF
chmod +x "$c8_bin/runuser"
c8_tmp="$TMP_DIR/pg_c8/tmp"
c8_out="$(run_pg_unit "$c8_bin" "$c8_tmp" "$TMP_DIR/pg_c8/mock.log" "APP_ROOT='$TMP_DIR/app'; show_postgres_inspect" 2>&1)"; rc=$?
if [[ $rc -eq 0 ]] \
    && grep -q 'mock_pg_ok' <<<"$c8_out" \
    && [[ -z "$(ls -A "$c8_tmp")" ]]; then
    ok "探活成功路径后自动清理 PG_ERR_TMP 临时文件"
else
    ng "探活成功路径临时文件未清理或输出异常" "rc=$rc out=$c8_out files=$(ls -A "$c8_tmp" 2>/dev/null || true)"
fi

printf '\n'
if [[ "$FAIL" -gt 0 ]]; then
    printf '\033[31m失败 %d 项\033[0m，通过 %d 项\n' "$FAIL" "$PASS"
    exit 1
fi
printf '\033[32m全部通过\033[0m（%d 项）\n' "$PASS"
