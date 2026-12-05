#!/usr/bin/env bash
# scripts/inspect-installer.sh 与 scripts/uninstall.sh 回归测试

set -uo pipefail

# Git Bash on Windows 默认会将 ln -s 退化为目录拷贝，启用 winsymlinks:lnk 以验证真实软链切换
export MSYS="winsymlinks:lnk"

SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_ROOT="$(cd -- "$SCRIPT_DIR/../.." && pwd)"
TARGET="$PROJECT_ROOT/scripts/inspect-installer.sh"
UNINSTALL_TARGET="$PROJECT_ROOT/scripts/uninstall.sh"

PASS=0
FAIL=0

ok() { PASS=$((PASS + 1)); printf '  \033[32m✓\033[0m %s\n' "$1"; }
ng() { FAIL=$((FAIL + 1)); printf '  \033[31m✗\033[0m %s\n' "$1"; [[ $# -gt 1 ]] && printf '      %s\n' "$2"; }

[[ -f "$TARGET" ]] || { printf '未找到被测脚本: %s\n' "$TARGET" >&2; exit 1; }
[[ -f "$UNINSTALL_TARGET" ]] || { printf '未找到卸载脚本: %s\n' "$UNINSTALL_TARGET" >&2; exit 1; }

# 从 main() 内提取 4 空格缩进的函数定义
extract_fn() {
    awk -v fn="$1" '
        index($0, "    " fn "() {") == 1 { capture = 1 }
        capture                          { print }
        capture && $0 == "    }"         { exit }
    ' "$TARGET"
}

extract_uninstall_fn() {
    awk -v fn="$1" '
        index($0, fn "() {") == 1 { capture = 1 }
        capture                   { print }
        capture && $0 == "}"      { exit }
    ' "$UNINSTALL_TARGET"
}

printf '\n\033[36m基础语法、单文件结构与 CLI 入口\033[0m\n'

# 1. bash -n 语法检查
bash -n "$TARGET" >/dev/null 2>&1 \
    && ok "inspect-installer.sh 通过 bash -n 语法检查" \
    || ng "inspect-installer.sh 语法检查失败"

bash -n "$UNINSTALL_TARGET" >/dev/null 2>&1 \
    && ok "uninstall.sh 通过 bash -n 语法检查" \
    || ng "uninstall.sh 语法检查失败"

# 2. 纯 LF 检查（禁止 CRLF）
if grep -q $'\r' "$TARGET" || grep -q $'\r' "$UNINSTALL_TARGET"; then
    ng "脚本包含 CRLF 回车符"
else
    ok "inspect-installer.sh 与 uninstall.sh 均为纯 LF"
fi

# 3. 零外部 source 依赖
if grep -qE '^\s*(source|\.)\s+.*(ubuntu-common|lib/)' "$TARGET" \
    || grep -qE '^\s*(source|\.)\s+.*(ubuntu-common|lib/)' "$UNINSTALL_TARGET"; then
    ng "仍存在外部 lib source 依赖"
else
    ok "inspect-installer.sh 与 uninstall.sh 零外部 lib source 依赖"
fi

# 4. 全包裹在 main() 中防止 curl | bash 半截执行
if grep -q '^set -Eeuo pipefail' "$TARGET" \
    && grep -q '^main() {' "$TARGET" \
    && [[ "$(tail -n 1 "$TARGET")" == 'main "$@"' ]]; then
    ok "inspect-installer.sh 启用 set -Eeuo pipefail 且全逻辑包裹在 main() 末尾调用"
else
    ng "inspect-installer.sh 未正确启用 set -Eeuo pipefail 或 main() 包裹"
fi

# 5. --help 输出
help_out="$(bash "$TARGET" --help 2>&1)"; rc=$?
if [[ $rc -eq 0 ]] \
    && grep -q -- '--domain' <<<"$help_out" \
    && grep -q -- '--version' <<<"$help_out" \
    && grep -q -- '--mode' <<<"$help_out" \
    && grep -q -- '--keep-releases' <<<"$help_out" \
    && grep -q -- '--keep-backups' <<<"$help_out" \
    && grep -q -- '--skip-backup' <<<"$help_out"; then
    ok "--help 正常输出帮助信息且退出码 0"
else
    ng "--help 输出或退出码异常" "rc=$rc"
fi

# 6. 非交互模式无 --yes / --dry-run 时拒绝执行（不挂起）
non_tty_out="$(bash "$TARGET" </dev/null 2>&1)"; rc=$?
if [[ $rc -ne 0 ]] && grep -q -- '--yes' <<<"$non_tty_out"; then
    ok "非交互 stdin 未传 --yes 时立即拒绝并提示 --yes"
else
    ng "非交互 stdin 未被正确拦截" "rc=$rc out=$non_tty_out"
fi

printf '\n\033[36m参数解析、模式判断与安全校验\033[0m\n'

PA_SRC="$(extract_fn parse_args)"
IPI_SRC="$(extract_fn is_positive_int)"
VD_SRC="$(extract_fn validate_domain)"
DM_SRC="$(extract_fn detect_mode)"
DA_SRC="$(extract_fn detect_arch)"
TV_SRC="$(extract_fn trim_version)"
VV_SRC="$(extract_fn validate_version)"
RRV_SRC="$(extract_fn resolve_release_version)"

if [[ -z "$PA_SRC" || -z "$DM_SRC" || -z "$VV_SRC" || -z "$RRV_SRC" ]]; then
    ng "未能提取核心解析/校验函数"
else
    # 7. parse_args 正向与负向校验
    probe="$(mktemp)"
    {
        cat <<'EOF'
DOMAIN=""; REQUESTED_VERSION="latest"; MODE="auto"; GH_PROXY="https://ghfast.top/"
KEEP_RELEASES="2"; KEEP_BACKUPS="3"; PG_DATA_DISK=""; SKIP_FIREWALL=false
SKIP_BACKUP=false; FORCE=false; DRY_RUN=false; ASSUME_YES=false; HELP=false
die() { echo "DIE:$*"; exit 99; }
EOF
        printf '%s\n%s\n%s\n%s\n' "$IPI_SRC" "$VD_SRC" "$PA_SRC" \
            'parse_args --domain inspect.example.com --version v1.2.3 --mode upgrade --keep-releases 4 --keep-backups 5 --gh-proxy "" --skip-backup --force --yes; echo "D=$DOMAIN V=$REQUESTED_VERSION M=$MODE K=$KEEP_RELEASES B=$KEEP_BACKUPS P=[$GH_PROXY] F=$FORCE"'
    } >"$probe"
    out="$(bash "$probe" 2>&1)"; rc=$?
    rm -f "$probe"
    if [[ $rc -eq 0 ]] && grep -q 'D=inspect.example.com V=v1.2.3 M=upgrade K=4 B=5 P=\[\] F=true' <<<"$out"; then
        ok "parse_args 正确解析全部选项及空串 --gh-proxy"
    else
        ng "parse_args 正向解析异常" "rc=$rc out=$out"
    fi

    for bad_args in "--keep-releases 0" "--keep-releases abc" "--keep-backups 0" "--keep-backups -1" "--keep-backups abc" "--mode bogus" "--domain ../evil" "--gh-proxy ftp://x" "--unknown"; do
        probe="$(mktemp)"
        {
            cat <<'EOF'
DOMAIN=""; REQUESTED_VERSION="latest"; MODE="auto"; GH_PROXY="https://ghfast.top/"
KEEP_RELEASES="2"; KEEP_BACKUPS="3"; PG_DATA_DISK=""; SKIP_FIREWALL=false
SKIP_BACKUP=false; FORCE=false; DRY_RUN=false; ASSUME_YES=false; HELP=false
die() { echo "DIE:$*"; exit 99; }
EOF
            printf '%s\n%s\n%s\n' "$IPI_SRC" "$VD_SRC" "$PA_SRC"
            printf 'parse_args %s\n' "$bad_args"
        } >"$probe"
        out="$(bash "$probe" 2>&1)"; rc=$?
        rm -f "$probe"
        [[ $rc -eq 99 ]] \
            && ok "parse_args 拒绝非法参数: ${bad_args}" \
            || ng "parse_args 未拒绝非法参数: ${bad_args}" "rc=$rc out=$out"
    done

    # 8. detect_mode 自动分流（install vs upgrade）
    tmp_env_dir="$(mktemp -d)"
    probe="$(mktemp)"
    {
        printf 'ENV_FILE=%q\n' "$tmp_env_dir/.env"
        printf 'die() { echo "DIE:$*"; exit 99; }\n'
        printf '%s\n' "$DM_SRC"
        printf 'MODE=auto; echo "NOENV=$(detect_mode)"\n'
        printf 'touch "$ENV_FILE"; echo "HASENV=$(detect_mode)"\n'
        printf 'MODE=install; echo "FORCE_INST=$(detect_mode)"\n'
    } >"$probe"
    out="$(bash "$probe" 2>&1)"; rc=$?
    rm -f "$probe"
    rm -rf "$tmp_env_dir"
    if [[ $rc -eq 0 ]] \
        && grep -q 'NOENV=install' <<<"$out" \
        && grep -q 'HASENV=upgrade' <<<"$out" \
        && grep -q 'FORCE_INST=install' <<<"$out"; then
        ok "detect_mode 在 auto 模式下依据 .env 存在性正确分流 install/upgrade"
    else
        ng "detect_mode 分流逻辑异常" "rc=$rc out=$out"
    fi

    # 9. validate_version 防路径穿越与注入
    eval "$VV_SRC"
    if validate_version "1.2.3" && validate_version "1.2.3-rc.1_build2"; then
        ok "validate_version 放行合法版本号"
    else
        ng "validate_version 误拒合法版本号"
    fi

    for bad_ver in "../evil" "../../etc/passwd" "1.0/../2.0" ".." ".hidden" "-flag" "1.0;id" "1.0 2.0" ""; do
        if validate_version "$bad_ver"; then
            ng "validate_version 未拦截危险版本号: [$bad_ver]"
        fi
    done
    ok "validate_version 拦截 ../evil、..、前导点/横杠与命令注入等危险输入"

    # 10. resolve_release_version（latest API 解析与指定版本规范化）
    probe="$(mktemp)"
    {
        cat <<'EOF'
REPO_SLUG="Izumi0527/inspect"
CURL_RETRY_OPTS=""
die() { echo "DIE:$*"; exit 99; }
curl() { echo '{"tag_name": "v2.5.1", "name": "v2.5.1"}'; }
EOF
        printf '%s\n%s\n%s\n' "$TV_SRC" "$VV_SRC" "$RRV_SRC"
        printf 'echo "LATEST=$(resolve_release_version latest)"\n'
        printf 'echo "PINNED=$(resolve_release_version v1.9.0)"\n'
    } >"$probe"
    out="$(bash "$probe" 2>&1)"; rc=$?
    rm -f "$probe"
    if [[ $rc -eq 0 ]] && grep -q 'LATEST=2.5.1' <<<"$out" && grep -q 'PINNED=1.9.0' <<<"$out"; then
        ok "resolve_release_version 正确解析 latest API 并剥离前导 v"
    else
        ng "resolve_release_version 解析异常" "rc=$rc out=$out"
    fi

    # 10b. resolve_release_version API 失败时回退 GH_PROXY 并保证 stdout 仅输出纯净版本号
    probe="$(mktemp)"
    err_file="$(mktemp)"
    {
        cat <<'EOF'
REPO_SLUG="Izumi0527/inspect"
CURL_RETRY_OPTS=""
CURL_API_OPTS="--connect-timeout 10 --max-time 25"
GH_PROXY="https://ghfast.top/"
warn() { echo "WARN:$*"; }
die() { echo "DIE:$*"; exit 99; }
curl() {
    local last="${!#}"
    if [[ "$last" == *"api.github.com"* ]]; then
        return 1
    fi
    if [[ "$last" == "https://ghfast.top/https://github.com/Izumi0527/inspect/releases/latest" ]]; then
        printf '<html><body><a href="/Izumi0527/inspect/releases/tag/v2.6.0">v2.6.0</a></body></html>\n'
        return 0
    fi
    return 1
}
EOF
        printf '%s\n%s\n%s\n' "$TV_SRC" "$VV_SRC" "$RRV_SRC"
        printf 'resolve_release_version latest\n'
    } >"$probe"
    out="$(bash "$probe" 2>"$err_file")"; rc=$?
    err_out="$(cat "$err_file")"
    rm -f "$probe" "$err_file"
    if [[ $rc -eq 0 ]] && [[ "$out" == "2.6.0" ]] && grep -q 'WARN:' <<<"$err_out"; then
        ok "resolve_release_version API 失败时自动回退 GH_PROXY 解析且 stdout 仅输出纯净版本号"
    else
        ng "resolve_release_version GH_PROXY 回退或 stdout 纯净度异常" "rc=$rc out=[$out] err=[$err_out]"
    fi

    # 10c. resolve_release_version API 与镜像均失败时清晰 die 并提示 --version
    probe="$(mktemp)"
    {
        cat <<'EOF'
REPO_SLUG="Izumi0527/inspect"
CURL_RETRY_OPTS=""
CURL_API_OPTS="--connect-timeout 10 --max-time 25"
GH_PROXY="https://ghfast.top/"
warn() { echo "WARN:$*"; }
die() { echo "DIE:$*"; exit 99; }
curl() { return 1; }
EOF
        printf '%s\n%s\n%s\n' "$TV_SRC" "$VV_SRC" "$RRV_SRC"
        printf 'resolve_release_version latest\n'
    } >"$probe"
    out="$(bash "$probe" 2>&1)"; rc=$?
    rm -f "$probe"
    if [[ $rc -eq 99 ]] && grep -q 'DIE:' <<<"$out" && grep -q -- '--version' <<<"$out"; then
        ok "resolve_release_version 在 API 与镜像均失败时清晰 die 并提示 --version"
    else
        ng "resolve_release_version 全源失败提示异常" "rc=$rc out=$out"
    fi

    # 10d. 真实 color/error/die 下经 $(resolve_release_version) 失败时，错误提示必须输出到 stderr 而非被 $(...) 吞没
    COLOR_SRC="$(extract_fn color)"
    ERROR_SRC="$(grep -E '^    error\(\)' "$TARGET" | head -1)"
    DIE_SRC="$(extract_fn die)"
    probe="$(mktemp)"
    err_file="$(mktemp)"
    {
        cat <<'EOF'
set -Eeuo pipefail
REPO_SLUG="Izumi0527/inspect"
CURL_RETRY_OPTS=""
CURL_API_OPTS="--connect-timeout 10 --max-time 25"
GH_PROXY="https://ghfast.top/"
warn() { color "33" "⚠️  $*"; }
curl() { return 1; }
EOF
        printf '%s\n%s\n%s\n%s\n%s\n%s\n' "$COLOR_SRC" "$ERROR_SRC" "$DIE_SRC" "$TV_SRC" "$VV_SRC" "$RRV_SRC"
        printf 'TARGET_VERSION="$(resolve_release_version latest)"\n'
        printf 'echo "UNREACHABLE:$TARGET_VERSION"\n'
    } >"$probe"
    out="$(bash "$probe" 2>"$err_file")"; rc=$?
    err_out="$(cat "$err_file")"
    rm -f "$probe" "$err_file"
    if [[ $rc -ne 0 ]] && grep -q -- '--version' <<<"$err_out" && ! grep -q 'UNREACHABLE' <<<"$out"; then
        ok "resolve_release_version 在 \$(...) 捕获下失败时，真实 error/die 提示输出到 stderr"
    else
        ng "resolve_release_version 真实 error/die 在 \$(...) 下未输出到 stderr" "rc=$rc out=[$out] err=[$err_out]"
    fi

    # 10e. 网页 HTML 同时含无关仓库 /other/repo/releases/tag/v9.9.9 与目标仓库 V1.1.37 时精确提取 1.1.37
    probe="$(mktemp)"
    {
        cat <<'EOF'
REPO_SLUG="Izumi0527/inspect"
CURL_RETRY_OPTS=""
CURL_API_OPTS="--connect-timeout 10 --max-time 25"
GH_PROXY="https://ghfast.top/"
warn() { echo "WARN:$*" >&2; }
die() { echo "DIE:$*" >&2; exit 99; }
curl() {
    local last="${!#}"
    if [[ "$last" == *"api.github.com"* ]]; then
        return 1
    fi
    printf '<html><body><a href="/other/repo/releases/tag/v9.9.9">other</a><a href="/Izumi0527/inspect/releases/tag/V1.1.37">V1.1.37</a></body></html>\n'
}
EOF
        printf '%s\n%s\n%s\n' "$TV_SRC" "$VV_SRC" "$RRV_SRC"
        printf 'resolve_release_version latest\n'
    } >"$probe"
    out="$(bash "$probe" 2>/dev/null)"; rc=$?
    rm -f "$probe"
    if [[ $rc -eq 0 ]] && [[ "$out" == "1.1.37" ]]; then
        ok "resolve_release_version 网页回退精确锚定 REPO_SLUG 且兼容大写 V"
    else
        ng "resolve_release_version 网页回退仓库锚定或大写 V 兼容异常" "rc=$rc out=[$out]"
    fi
fi

printf '\n\033[36mRelease 下载校验、软链切换、回滚与清理\033[0m\n'

DVR_SRC="$(extract_fn download_and_verify_release)"
SCS_SRC="$(extract_fn switch_current_symlink)"
COR_SRC="$(extract_fn cleanup_old_releases)"
COUB_SRC="$(extract_fn cleanup_old_upgrade_backups)"
RB_SRC="$(extract_fn rollback_upgrade)"

# 11. download_and_verify_release：SHA256 成功落盘 & 失败阻断 & 缺失核心文件阻断
if [[ -z "$DVR_SRC" ]]; then
    ng "未能提取 download_and_verify_release()"
else
    workdir="$(mktemp -d)"
    src_pkg="$workdir/pkg/inspect_1.2.3_linux_amd64"
    mkdir -p "$src_pkg/bin" "$src_pkg/frontend" "$src_pkg/database" "$workdir/releases" "$workdir/srv"
    printf '#!/bin/sh\necho api\n' >"$src_pkg/bin/inspect-api"
    printf '#!/bin/sh\necho seed\n' >"$src_pkg/bin/inspect-seed"
    printf 'console.log("fe");\n' >"$src_pkg/frontend/server.js"
    printf 'SELECT 1;\n' >"$src_pkg/database/database-init-complete.sql"
    printf '1.2.3\n' >"$src_pkg/VERSION"
    ( cd "$workdir/pkg" && tar -czf "$workdir/srv/inspect_1.2.3_linux_amd64.tar.gz" "inspect_1.2.3_linux_amd64" )
    ( cd "$workdir/srv" && sha256sum "inspect_1.2.3_linux_amd64.tar.gz" > "inspect_1.2.3_linux_amd64.tar.gz.sha256" )

    # 11a: SHA256 篡改必须阻断
    probe="$(mktemp)"
    {
        cat <<EOF
REPO_SLUG="Izumi0527/inspect"
APP_USER="inspect"
APP_RELEASES="$workdir/releases"
GH_PROXY=""
DRY_RUN=false
TEMP_DIRS=()
info() { :; }; warn() { :; }; success() { :; }; dim() { :; }
die() { echo "DIE:\$*"; exit 99; }
id() { return 1; }
fetch_file() {
    local dest="\$1"
    if [[ "\$dest" == *.sha256 ]]; then
        printf '0000000000000000000000000000000000000000000000000000000000000000  inspect_1.2.3_linux_amd64.tar.gz\n' >"\$dest"
    else
        cp "$workdir/srv/inspect_1.2.3_linux_amd64.tar.gz" "\$dest"
    fi
}
EOF
        printf '%s\n' "$VV_SRC"
        printf '%s\n' "$DVR_SRC"
        printf 'download_and_verify_release 1.2.3 amd64\n'
    } >"$probe"
    out="$(bash "$probe" 2>&1)"; rc=$?
    rm -f "$probe"
    if [[ $rc -eq 99 ]] && grep -q 'SHA256 校验失败' <<<"$out" && [[ ! -d "$workdir/releases/1.2.3" ]]; then
        ok "download_and_verify_release 在 SHA256 不匹配时阻断且不落盘"
    else
        ng "SHA256 校验失败未正确阻断" "rc=$rc out=$out"
    fi

    # 11b: 合法包 + 合法 SHA256 成功校验解压并落盘
    probe="$(mktemp)"
    {
        cat <<EOF
REPO_SLUG="Izumi0527/inspect"
APP_USER="inspect"
APP_RELEASES="$workdir/releases"
GH_PROXY="https://ghfast.top/"
DRY_RUN=false
TEMP_DIRS=()
info() { :; }; warn() { :; }; success() { echo "OK:\$*"; }; dim() { :; }
die() { echo "DIE:\$*"; exit 99; }
id() { return 1; }
fetch_file() {
    local dest="\$1"
    if [[ "\$dest" == *.sha256 ]]; then
        cp "$workdir/srv/inspect_1.2.3_linux_amd64.tar.gz.sha256" "\$dest"
    else
        cp "$workdir/srv/inspect_1.2.3_linux_amd64.tar.gz" "\$dest"
    fi
}
EOF
        printf '%s\n' "$VV_SRC"
        printf '%s\n' "$DVR_SRC"
        printf 'download_and_verify_release 1.2.3 amd64\n'
    } >"$probe"
    out="$(bash "$probe" 2>&1)"; rc=$?
    rm -f "$probe"
    if [[ $rc -eq 0 ]] \
        && [[ -x "$workdir/releases/1.2.3/bin/inspect-api" ]] \
        && [[ -f "$workdir/releases/1.2.3/frontend/server.js" ]] \
        && [[ -f "$workdir/releases/1.2.3/database/database-init-complete.sql" ]] \
        && [[ -f "$workdir/releases/1.2.3/VERSION" ]]; then
        ok "download_and_verify_release 校验 SHA256 并解压落盘关键产物"
    else
        ng "合法 Release 落盘校验失败" "rc=$rc out=$out"
    fi

    # 11c: 缺少 frontend/server.js 必须拒绝落盘
    rm -f "$src_pkg/frontend/server.js"
    ( cd "$workdir/pkg" && tar -czf "$workdir/srv/inspect_1.2.3_linux_amd64.tar.gz" "inspect_1.2.3_linux_amd64" )
    ( cd "$workdir/srv" && sha256sum "inspect_1.2.3_linux_amd64.tar.gz" > "inspect_1.2.3_linux_amd64.tar.gz.sha256" )
    rm -rf "$workdir/releases/1.2.3"
    probe="$(mktemp)"
    {
        cat <<EOF
REPO_SLUG="Izumi0527/inspect"
APP_USER="inspect"
APP_RELEASES="$workdir/releases"
GH_PROXY=""
DRY_RUN=false
TEMP_DIRS=()
info() { :; }; warn() { :; }; success() { :; }; dim() { :; }
die() { echo "DIE:\$*"; exit 99; }
id() { return 1; }
fetch_file() {
    local dest="\$1"
    if [[ "\$dest" == *.sha256 ]]; then
        cp "$workdir/srv/inspect_1.2.3_linux_amd64.tar.gz.sha256" "\$dest"
    else
        cp "$workdir/srv/inspect_1.2.3_linux_amd64.tar.gz" "\$dest"
    fi
}
EOF
        printf '%s\n' "$VV_SRC"
        printf '%s\n' "$DVR_SRC"
        printf 'download_and_verify_release 1.2.3 amd64\n'
    } >"$probe"
    out="$(bash "$probe" 2>&1)"; rc=$?
    rm -f "$probe"
    if [[ $rc -eq 99 ]] && grep -q '缺少关键文件: frontend/server.js' <<<"$out" && [[ ! -d "$workdir/releases/1.2.3" ]]; then
        ok "download_and_verify_release 拦截缺少 frontend/server.js 的残缺 Release 包"
    else
        ng "残缺 Release 包未被拦截" "rc=$rc out=$out"
    fi
    rm -rf "$workdir"
fi

# 12. 软链原子切换与失败回滚
if [[ -z "$SCS_SRC" || -z "$RB_SRC" ]]; then
    ng "未能提取 switch_current_symlink() / rollback_upgrade()"
else
    workdir="$(mktemp -d)"
    mkdir -p "$workdir/releases/1.2.0" "$workdir/releases/1.3.0"
    probe="$(mktemp)"
    {
        cat <<EOF
APP_USER="inspect"
APP_CURRENT="$workdir/current"
BACKEND_UNIT="inspect-backend"
FRONTEND_UNIT="inspect-frontend"
PREV_TARGET="$workdir/releases/1.2.0"
UNITS_MODIFIED=false
DRY_RUN=false
warn() { echo "WARN:\$*"; }
error() { echo "ERR:\$*"; }
die() { echo "DIE:\$*"; exit 99; }
id() { return 1; }
systemctl() { echo "SYSTEMCTL:\$*"; return 0; }
EOF
        printf '%s\n%s\n' "$SCS_SRC" "$RB_SRC"
        printf 'switch_current_symlink "%s/releases/1.2.0"\n' "$workdir"
        printf 'switch_current_symlink "%s/releases/1.3.0"\n' "$workdir"
        printf 'echo "BEFORE=$(readlink "%s/current")"\n' "$workdir"
        printf 'rollback_upgrade "health failed"\n'
    } >"$probe"
    out="$(bash "$probe" 2>&1)"; rc=$?
    rm -f "$probe"
    after_target="$(readlink "$workdir/current" 2>/dev/null || true)"
    rm -rf "$workdir"
    if [[ $rc -eq 99 ]] \
        && grep -q 'BEFORE=.*1\.3\.0' <<<"$out" \
        && [[ "$after_target" == *"1.2.0" ]] \
        && grep -q 'SYSTEMCTL:restart inspect-backend' <<<"$out" \
        && grep -q 'SYSTEMCTL:restart inspect-frontend' <<<"$out"; then
        ok "ln -sfn 原子切换及失败后 1 秒切回 PREV_TARGET 并重启前后端服务"
    else
        ng "软链切换或回滚逻辑异常" "rc=$rc after=$after_target out=$out"
    fi

    # 12b: 旧源码部署首次迁移升级失败（PREV_HAD_CURRENT=false, PREV_TARGET=""）清理新建软链且不误删目标目录外内容
    workdir="$(mktemp -d)"
    mkdir -p "$workdir/releases/1.1.0" "$workdir/legacy"
    touch "$workdir/releases/1.1.0/marker" "$workdir/legacy/keep.txt"
    probe="$(mktemp)"
    {
        cat <<EOF
APP_USER="inspect"
APP_RELEASES="$workdir/releases"
APP_CURRENT="$workdir/current"
BACKEND_UNIT="inspect-backend"
FRONTEND_UNIT="inspect-frontend"
PREV_HAD_CURRENT=false
PREV_TARGET=""
UNITS_MODIFIED=false
DRY_RUN=false
warn() { echo "WARN:\$*"; }
error() { echo "ERR:\$*"; }
die() { echo "DIE:\$*"; exit 99; }
id() { return 1; }
systemctl() { echo "SYSTEMCTL:\$*"; return 0; }
EOF
        printf '%s\n%s\n' "$SCS_SRC" "$RB_SRC"
        printf 'switch_current_symlink "%s/releases/1.1.0"\n' "$workdir"
        printf 'echo "BEFORE=$(readlink "%s/current")"\n' "$workdir"
        printf 'rollback_upgrade "first migration failed"\n'
    } >"$probe"
    out="$(bash "$probe" 2>&1)"; rc=$?
    rm -f "$probe"
    if [[ $rc -eq 99 ]] \
        && grep -q 'BEFORE=.*1\.1\.0' <<<"$out" \
        && [[ ! -L "$workdir/current" && ! -e "$workdir/current" ]] \
        && [[ -d "$workdir/releases/1.1.0" && -f "$workdir/releases/1.1.0/marker" ]] \
        && [[ -f "$workdir/legacy/keep.txt" ]] \
        && grep -q '已清理首次迁移新建的软链' <<<"$out" \
        && grep -q 'SYSTEMCTL:restart inspect-backend' <<<"$out" \
        && grep -q 'SYSTEMCTL:restart inspect-frontend' <<<"$out"; then
        ok "首次迁移升级失败（PREV_HAD_CURRENT=false）清理新建 current 软链且保留目标与其他目录"
    else
        ng "首次迁移回滚未正确清理软链或误删目录" "rc=$rc out=$out"
    fi
    rm -rf "$workdir"
fi

# 13. cleanup_old_releases（保留最近 N 版且绝不删当前版）
if [[ -z "$COR_SRC" ]]; then
    ng "未能提取 cleanup_old_releases()"
else
    # 13a: current 指向最新 1.3.0，keep=2 -> 留 1.3.0 / 1.2.0，删 1.1.0 / 1.0.0
    workdir="$(mktemp -d)"
    mkdir -p "$workdir/releases/1.0.0" "$workdir/releases/1.1.0" "$workdir/releases/1.2.0" "$workdir/releases/1.3.0"
    ln -sfn "$workdir/releases/1.3.0" "$workdir/current"
    probe="$(mktemp)"
    {
        cat <<EOF
APP_RELEASES="$workdir/releases"
APP_CURRENT="$workdir/current"
KEEP_RELEASES=2
DRY_RUN=false
dim() { :; }
EOF
        printf '%s\n%s\n' "$IPI_SRC" "$COR_SRC"
        printf 'cleanup_old_releases 2\n'
    } >"$probe"
    bash "$probe" >/dev/null 2>&1
    rm -f "$probe"
    if [[ -d "$workdir/releases/1.3.0" && -d "$workdir/releases/1.2.0" \
        && ! -e "$workdir/releases/1.1.0" && ! -e "$workdir/releases/1.0.0" ]]; then
        ok "cleanup_old_releases 保留最近 2 个版本并清理更早版本"
    else
        ng "cleanup_old_releases 未正确清理旧版本" "$(ls -1 "$workdir/releases")"
    fi
    rm -rf "$workdir"

    # 13b: current 指向旧版 1.0.0，keep=2 -> 绝不删除当前软链指向版本 1.0.0
    workdir="$(mktemp -d)"
    mkdir -p "$workdir/releases/1.0.0" "$workdir/releases/1.1.0" "$workdir/releases/1.2.0" "$workdir/releases/1.3.0"
    ln -sfn "$workdir/releases/1.0.0" "$workdir/current"
    probe="$(mktemp)"
    {
        cat <<EOF
APP_RELEASES="$workdir/releases"
APP_CURRENT="$workdir/current"
KEEP_RELEASES=2
DRY_RUN=false
dim() { :; }
EOF
        printf '%s\n%s\n' "$IPI_SRC" "$COR_SRC"
        printf 'cleanup_old_releases 2\n'
    } >"$probe"
    bash "$probe" >/dev/null 2>&1
    rm -f "$probe"
    if [[ -d "$workdir/releases/1.0.0" && -d "$workdir/releases/1.3.0" && -d "$workdir/releases/1.2.0" \
        && ! -e "$workdir/releases/1.1.0" ]]; then
        ok "cleanup_old_releases 严禁删除当前软链指向版本（即使其为较老版本）"
    else
        ng "cleanup_old_releases 误删当前版本或保留数量异常" "$(ls -1 "$workdir/releases")"
    fi
    rm -rf "$workdir"
fi

# 13c. cleanup_old_upgrade_backups（仅清理升级前快照并保留最近 N 份，绝不触碰每日备份）
if [[ -z "$COUB_SRC" ]]; then
    ng "未能提取 cleanup_old_upgrade_backups()"
else
    workdir="$(mktemp -d)"
    mkdir -p "$workdir/backups"
    for ts in 20260101_010000 20260102_010000 20260103_010000 20260104_010000 20260105_010000; do
        : >"$workdir/backups/inspect-pre-upgrade-${ts}.dump"
    done
    : >"$workdir/backups/inspect_20260101_023000.dump"

    probe="$(mktemp)"
    {
        cat <<EOF
BACKUP_DIR="$workdir/backups"
KEEP_BACKUPS=3
DRY_RUN=true
dim() { echo "\$*"; }
EOF
        printf '%s\n%s\n' "$IPI_SRC" "$COUB_SRC"
        printf 'cleanup_old_upgrade_backups 3\n'
    } >"$probe"
    dry_out="$(bash "$probe" 2>&1)"
    rm -f "$probe"
    if grep -q '\[dry-run\]' <<<"$dry_out" \
        && [[ -f "$workdir/backups/inspect-pre-upgrade-20260101_010000.dump" \
        && -f "$workdir/backups/inspect-pre-upgrade-20260102_010000.dump" ]]; then
        ok "cleanup_old_upgrade_backups 在 DRY_RUN=true 时仅打印不删除"
    else
        ng "cleanup_old_upgrade_backups DRY_RUN 行为异常" "$dry_out"
    fi

    probe="$(mktemp)"
    {
        cat <<EOF
BACKUP_DIR="$workdir/backups"
KEEP_BACKUPS=3
DRY_RUN=false
dim() { :; }
EOF
        printf '%s\n%s\n' "$IPI_SRC" "$COUB_SRC"
        printf 'cleanup_old_upgrade_backups 3\n'
    } >"$probe"
    bash "$probe" >/dev/null 2>&1
    rm -f "$probe"
    if [[ -f "$workdir/backups/inspect-pre-upgrade-20260105_010000.dump" \
        && -f "$workdir/backups/inspect-pre-upgrade-20260104_010000.dump" \
        && -f "$workdir/backups/inspect-pre-upgrade-20260103_010000.dump" \
        && ! -e "$workdir/backups/inspect-pre-upgrade-20260102_010000.dump" \
        && ! -e "$workdir/backups/inspect-pre-upgrade-20260101_010000.dump" \
        && -f "$workdir/backups/inspect_20260101_023000.dump" ]]; then
        ok "cleanup_old_upgrade_backups 仅保留最近 3 份升级快照并完好保留每日备份"
    else
        ng "cleanup_old_upgrade_backups 清理结果异常" "$(ls -1 "$workdir/backups")"
    fi
    rm -rf "$workdir"
fi

# 14. confirm 非 TTY 拒绝防 SIGTTIN（inspect-installer.sh 与 uninstall.sh）
CF_SRC="$(extract_fn confirm)"
UCF_SRC="$(extract_uninstall_fn confirm)"
for pair in "inspect-installer.sh|$CF_SRC" "uninstall.sh|$UCF_SRC"; do
    label="${pair%%|*}"
    src="${pair#*|}"
    if [[ -z "$src" ]]; then
        ng "${label} 未能提取 confirm()"
        continue
    fi
    probe="$(mktemp)"
    {
        printf 'ASSUME_YES=false\nDRY_RUN=false\nerror() { echo "ERR:$*"; }\n'
        printf '%s\n' "$src"
        printf 'confirm "继续？"\n'
    } >"$probe"
    out="$(bash "$probe" </dev/null 2>&1)"; rc=$?
    rm -f "$probe"
    if [[ $rc -ne 0 ]] && grep -q 'stdin 不可交互' <<<"$out"; then
        ok "${label} confirm() 在非 TTY stdin 下拒绝执行（防 SIGTTIN 挂起）"
    else
        ng "${label} confirm() 未拦截非 TTY stdin" "rc=$rc out=$out"
    fi
done

printf '\n\033[36m核心基建契约与卸载适配（静态断言）\033[0m\n'

grep -q 'BACKEND_PORT="${BACKEND_PORT:-18080}"' "$TARGET" \
    && grep -q 'FRONTEND_PORT="${FRONTEND_PORT:-3000}"' "$TARGET" \
    && ok "端口默认常量与方案 B 对齐（BACKEND_PORT=18080, FRONTEND_PORT=3000）" \
    || ng "端口默认常量不符合方案 B"

grep -q 'ExecStart=/usr/bin/node server.js' "$TARGET" \
    && grep -q 'WorkingDirectory=${APP_CURRENT}/frontend' "$TARGET" \
    && grep -q 'ExecStart=${APP_CURRENT}/bin/inspect-api' "$TARGET" \
    && grep -q 'AmbientCapabilities=CAP_NET_BIND_SERVICE CAP_NET_RAW' "$TARGET" \
    && ok "systemd 单元指向 /opt/inspect/current 且前端使用 node server.js、后端保留 CAP_NET_RAW" \
    || ng "systemd 单元配置缺少关键契约"

grep -q 'timeout --foreground' "$TARGET" \
    && grep -q 'flock -n 9' "$TARGET" \
    && grep -q 'pg_restore --list' "$TARGET" \
    && ok "保留 timeout --foreground、flock 并发锁与 pg_restore --list 备份校验" \
    || ng "缺少关键运维安全网"

grep -q 'APP_RELEASES' "$UNINSTALL_TARGET" \
    && grep -q 'APP_CURRENT' "$UNINSTALL_TARGET" \
    && grep -q 'inspect-installer.sh' "$UNINSTALL_TARGET" \
    && ok "uninstall.sh 已适配清理 /opt/inspect/releases 与 /opt/inspect/current 软链" \
    || ng "uninstall.sh 未完整适配新布局"

if ! grep -qiE 'prometheus|grafana' "$TARGET" && ! grep -qiE 'prometheus|grafana' "$UNINSTALL_TARGET"; then
    ok "inspect-installer.sh 与 uninstall.sh 不再包含 prometheus / grafana 外部监控安装逻辑"
else
    ng "inspect-installer.sh 或 uninstall.sh 仍残留 prometheus / grafana 引用"
fi

grep -q 'RETENTION_DAYS=7' "$TARGET" \
    && ok "backup-db.sh 模板默认每日备份保留天数已设为 RETENTION_DAYS=7" \
    || ng "backup-db.sh 模板缺少 RETENTION_DAYS=7"

grep -qE '^\s*dateext\s*$' "$TARGET" \
    && grep -qE '^\s*dateformat -%Y%m%d_%H%M%S\s*$' "$TARGET" \
    && ok "logrotate 模板已启用 dateext 与 dateformat -%Y%m%d_%H%M%S" \
    || ng "logrotate 模板缺少 dateext 或 dateformat -%Y%m%d_%H%M%S"

grep -qE 'CURL_RETRY_OPTS=.*--speed-limit.*--speed-time' "$TARGET" \
    && grep -q 'CURL_API_OPTS=' "$TARGET" \
    && ok "CURL_RETRY_OPTS 已配置低速熔断（--speed-limit / --speed-time）且已定义 CURL_API_OPTS" \
    || ng "CURL_RETRY_OPTS 缺少低速熔断或未定义 CURL_API_OPTS"

FF_SRC="$(extract_fn fetch_file)"
BBU_SRC="$(extract_fn backup_before_upgrade)"
if grep -q 'heartbeat_start' <<<"$FF_SRC" && grep -q 'heartbeat_stop' <<<"$FF_SRC" \
    && grep -q 'heartbeat_start' <<<"$BBU_SRC" && grep -q 'heartbeat_stop' <<<"$BBU_SRC"; then
    ok "fetch_file 与 backup_before_upgrade 已启用 heartbeat_start / heartbeat_stop"
else
    ng "fetch_file 或 backup_before_upgrade 缺少 heartbeat_start / heartbeat_stop"
fi

info_line="$(grep -n 'Inspect 安装/升级器启动' "$TARGET" | head -1 | cut -d: -f1)"
resolve_call_line="$(grep -n 'TARGET_VERSION="$(resolve_release_version' "$TARGET" | head -1 | cut -d: -f1)"
if [[ -n "$info_line" && -n "$resolve_call_line" && "$info_line" -lt "$resolve_call_line" ]]; then
    ok "main() 在调用 resolve_release_version 前已输出启动提示"
else
    ng "main() 未在 resolve_release_version 前输出启动提示" "info_line=${info_line:-none} resolve_call_line=${resolve_call_line:-none}"
fi

printf '\n'
if [[ "$FAIL" -gt 0 ]]; then
    printf '\033[31m失败 %d 项\033[0m，通过 %d 项\n' "$FAIL" "$PASS"
    exit 1
fi
printf '\033[32m全部通过\033[0m（%d 项）\n' "$PASS"
