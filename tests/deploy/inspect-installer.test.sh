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
    && grep -q -- '--data-dir' <<<"$help_out" \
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

printf '\n\033[36m数据盘自动探测与 --data-dir 挂载支持\033[0m\n'

NVDD_SRC="$(extract_fn normalize_and_validate_data_dir)"
DCDD_SRC="$(extract_fn detect_candidate_data_dir)"
RIDD_SRC="$(extract_fn resolve_install_data_dir)"
SDDM_SRC="$(extract_fn setup_data_dir_mounts)"
CDY_SRC="$(extract_fn confirm_default_yes)"
WMB_SRC="$(extract_fn write_managed_block)"

if [[ -z "$NVDD_SRC" || -z "$DCDD_SRC" || -z "$RIDD_SRC" || -z "$SDDM_SRC" || -z "$CDY_SRC" || -z "$WMB_SRC" ]]; then
    ng "未能提取 --data-dir 相关核心函数"
else
    # 15a. 直接测试 confirm_default_yes（ASSUME_YES / DRY_RUN / 非 TTY / 关闭输入 EOF）
    probe="$(mktemp)"
    {
        cat <<'EOF'
error() { echo "ERR:$*" >&2; }
EOF
        printf '%s\n' "$CDY_SRC"
        cat <<'EOF'
ASSUME_YES=true; DRY_RUN=false
confirm_default_yes "测试1" </dev/null; echo "YES_RC=$?"
ASSUME_YES=false; DRY_RUN=true
confirm_default_yes "测试2" </dev/null; echo "DRY_RC=$?"
ASSUME_YES=false; DRY_RUN=false
confirm_default_yes "测试3" </dev/null; echo "NONTTY_RC=$?"
( exec <&-; confirm_default_yes "测试4" ); echo "EOF_RC=$?"
EOF
    } >"$probe"
    out="$(bash "$probe" 2>&1)"; rc=$?
    rm -f "$probe"
    if [[ $rc -eq 0 ]] \
        && grep -q 'YES_RC=0' <<<"$out" \
        && grep -q 'DRY_RC=0' <<<"$out" \
        && grep -q 'NONTTY_RC=1' <<<"$out" \
        && grep -q 'EOF_RC=1' <<<"$out"; then
        ok "confirm_default_yes 在 ASSUME_YES/DRY_RUN 返回 0，非 TTY 与关闭输入 EOF 返回 1"
    else
        ng "confirm_default_yes 行为异常" "rc=$rc out=$out"
    fi

    # 15b. parse_args --data-dir 解析与互斥校验
    probe="$(mktemp)"
    {
        cat <<'EOF'
DOMAIN=""; REQUESTED_VERSION="latest"; MODE="auto"; GH_PROXY="https://ghfast.top/"
KEEP_RELEASES="2"; KEEP_BACKUPS="3"; PG_DATA_DISK=""; DATA_DIR_ARG=""; DATA_DIR=""; DATA_DIR_DISABLED=false
SKIP_FIREWALL=false; SKIP_BACKUP=false; FORCE=false; DRY_RUN=false; ASSUME_YES=false; HELP=false
die() { echo "DIE:$*"; exit 99; }
EOF
        printf '%s\n%s\n%s\n%s\n' "$IPI_SRC" "$VD_SRC" "$NVDD_SRC" "$PA_SRC"
        printf 'parse_args --data-dir /data/; echo "DD=$DATA_DIR DIS=$DATA_DIR_DISABLED"\n'
    } >"$probe"
    out="$(bash "$probe" 2>&1)"; rc=$?
    rm -f "$probe"
    if [[ $rc -eq 0 ]] && grep -q 'DD=/data DIS=false' <<<"$out"; then
        ok "parse_args 正确解析 --data-dir /data/ 并规范化为 /data"
    else
        ng "parse_args 解析 --data-dir 失败" "rc=$rc out=$out"
    fi

    probe="$(mktemp)"
    {
        cat <<'EOF'
DOMAIN=""; REQUESTED_VERSION="latest"; MODE="auto"; GH_PROXY="https://ghfast.top/"
KEEP_RELEASES="2"; KEEP_BACKUPS="3"; PG_DATA_DISK=""; DATA_DIR_ARG=""; DATA_DIR=""; DATA_DIR_DISABLED=false
SKIP_FIREWALL=false; SKIP_BACKUP=false; FORCE=false; DRY_RUN=false; ASSUME_YES=false; HELP=false
die() { echo "DIE:$*"; exit 99; }
EOF
        printf '%s\n%s\n%s\n%s\n' "$IPI_SRC" "$VD_SRC" "$NVDD_SRC" "$PA_SRC"
        printf 'parse_args --data-dir NONE; echo "DD=[$DATA_DIR] DIS=$DATA_DIR_DISABLED"\n'
    } >"$probe"
    out="$(bash "$probe" 2>&1)"; rc=$?
    rm -f "$probe"
    if [[ $rc -eq 0 ]] && grep -q 'DD=\[\] DIS=true' <<<"$out"; then
        ok "parse_args 正确解析 --data-dir NONE 并设置 DATA_DIR_DISABLED=true"
    else
        ng "parse_args 解析 --data-dir NONE 失败" "rc=$rc out=$out"
    fi

    for bad_dd_args in "--data-dir" "--data-dir /data --pg-data-disk /dev/sdb" "--data-dir /data,rw"; do
        probe="$(mktemp)"
        {
            cat <<'EOF'
set -Eeuo pipefail
DOMAIN=""; REQUESTED_VERSION="latest"; MODE="auto"; GH_PROXY="https://ghfast.top/"
KEEP_RELEASES="2"; KEEP_BACKUPS="3"; PG_DATA_DISK=""; DATA_DIR_ARG=""; DATA_DIR=""; DATA_DIR_DISABLED=false
SKIP_FIREWALL=false; SKIP_BACKUP=false; FORCE=false; DRY_RUN=false; ASSUME_YES=false; HELP=false
die() { echo "DIE:$*" >&2; exit 99; }
EOF
            printf '%s\n%s\n%s\n%s\n' "$IPI_SRC" "$VD_SRC" "$NVDD_SRC" "$PA_SRC"
            printf 'parse_args %s\n' "$bad_dd_args"
        } >"$probe"
        out="$(bash "$probe" 2>&1)"; rc=$?
        rm -f "$probe"
        [[ $rc -eq 99 ]] \
            && ok "parse_args 拒绝非法 --data-dir 组合: ${bad_dd_args}" \
            || ng "parse_args 未拒绝非法 --data-dir 组合: ${bad_dd_args}" "rc=$rc out=$out"
    done

    # 16. normalize_and_validate_data_dir 规范化与安全拦截
    probe="$(mktemp)"
    {
        printf 'die() { echo "DIE:$*"; exit 99; }\n%s\n' "$NVDD_SRC"
        printf 'echo "N1=$(normalize_and_validate_data_dir /data///)"\n'
        printf 'echo "N2=$(normalize_and_validate_data_dir /mnt/disk-01/)"\n'
    } >"$probe"
    out="$(bash "$probe" 2>&1)"; rc=$?
    rm -f "$probe"
    if [[ $rc -eq 0 ]] && grep -q 'N1=/data' <<<"$out" && grep -q 'N2=/mnt/disk-01' <<<"$out"; then
        ok "normalize_and_validate_data_dir 正确去除末尾多余斜杠"
    else
        ng "normalize_and_validate_data_dir 规范化失败" "rc=$rc out=$out"
    fi

    for bad_dir in "/" "/data dir" "/data,opt" "/data,rw" "/data#comment" "/data;id" "/data/../etc" "/data/." "/data//sub" "data" "/etc" "/etc/inspect" "/opt" "/opt/inspect" "/opt/inspect/data" "/var/lib/postgresql" "/var/log/x" "/usr/local/data" "/home/data" "/proc/1" "/tmp" "/tmp/evil"; do
        probe="$(mktemp)"
        {
            printf 'die() { echo "DIE:$*"; exit 99; }\n%s\n' "$NVDD_SRC"
            printf 'normalize_and_validate_data_dir %q\n' "$bad_dir"
        } >"$probe"
        out="$(bash "$probe" 2>&1)"; rc=$?
        rm -f "$probe"
        [[ $rc -eq 99 ]] \
            && ok "normalize_and_validate_data_dir 拦截危险路径: ${bad_dir}" \
            || ng "normalize_and_validate_data_dir 未拦截: ${bad_dir}" "rc=$rc out=$out"
    done

    # 17. detect_candidate_data_dir 探测逻辑（匹配 findmnt -rn -o TARGET,FSTYPE,SOURCE,OPTIONS）
    probe="$(mktemp)"
    {
        cat <<'EOF'
findmnt() {
    if [[ "$*" == *"-o SOURCE /"* ]]; then
        echo "/dev/sda1"
        return 0
    fi
    cat <<'MNT'
/ ext4 /dev/sda1 rw,relatime
/boot/efi ext4 /dev/sda2 rw,relatime
/var/lib ext4 /dev/sda1[/var/lib] rw,relatime
/mnt/bind ext4 /dev/sdb1[/sub] rw,relatime
/mnt/ro ext4 /dev/sdg1 ro,relatime
/mnt/rootbind ext4 /dev/sda1 rw,relatime
/mnt/small ext4 /dev/sdc1 rw,relatime
/mnt/huge xfs /dev/sdd1 rw,relatime
/data ext4 /dev/sde1 rw,relatime
MNT
}
df() {
    local target="${@: -1}"
    case "$target" in
        /mnt/small) printf 'Avail\n5G\n' ;;
        /mnt/huge)  printf 'Avail\n500G\n' ;;
        /data)      printf 'Avail\n80G\n' ;;
        *)          printf 'Avail\n100G\n' ;;
    esac
}
EOF
        printf '%s\n' "$DCDD_SRC"
        printf 'echo "C1=$(detect_candidate_data_dir)"\n'
    } >"$probe"
    out="$(bash "$probe" 2>&1)"; rc=$?
    rm -f "$probe"
    if [[ $rc -eq 0 ]] && grep -q 'C1=/data|ext4|80' <<<"$out"; then
        ok "detect_candidate_data_dir 优先选择 /data"
    else
        ng "detect_candidate_data_dir 未优先选择 /data" "rc=$rc out=$out"
    fi

    probe="$(mktemp)"
    {
        cat <<'EOF'
findmnt() {
    if [[ "$*" == *"-o SOURCE /"* ]]; then
        echo "/dev/sda1"
        return 0
    fi
    cat <<'MNT'
/ ext4 /dev/sda1 rw,relatime
/opt/inspect ext4 /dev/sdb1 rw,relatime
/mnt/bind ext4 /dev/sdc1[/sub] rw,relatime
/data ext4 /dev/sdg1 ro,relatime
/mnt/rootbind ext4 /dev/sda1 rw,relatime
/mnt/small ext4 /dev/sdd1 rw,relatime
/mnt/disk1 ext4 /dev/sde1 rw,relatime
/mnt/disk2 xfs /dev/sdf1 rw,relatime
MNT
}
df() {
    local target="${@: -1}"
    case "$target" in
        /mnt/small) printf 'Avail\n8G\n' ;;
        /mnt/disk1) printf 'Avail\n50G\n' ;;
        /mnt/disk2) printf 'Avail\n200G\n' ;;
        *)          printf 'Avail\n100G\n' ;;
    esac
}
EOF
        printf '%s\n' "$DCDD_SRC"
        printf 'echo "C2=$(detect_candidate_data_dir)"\n'
    } >"$probe"
    out="$(bash "$probe" 2>&1)"; rc=$?
    rm -f "$probe"
    if [[ $rc -eq 0 ]] && grep -q 'C2=/mnt/disk2|xfs|200' <<<"$out"; then
        ok "detect_candidate_data_dir 跳过系统目录/bind/ro/同源根盘与 <10G 分区并选最大 rw 分区"
    else
        ng "detect_candidate_data_dir 选最大分区或 ro/同源跳过逻辑异常" "rc=$rc out=$out"
    fi

    probe="$(mktemp)"
    {
        cat <<'EOF'
findmnt() {
    if [[ "$*" == *"-o SOURCE /"* ]]; then
        echo "/dev/sda1"
        return 0
    fi
    printf '/ ext4 /dev/sda1 rw,relatime\n/boot ext4 /dev/sda2 rw,relatime\n/mnt/ro ext4 /dev/sdb1 ro,nosuid\n/mnt/same ext4 /dev/sda1 rw,relatime\n'
}
df() { printf 'Avail\n100G\n'; }
EOF
        printf '%s\n' "$DCDD_SRC"
        printf 'echo "C3=[$(detect_candidate_data_dir)]"\n'
    } >"$probe"
    out="$(bash "$probe" 2>&1)"; rc=$?
    rm -f "$probe"
    if [[ $rc -eq 0 ]] && grep -q 'C3=\[\]' <<<"$out"; then
        ok "detect_candidate_data_dir 无可用独立 rw 数据盘时返回空"
    else
        ng "detect_candidate_data_dir 无数据盘时未返回空" "rc=$rc out=$out"
    fi

    # 18. resolve_install_data_dir 决策分支
    work_dd="$(mktemp -d)"
    mkdir -p "$work_dd/data_empty" "$work_dd/data_nonempty/postgresql"
    touch "$work_dd/data_nonempty/postgresql/PG_VERSION"

    probe="$(mktemp)"
    {
        cat <<EOF
info() { echo "INFO:\$*"; }
warn() { echo "WARN:\$*"; }
dim()  { echo "DIM:\$*"; }
die()  { echo "DIE:\$*"; exit 99; }
DATA_DIR_DISABLED=false; PG_DATA_DISK=""; DATA_DIR=""; DRY_RUN=false; ASSUME_YES=true
detect_candidate_data_dir() { echo "${work_dd}/data_empty|ext4|120"; }
findmnt() { return 1; }
EOF
        printf '%s\n%s\n' "$NVDD_SRC" "$RIDD_SRC"
        printf 'resolve_install_data_dir; echo "OUT_YES=$DATA_DIR"\n'
    } >"$probe"
    out="$(bash "$probe" 2>&1)"; rc=$?
    rm -f "$probe"
    if [[ $rc -eq 0 ]] && grep -q "OUT_YES=${work_dd}/data_empty" <<<"$out"; then
        ok "resolve_install_data_dir 在 --yes 模式下自动启用探测到的数据盘"
    else
        ng "resolve_install_data_dir --yes 自动启用异常" "rc=$rc out=$out"
    fi

    probe="$(mktemp)"
    {
        cat <<EOF
info() { echo "INFO:\$*"; }
warn() { echo "WARN:\$*"; }
dim()  { echo "DIM:\$*"; }
die()  { echo "DIE:\$*"; exit 99; }
DATA_DIR_DISABLED=false; PG_DATA_DISK=""; DATA_DIR=""; DRY_RUN=false; ASSUME_YES=false
detect_candidate_data_dir() { echo "${work_dd}/data_nonempty|ext4|120"; }
findmnt() { return 1; }
EOF
        printf '%s\n%s\n' "$NVDD_SRC" "$RIDD_SRC"
        printf 'resolve_install_data_dir; echo "OUT_PG=[$DATA_DIR]"\n'
    } >"$probe"
    out="$(bash "$probe" 2>&1)"; rc=$?
    rm -f "$probe"
    if [[ $rc -eq 0 ]] && grep -q 'OUT_PG=\[\]' <<<"$out" && grep -q '已存在非空数据' <<<"$out"; then
        ok "resolve_install_data_dir 在存在非空 postgresql 目录时安全跳过自动挂载"
    else
        ng "resolve_install_data_dir 非空 postgresql 安全跳过异常" "rc=$rc out=$out"
    fi

    probe="$(mktemp)"
    {
        cat <<EOF
info() { echo "INFO:\$*"; }
warn() { echo "WARN:\$*"; }
dim()  { echo "DIM:\$*"; }
die()  { echo "DIE:\$*"; exit 99; }
DATA_DIR_DISABLED=false; PG_DATA_DISK=""; DATA_DIR=""; DRY_RUN=false; ASSUME_YES=false
detect_candidate_data_dir() { echo "${work_dd}/data_empty|ext4|120"; }
findmnt() { return 1; }
confirm_default_yes() { return 0; }
EOF
        printf '%s\n%s\n' "$NVDD_SRC" "$RIDD_SRC"
        printf 'resolve_install_data_dir; echo "OUT_Y=$DATA_DIR"\n'
        printf 'DATA_DIR=""; confirm_default_yes() { return 1; }\n'
        printf 'resolve_install_data_dir; echo "OUT_N=[$DATA_DIR]"\n'
    } >"$probe"
    out="$(bash "$probe" 2>&1)"; rc=$?
    rm -f "$probe"
    if [[ $rc -eq 0 ]] && grep -q "OUT_Y=${work_dd}/data_empty" <<<"$out" && grep -q 'OUT_N=\[\]' <<<"$out"; then
        ok "resolve_install_data_dir 交互确认 [Y/n] 接受与拒绝分支均正确"
    else
        ng "resolve_install_data_dir 交互确认分支异常" "rc=$rc out=$out"
    fi

    probe="$(mktemp)"
    {
        cat <<EOF
info() { echo "INFO:\$*"; }
warn() { echo "WARN:\$*"; }
dim()  { echo "DIM:\$*"; }
die()  { echo "DIE:\$*"; exit 99; }
DATA_DIR_DISABLED=true; PG_DATA_DISK=""; DATA_DIR=""; DRY_RUN=false; ASSUME_YES=false
EOF
        printf '%s\n%s\n' "$NVDD_SRC" "$RIDD_SRC"
        printf 'resolve_install_data_dir; echo "OUT_DIS=[$DATA_DIR]"\n'
    } >"$probe"
    out="$(bash "$probe" 2>&1)"; rc=$?
    rm -f "$probe"
    if [[ $rc -eq 0 ]] && grep -q 'OUT_DIS=\[\]' <<<"$out" && grep -q -- '--data-dir none' <<<"$out"; then
        ok "resolve_install_data_dir 在 --data-dir none 时保持系统盘"
    else
        ng "resolve_install_data_dir --data-dir none 分支异常" "rc=$rc out=$out"
    fi

    # 18b. 显式 --data-dir 分支（不存在目录 die、符号链接指向 /opt/inspect 拦截、合法符号链接回写规范路径、根分区警告）
    probe="$(mktemp)"
    {
        cat <<EOF
info() { echo "INFO:\$*"; }
warn() { echo "WARN:\$*"; }
dim()  { echo "DIM:\$*"; }
die()  { echo "DIE:\$*"; exit 99; }
DATA_DIR_DISABLED=false; PG_DATA_DISK=""; DATA_DIR="${work_dd}/not_exist_dir"; DRY_RUN=false; ASSUME_YES=true
EOF
        printf '%s\n%s\n' "$NVDD_SRC" "$RIDD_SRC"
        printf 'resolve_install_data_dir\n'
    } >"$probe"
    out="$(bash "$probe" 2>&1)"; rc=$?
    rm -f "$probe"
    if [[ $rc -eq 99 ]] && grep -q '数据盘目录不存在' <<<"$out"; then
        ok "resolve_install_data_dir 在显式 --data-dir 目录不存在时 die 阻断"
    else
        ng "resolve_install_data_dir 不存在目录未阻断" "rc=$rc out=$out"
    fi

    mkdir -p "${work_dd}/real_data" "${work_dd}/bad_link_dir"
    ln -s "${work_dd}/real_data" "${work_dd}/link_valid"
    ln -s "/tmp" "${work_dd}/link_sys"
    real_data_canon="$(readlink -f "${work_dd}/real_data")"

    probe="$(mktemp)"
    {
        cat <<EOF
set -Eeuo pipefail
info() { echo "INFO:\$*"; }
warn() { echo "WARN:\$*"; }
dim()  { echo "DIM:\$*"; }
die()  { echo "DIE:\$*" >&2; exit 99; }
DATA_DIR_DISABLED=false; PG_DATA_DISK=""; DATA_DIR="${work_dd}/link_sys"; DRY_RUN=false; ASSUME_YES=true
EOF
        printf '%s\n%s\n' "$NVDD_SRC" "$RIDD_SRC"
        printf 'resolve_install_data_dir\n'
    } >"$probe"
    out="$(bash "$probe" 2>&1)"; rc=$?
    rm -f "$probe"
    if [[ $rc -eq 99 ]] && grep -q '不允许指向系统目录' <<<"$out"; then
        ok "resolve_install_data_dir 拦截指向系统目录(/tmp)的符号链接"
    else
        ng "resolve_install_data_dir 未拦截指向系统目录(/tmp)的符号链接" "rc=$rc out=$out"
    fi

    probe="$(mktemp)"
    {
        cat <<EOF
info() { echo "INFO:\$*"; }
warn() { echo "WARN:\$*"; }
dim()  { echo "DIM:\$*"; }
die()  { echo "DIE:\$*"; exit 99; }
findmnt() { echo "/"; }
DATA_DIR_DISABLED=false; PG_DATA_DISK=""; DATA_DIR="${work_dd}/link_valid"; DRY_RUN=false; ASSUME_YES=true
EOF
        printf '%s\n' "${NVDD_SRC/normalize_and_validate_data_dir/real_nvdd}"
        cat <<EOF
normalize_and_validate_data_dir() {
    if [[ "\$1" == "${work_dd}"* ]]; then printf '%s\n' "\$1"; else real_nvdd "\$1"; fi
}
EOF
        printf '%s\n' "$RIDD_SRC"
        printf 'resolve_install_data_dir; echo "OUT_CANON=$DATA_DIR"\n'
    } >"$probe"
    out="$(bash "$probe" 2>&1)"; rc=$?
    rm -f "$probe"
    if [[ $rc -eq 0 ]] && grep -q "OUT_CANON=${real_data_canon}" <<<"$out" && grep -q '当前位于根分区 / 上' <<<"$out"; then
        ok "resolve_install_data_dir 将合法符号链接回写为规范路径并在位于根分区时告警"
    else
        ng "resolve_install_data_dir 符号链接规范化或根分区告警异常" "rc=$rc out=$out"
    fi

    # 18c. 自动探测遇到宿主机 /var/lib/postgresql 非空时安全跳过
    mkdir -p "${work_dd}/host_pg"
    touch "${work_dd}/host_pg/PG_VERSION"
    RIDD_HOST_PG="${RIDD_SRC//\/var\/lib\/postgresql/${work_dd}/host_pg}"
    probe="$(mktemp)"
    {
        cat <<EOF
info() { echo "INFO:\$*"; }
warn() { echo "WARN:\$*"; }
dim()  { echo "DIM:\$*"; }
die()  { echo "DIE:\$*"; exit 99; }
DATA_DIR_DISABLED=false; PG_DATA_DISK=""; DATA_DIR=""; DRY_RUN=false; ASSUME_YES=true
detect_candidate_data_dir() { echo "${work_dd}/data_empty|ext4|120"; }
findmnt() { return 1; }
EOF
        printf '%s\n%s\n' "$NVDD_SRC" "$RIDD_HOST_PG"
        printf 'resolve_install_data_dir; echo "OUT_HOST_PG=[$DATA_DIR]"\n'
    } >"$probe"
    out="$(bash "$probe" 2>&1)"; rc=$?
    rm -f "$probe"
    if [[ $rc -eq 0 ]] && grep -q 'OUT_HOST_PG=\[\]' <<<"$out" && grep -q '已存在非空数据' <<<"$out"; then
        ok "resolve_install_data_dir 在宿主机 /var/lib/postgresql 非空时安全跳过自动挂载"
    else
        ng "resolve_install_data_dir 宿主机非空 postgresql 跳过异常" "rc=$rc out=$out"
    fi

    # 19. setup_data_dir_mounts（dry-run、部分已挂载重入、其他源跳过、失败逆序 umount+还原 fstab、符号链接拦截）
    NVDD_TEST_STUB='normalize_and_validate_data_dir() { printf "%s\n" "$1"; }'
    probe="$(mktemp)"
    {
        cat <<EOF
info() { echo "INFO:\$*"; }
warn() { echo "WARN:\$*"; }
dim()  { echo "DIM:\$*"; }
success() { echo "OK:\$*"; }
die()  { echo "DIE:\$*"; exit 99; }
run() { echo "RUN:\$*"; }
APP_ROOT="${work_dd}/app"
APP_DATA="${work_dd}/app/data"
APP_LOGS="${work_dd}/app/logs"
DATA_DIR="${work_dd}/data_empty"
DRY_RUN=true
findmnt() { return 1; }
EOF
        printf '%s\n%s\n%s\n' "$NVDD_TEST_STUB" "$WMB_SRC" "$SDDM_SRC"
        printf 'setup_data_dir_mounts %q\n' "${work_dd}/fstab_dry"
    } >"$probe"
    out="$(bash "$probe" 2>&1)"; rc=$?
    rm -f "$probe"
    if [[ $rc -eq 0 ]] && [[ ! -e "${work_dd}/fstab_dry" ]] && grep -q '写入受管配置块 INSPECT_DATA_DIR' <<<"$out" && grep -q 'RUN:mount --bind' <<<"$out"; then
        ok "setup_data_dir_mounts 在 --dry-run 下不修改 fstab 且预演 mount --bind"
    else
        ng "setup_data_dir_mounts --dry-run 行为异常" "rc=$rc out=$out"
    fi

    # 19b. 部分已挂载重入（2 个已挂载来自 DATA_DIR，2 个未挂载）-> 保留全部 4 条持久化记录
    printf '# original fstab\nUUID=1111 / ext4 defaults 0 1\n' >"${work_dd}/fstab_ok"
    probe="$(mktemp)"
    {
        cat <<EOF
info() { echo "INFO:\$*"; }
warn() { echo "WARN:\$*"; }
dim()  { echo "DIM:\$*"; }
success() { echo "OK:\$*"; }
die()  { echo "DIE:\$*"; exit 99; }
run() { "\$@"; }
APP_ROOT="${work_dd}/app"
APP_DATA="${work_dd}/app/data"
APP_LOGS="${work_dd}/app/logs"
DATA_DIR="${work_dd}/data_empty"
DRY_RUN=false
MOUNTED_LIST="${work_dd}/mounted_partial"
: >"\$MOUNTED_LIST"
findmnt() {
    local target="\${@: -1}"
    if [[ "\$*" == *"-o TARGET --target"* ]]; then
        echo "${work_dd}/data_empty"
        return 0
    fi
    if [[ "\$*" == *"-o SOURCE --target"* ]]; then
        echo "/dev/sdb1"
        return 0
    fi
    case "\$target" in
        /var/lib/postgresql)
            echo "${work_dd}/data_empty/postgresql"
            return 0
            ;;
        "${work_dd}/app/backups")
            echo "/dev/sdb1[/inspect-backups]"
            return 0
            ;;
        *)
            grep -F "|\${target}" "\$MOUNTED_LIST" | tail -1 | cut -d'|' -f1
            ;;
    esac
}
mount() {
    if [[ "\$1" == "--bind" ]]; then
        echo "\$2|\$3" >>"\$MOUNTED_LIST"
        return 0
    fi
    return 1
}
mkdir() {
    local args=()
    for a in "\$@"; do
        if [[ "\$a" == "/var/lib/postgresql" ]]; then
            args+=("${work_dd}/pg_dst")
        else
            args+=("\$a")
        fi
    done
    command mkdir "\${args[@]}"
}
EOF
        printf '%s\n%s\n%s\n' "$NVDD_TEST_STUB" "$WMB_SRC" "$SDDM_SRC"
        printf 'setup_data_dir_mounts %q\n' "${work_dd}/fstab_ok"
    } >"$probe"
    out="$(bash "$probe" 2>&1)"; rc=$?
    rm -f "$probe"
    if [[ $rc -eq 0 ]] \
        && grep -q '/var/lib/postgresql 已挂载至 .*保留持久化配置' <<<"$out" \
        && grep -q '^# ===== BEGIN INSPECT_DATA_DIR =====$' "${work_dd}/fstab_ok" \
        && ! grep -qE '^[[:space:]]+.*bind,x-systemd\.requires-mounts-for=' "${work_dd}/fstab_ok" \
        && [[ "$(grep -c 'bind,x-systemd\.requires-mounts-for=' "${work_dd}/fstab_ok")" -eq 4 ]] \
        && [[ "$(wc -l <"${work_dd}/mounted_partial" | tr -d ' ')" -eq 2 ]]; then
        ok "setup_data_dir_mounts 部分已挂载重入仅补挂剩余 2 项并保留全部 4 条 fstab 记录"
    else
        ng "setup_data_dir_mounts 部分已挂载重入异常" "rc=$rc out=$out fstab=$(cat "${work_dd}/fstab_ok")"
    fi

    # 19c. 已挂载其他存储源时跳过且不覆盖也不写冲突 fstab 行
    printf '# original fstab\nUUID=3333 / ext4 defaults 0 1\n' >"${work_dd}/fstab_other"
    probe="$(mktemp)"
    {
        cat <<EOF
info() { echo "INFO:\$*"; }
warn() { echo "WARN:\$*"; }
dim()  { echo "DIM:\$*"; }
success() { echo "OK:\$*"; }
die()  { echo "DIE:\$*"; exit 99; }
run() { "\$@"; }
APP_ROOT="${work_dd}/app_other"
APP_DATA="${work_dd}/app_other/data"
APP_LOGS="${work_dd}/app_other/logs"
DATA_DIR="${work_dd}/data_empty"
DRY_RUN=false
MOUNTED_LIST="${work_dd}/mounted_other"
: >"\$MOUNTED_LIST"
findmnt() {
    local target="\${@: -1}"
    if [[ "\$*" == *"-o TARGET --target"* || "\$*" == *"-o SOURCE --target"* ]]; then
        return 1
    fi
    if [[ "\$target" == "/var/lib/postgresql" ]]; then
        echo "/dev/nvme0n1p1"
        return 0
    fi
    grep -F "|\${target}" "\$MOUNTED_LIST" | tail -1 | cut -d'|' -f1
}
mount() {
    if [[ "\$1" == "--bind" ]]; then
        echo "\$2|\$3" >>"\$MOUNTED_LIST"
        return 0
    fi
    return 1
}
mkdir() {
    local args=()
    for a in "\$@"; do
        if [[ "\$a" == "/var/lib/postgresql" ]]; then
            args+=("${work_dd}/pg_dst_other")
        else
            args+=("\$a")
        fi
    done
    command mkdir "\${args[@]}"
}
EOF
        printf '%s\n%s\n%s\n' "$NVDD_TEST_STUB" "$WMB_SRC" "$SDDM_SRC"
        printf 'setup_data_dir_mounts %q\n' "${work_dd}/fstab_other"
    } >"$probe"
    out="$(bash "$probe" 2>&1)"; rc=$?
    rm -f "$probe"
    if [[ $rc -eq 0 ]] \
        && grep -q '已挂载其他存储（/dev/nvme0n1p1），跳过覆盖挂载' <<<"$out" \
        && ! grep -q '/var/lib/postgresql' "${work_dd}/fstab_other" \
        && [[ "$(grep -c 'bind,x-systemd\.requires-mounts-for=' "${work_dd}/fstab_other")" -eq 3 ]]; then
        ok "setup_data_dir_mounts 对已挂载其他存储的目录跳过且不写冲突 fstab 行"
    else
        ng "setup_data_dir_mounts 其他存储跳过异常" "rc=$rc out=$out"
    fi

    # 19d. 第 2 个目录 mount --bind 失败时逆序 umount 第 1 个目录并还原 fstab
    printf '# original fstab\nUUID=2222 / ext4 defaults 0 1' >"${work_dd}/fstab_fail"
    fstab_fail_orig="$(cat "${work_dd}/fstab_fail")"
    probe="$(mktemp)"
    {
        cat <<EOF
info() { echo "INFO:\$*"; }
warn() { echo "WARN:\$*"; }
dim()  { echo "DIM:\$*"; }
success() { echo "OK:\$*"; }
die()  { echo "DIE:\$*"; exit 99; }
run() { "\$@"; }
APP_ROOT="${work_dd}/app2"
APP_DATA="${work_dd}/app2/data"
APP_LOGS="${work_dd}/app2/logs"
DATA_DIR="${work_dd}/data_empty"
DRY_RUN=false
MOUNT_CALLS=0
MOUNTED_LIST="${work_dd}/mounted_fail"
UMOUNT_LOG="${work_dd}/umount_fail"
: >"\$MOUNTED_LIST"
: >"\$UMOUNT_LOG"
findmnt() {
    local target="\${@: -1}"
    if [[ "\$*" == *"-o TARGET --target"* || "\$*" == *"-o SOURCE --target"* ]]; then
        return 1
    fi
    grep -F "|\${target}" "\$MOUNTED_LIST" | tail -1 | cut -d'|' -f1
}
mount() {
    MOUNT_CALLS=\$((MOUNT_CALLS + 1))
    if [[ "\$MOUNT_CALLS" -eq 1 ]]; then
        echo "\$2|\$3" >>"\$MOUNTED_LIST"
        return 0
    fi
    return 1
}
umount() { echo "\$1" >>"\$UMOUNT_LOG"; return 0; }
mkdir() {
    local args=()
    for a in "\$@"; do
        if [[ "\$a" == "/var/lib/postgresql" ]]; then
            args+=("${work_dd}/pg_dst2")
        else
            args+=("\$a")
        fi
    done
    command mkdir "\${args[@]}"
}
EOF
        printf '%s\n%s\n%s\n' "$NVDD_TEST_STUB" "$WMB_SRC" "$SDDM_SRC"
        printf 'setup_data_dir_mounts %q\n' "${work_dd}/fstab_fail"
    } >"$probe"
    out="$(bash "$probe" 2>&1)"; rc=$?
    rm -f "$probe"
    if [[ $rc -eq 99 ]] \
        && grep -q '挂载失败或源核验未通过' <<<"$out" \
        && [[ "$(cat "${work_dd}/umount_fail")" == "/var/lib/postgresql" ]] \
        && [[ "$(cat "${work_dd}/fstab_fail")" == "$fstab_fail_orig" ]]; then
        ok "setup_data_dir_mounts 第 2 个目录失败时逆序 umount 已挂载项并还原 fstab"
    else
        ng "setup_data_dir_mounts 失败回滚异常" "rc=$rc out=$out umount=$(cat "${work_dd}/umount_fail")"
    fi

    # 19e. 源核验不匹配时逆序 umount 全部本次挂载项并还原 fstab
    printf '# original fstab\nUUID=4444 / ext4 defaults 0 1\n' >"${work_dd}/fstab_mismatch"
    probe="$(mktemp)"
    {
        cat <<EOF
info() { echo "INFO:\$*"; }
warn() { echo "WARN:\$*"; }
dim()  { echo "DIM:\$*"; }
success() { echo "OK:\$*"; }
die()  { echo "DIE:\$*"; exit 99; }
run() { "\$@"; }
APP_ROOT="${work_dd}/app3"
APP_DATA="${work_dd}/app3/data"
APP_LOGS="${work_dd}/app3/logs"
DATA_DIR="${work_dd}/data_empty"
DRY_RUN=false
MOUNTED_LIST="${work_dd}/mounted_mismatch"
UMOUNT_LOG="${work_dd}/umount_mismatch"
: >"\$MOUNTED_LIST"
: >"\$UMOUNT_LOG"
findmnt() {
    local target="\${@: -1}"
    if [[ "\$*" == *"-o TARGET --target"* || "\$*" == *"-o SOURCE --target"* ]]; then
        return 1
    fi
    if [[ "\$target" == "${work_dd}/app3/backups" ]] && grep -q "|\${target}" "\$MOUNTED_LIST"; then
        echo "/dev/wrong_source"
        return 0
    fi
    grep -F "|\${target}" "\$MOUNTED_LIST" | tail -1 | cut -d'|' -f1
}
mount() {
    echo "\$2|\$3" >>"\$MOUNTED_LIST"
    return 0
}
umount() { echo "\$1" >>"\$UMOUNT_LOG"; return 0; }
mkdir() {
    local args=()
    for a in "\$@"; do
        if [[ "\$a" == "/var/lib/postgresql" ]]; then
            args+=("${work_dd}/pg_dst3")
        else
            args+=("\$a")
        fi
    done
    command mkdir "\${args[@]}"
}
EOF
        printf '%s\n%s\n%s\n' "$NVDD_TEST_STUB" "$WMB_SRC" "$SDDM_SRC"
        printf 'setup_data_dir_mounts %q\n' "${work_dd}/fstab_mismatch"
    } >"$probe"
    out="$(bash "$probe" 2>&1)"; rc=$?
    rm -f "$probe"
    if [[ $rc -eq 99 ]] \
        && grep -q '挂载失败或源核验未通过' <<<"$out" \
        && [[ "$(cat "${work_dd}/umount_mismatch")" == $'/opt/inspect/backups\n/var/lib/postgresql' || "$(cat "${work_dd}/umount_mismatch")" == "${work_dd}/app3/backups"$'\n'"/var/lib/postgresql" ]] \
        && [[ "$(cat "${work_dd}/fstab_mismatch")" == $'# original fstab\nUUID=4444 / ext4 defaults 0 1' ]]; then
        ok "setup_data_dir_mounts 源核验不匹配时逆序 umount 全部本次挂载项并还原 fstab"
    else
        ng "setup_data_dir_mounts 源核验不匹配回滚异常" "rc=$rc out=$out umount=$(cat "${work_dd}/umount_mismatch")"
    fi

    # 19f. 源或目标为符号链接时 die 拦截
    mkdir -p "${work_dd}/app_sym" "${work_dd}/sym_target"
    ln -s "${work_dd}/sym_target" "${work_dd}/app_sym/logs"
    probe="$(mktemp)"
    {
        cat <<EOF
info() { echo "INFO:\$*"; }
warn() { echo "WARN:\$*"; }
dim()  { echo "DIM:\$*"; }
success() { echo "OK:\$*"; }
die()  { echo "DIE:\$*"; exit 99; }
run() { "\$@"; }
APP_ROOT="${work_dd}/app_sym"
APP_DATA="${work_dd}/app_sym/data"
APP_LOGS="${work_dd}/app_sym/logs"
DATA_DIR="${work_dd}/data_empty"
DRY_RUN=false
findmnt() { return 1; }
EOF
        printf '%s\n%s\n%s\n' "$NVDD_TEST_STUB" "$WMB_SRC" "$SDDM_SRC"
        printf 'setup_data_dir_mounts %q\n' "${work_dd}/fstab_sym"
    } >"$probe"
    out="$(bash "$probe" 2>&1)"; rc=$?
    rm -f "$probe"
    if [[ $rc -eq 99 ]] && grep -q '不允许为符号链接' <<<"$out"; then
        ok "setup_data_dir_mounts 拦截符号链接挂载源或目标"
    else
        ng "setup_data_dir_mounts 未拦截符号链接" "rc=$rc out=$out"
    fi

    # 20. write_managed_block（末尾无换行不拼接前一行、孤立 BEGIN 缺少 END 中止不截断）
    printf 'UUID=5555 / ext4 defaults 0 1' >"${work_dd}/wmb_nonl"
    probe="$(mktemp)"
    {
        cat <<EOF
DRY_RUN=false
dim() { :; }
die() { echo "DIE:\$*"; exit 99; }
EOF
        printf '%s\n' "$WMB_SRC"
        printf 'write_managed_block %q "INSPECT_DATA_DIR" "/data/a /mnt/a none bind 0 0"\n' "${work_dd}/wmb_nonl"
    } >"$probe"
    out="$(bash "$probe" 2>&1)"; rc=$?
    rm -f "$probe"
    if [[ $rc -eq 0 ]] \
        && [[ "$(sed -n '1p' "${work_dd}/wmb_nonl")" == "UUID=5555 / ext4 defaults 0 1" ]] \
        && [[ "$(sed -n '2p' "${work_dd}/wmb_nonl")" == "# ===== BEGIN INSPECT_DATA_DIR =====" ]]; then
        ok "write_managed_block 在目标文件末尾无换行时不会拼接破坏前一行"
    else
        ng "write_managed_block 末尾无换行处理异常" "rc=$rc out=$out content=$(cat "${work_dd}/wmb_nonl")"
    fi

    printf 'UUID=6666 / ext4 defaults 0 1\n# ===== BEGIN INSPECT_DATA_DIR =====\n/old /mnt/old none bind 0 0\n' >"${work_dd}/wmb_orphan"
    orphan_orig="$(cat "${work_dd}/wmb_orphan")"
    probe="$(mktemp)"
    {
        cat <<EOF
DRY_RUN=false
dim() { :; }
die() { echo "DIE:\$*"; exit 99; }
EOF
        printf '%s\n' "$WMB_SRC"
        printf 'write_managed_block %q "INSPECT_DATA_DIR" "/data/a /mnt/a none bind 0 0"\n' "${work_dd}/wmb_orphan"
    } >"$probe"
    out="$(bash "$probe" 2>&1)"; rc=$?
    rm -f "$probe"
    if [[ $rc -eq 99 ]] && grep -q '损坏' <<<"$out" && [[ "$(cat "${work_dd}/wmb_orphan")" == "$orphan_orig" ]]; then
        ok "write_managed_block 遇到孤立 BEGIN 缺少 END 时中止报错且不截断原文件"
    else
        ng "write_managed_block 孤立 BEGIN 处理异常" "rc=$rc out=$out"
    fi

    rm -rf "$work_dd"
fi

printf '\n\033[36mNginx 安全响应头配置检查\033[0m\n'

nginx_cfg="$(awk '
    /<<NGINXEOF/ { capture = 1; next }
    /^NGINXEOF$/ { capture = 0; exit }
    capture      { print }
' "$TARGET")"

if [[ -z "$nginx_cfg" ]]; then
    ng "未能从 inspect-installer.sh 提取 Nginx 配置片段"
else
    nginx_80_block="$(awk '
        /^server \{/ { in_server = 1; buf = $0 "\n"; next }
        in_server    { buf = buf $0 "\n" }
        in_server && /^\}/ {
            if (buf ~ /listen 80;/) { printf "%s", buf; exit }
            in_server = 0; buf = ""
        }
    ' <<<"$nginx_cfg")"

    nginx_443_block="$(awk '
        /^server \{/ { in_server = 1; buf = $0 "\n"; next }
        in_server    { buf = buf $0 "\n" }
        in_server && /^\}/ {
            if (buf ~ /listen 443 ssl/) { printf "%s", buf; exit }
            in_server = 0; buf = ""
        }
    ' <<<"$nginx_cfg")"

    nginx_location_blocks="$(awk '
        /^[[:space:]]*location[[:space:]]/ { in_loc = 1 }
        in_loc                             { print }
        in_loc && /^[[:space:]]*\}/       { in_loc = 0 }
    ' <<<"$nginx_cfg")"

    if grep -qF 'server_tokens off;' <<<"$nginx_80_block"; then
        ok "Nginx 80 端口 server 块包含 server_tokens off"
    else
        ng "Nginx 80 端口 server 块缺少 server_tokens off"
    fi

    if grep -qF 'server_tokens off;' <<<"$nginx_443_block" \
        && grep -qF 'proxy_hide_header X-Powered-By;' <<<"$nginx_443_block"; then
        ok "Nginx 443 端口 server 块包含 server_tokens off 与 proxy_hide_header X-Powered-By"
    else
        ng "Nginx 443 端口 server 块缺少 server_tokens off 或 proxy_hide_header X-Powered-By"
    fi

    if grep -qF 'add_header X-Permitted-Cross-Domain-Policies "none" always;' <<<"$nginx_80_block"; then
        ok "Nginx 80 端口 server 块包含 X-Permitted-Cross-Domain-Policies: none"
    else
        ng "Nginx 80 端口 server 块缺少 X-Permitted-Cross-Domain-Policies: none"
    fi

    if grep -qF 'add_header X-Download-Options "noopen" always;' <<<"$nginx_80_block"; then
        ok "Nginx 80 端口 server 块包含 X-Download-Options: noopen"
    else
        ng "Nginx 80 端口 server 块缺少 X-Download-Options: noopen"
    fi

    if grep -qF 'proxy_hide_header X-Frame-Options;' <<<"$nginx_443_block" \
        && grep -qF 'proxy_hide_header X-Content-Type-Options;' <<<"$nginx_443_block"; then
        ok "Nginx 443 端口 server 块包含 proxy_hide_header X-Frame-Options 与 X-Content-Type-Options"
    else
        ng "Nginx 443 端口 server 块缺少 proxy_hide_header X-Frame-Options 或 X-Content-Type-Options"
    fi

    if grep -qF 'proxy_hide_header X-Permitted-Cross-Domain-Policies;' <<<"$nginx_443_block" \
        && grep -qF 'add_header X-Permitted-Cross-Domain-Policies "none" always;' <<<"$nginx_443_block"; then
        ok "Nginx 443 端口 server 块包含 proxy_hide_header 与 add_header X-Permitted-Cross-Domain-Policies"
    else
        ng "Nginx 443 端口 server 块缺少 proxy_hide_header 或 add_header X-Permitted-Cross-Domain-Policies"
    fi

    if grep -qF 'proxy_hide_header X-Download-Options;' <<<"$nginx_443_block" \
        && grep -qF 'add_header X-Download-Options "noopen" always;' <<<"$nginx_443_block"; then
        ok "Nginx 443 端口 server 块包含 proxy_hide_header 与 add_header X-Download-Options"
    else
        ng "Nginx 443 端口 server 块缺少 proxy_hide_header 或 add_header X-Download-Options"
    fi

    if grep -qF "add_header Content-Security-Policy \"default-src 'none'; frame-ancestors 'none'\" always;" <<<"$nginx_80_block"; then
        ok "Nginx 80 端口 server 块包含 Content-Security-Policy"
    else
        ng "Nginx 80 端口 server 块缺少 Content-Security-Policy"
    fi

    if grep -qF 'proxy_hide_header Content-Security-Policy;' <<<"$nginx_443_block" \
        && grep -qF 'add_header Content-Security-Policy' <<<"$nginx_443_block" \
        && grep -qF "default-src 'self'" <<<"$nginx_443_block" \
        && grep -qF "object-src 'none'" <<<"$nginx_443_block" \
        && grep -qF "frame-src 'self' blob:" <<<"$nginx_443_block" \
        && grep -qF "frame-ancestors 'self'" <<<"$nginx_443_block" \
        && grep -qF "connect-src 'self' wss:" <<<"$nginx_443_block"; then
        ok "Nginx 443 端口 server 块包含 proxy_hide_header 与完整 Content-Security-Policy"
    else
        ng "Nginx 443 端口 server 块缺少 proxy_hide_header 或完整 Content-Security-Policy"
    fi

    if ! grep -q 'add_header' <<<"$nginx_location_blocks"; then
        ok "Nginx 各 location 块未单独设置 add_header（避免覆盖 server 级安全头）"
    else
        ng "Nginx location 块中存在 add_header，可能覆盖 server 级安全响应头"
    fi
fi

NGINX_UPG_SRC="$(extract_fn ensure_upgrade_nginx_security_headers)"
if [[ -z "$NGINX_UPG_SRC" ]]; then
    ng "未能提取 ensure_upgrade_nginx_security_headers 函数"
else
    work_ng="$(mktemp -d)"

    write_legacy_nginx_cfg() {
        cat >"$1" <<'EOF'
upstream inspect_backend  { server 127.0.0.1:9000; keepalive 32; }
upstream inspect_frontend { server 127.0.0.1:3000; keepalive 32; }

server {
    listen 80;
    server_name inspect.corp.local;
    return 301 https://$host$request_uri;
}

server {
    listen 443 ssl http2;
    server_name inspect.corp.local;

    ssl_certificate     /etc/ssl/custom.crt;
    ssl_certificate_key /etc/ssl/custom.key;
    ssl_protocols       TLSv1.2 TLSv1.3;

    add_header X-Frame-Options SAMEORIGIN always;
    add_header X-Content-Type-Options nosniff always;
    add_header Strict-Transport-Security "max-age=31536000" always;

    client_max_body_size 64M;

    location /api/ {
        proxy_pass http://inspect_backend;
    }

    location / {
        proxy_pass http://inspect_frontend;
    }
}
EOF
    }

    # 用例 A：旧版配置自动补齐安全头，保留自定义字段，且 location 块无 add_header
    cfg_a="${work_ng}/inspect_a.conf"
    write_legacy_nginx_cfg "$cfg_a"
    probe_ng_a="$(mktemp)"
    {
        cat <<EOF
DRY_RUN=false
NGINX_SITE_BAK=""
NGINX_MODIFIED=false
SYSTEMCTL_LOG="${work_ng}/sys_a.log"
dim() { echo "DIM:\$*"; }
warn() { echo "WARN:\$*"; }
success() { echo "SUCCESS:\$*"; }
nginx() {
    if [[ "\${1:-}" == "-t" ]]; then
        echo "NGINX_T:OK"
        return 0
    fi
    return 0
}
systemctl() {
    echo "SYSTEMCTL:\$*" >> "\$SYSTEMCTL_LOG"
    return 0
}
$NGINX_UPG_SRC
ensure_upgrade_nginx_security_headers "$cfg_a"
EOF
    } >"$probe_ng_a"
    out_a="$(bash "$probe_ng_a" 2>&1)"; rc_a=$?

    blk80_a="$(awk '/^server \{/{in_s=1;buf=$0"\n";next} in_s{buf=buf $0"\n"} in_s&&/^\}/{if(buf~/listen 80;/){printf "%s",buf;exit} in_s=0;buf=""}' "$cfg_a")"
    blk443_a="$(awk '/^server \{/{in_s=1;buf=$0"\n";next} in_s{buf=buf $0"\n"} in_s&&/^\}/{if(buf~/listen 443 ssl/){printf "%s",buf;exit} in_s=0;buf=""}' "$cfg_a")"
    loc_a="$(awk '/^[[:space:]]*location[[:space:]]/{in_l=1} in_l{print} in_l&&/^[[:space:]]*\}/{in_l=0}' "$cfg_a")"

    if [[ $rc_a -eq 0 ]] \
        && grep -qF 'server_name inspect.corp.local;' "$cfg_a" \
        && grep -qF 'ssl_certificate     /etc/ssl/custom.crt;' "$cfg_a" \
        && grep -qF 'server_tokens off;' <<<"$blk80_a" \
        && grep -qF 'server_tokens off;' <<<"$blk443_a" \
        && grep -qF 'proxy_hide_header X-Powered-By;' <<<"$blk443_a" \
        && grep -qF 'add_header Content-Security-Policy' <<<"$blk80_a" \
        && grep -qF 'add_header X-Permitted-Cross-Domain-Policies "none" always;' <<<"$blk80_a" \
        && grep -qF 'add_header X-Download-Options "noopen" always;' <<<"$blk80_a" \
        && grep -qF 'proxy_hide_header X-Frame-Options;' <<<"$blk443_a" \
        && grep -qF 'proxy_hide_header X-Content-Type-Options;' <<<"$blk443_a" \
        && grep -qF 'proxy_hide_header Content-Security-Policy;' <<<"$blk443_a" \
        && grep -qF 'add_header Content-Security-Policy' <<<"$blk443_a" \
        && ! grep -q 'add_header' <<<"$loc_a" \
        && grep -qF 'reload-or-restart nginx' "${work_ng}/sys_a.log"; then
        ok "ensure_upgrade_nginx_security_headers 为旧版配置无损补齐安全头并保留自定义字段"
    else
        ng "ensure_upgrade_nginx_security_headers 旧版配置补齐异常" "rc=$rc_a out=$out_a"
    fi

    # 用例 B：二次调用完全幂等
    snap_b="$(mktemp)"
    cp -f "$cfg_a" "$snap_b"
    probe_ng_b="$(mktemp)"
    {
        cat <<EOF
DRY_RUN=false
NGINX_SITE_BAK=""
NGINX_MODIFIED=false
SYSTEMCTL_LOG="${work_ng}/sys_b.log"
dim() { echo "DIM:\$*"; }
warn() { echo "WARN:\$*"; }
success() { echo "SUCCESS:\$*"; }
nginx() { echo "NGINX_CALLED"; return 0; }
systemctl() { echo "SYSTEMCTL:\$*" >> "\$SYSTEMCTL_LOG"; return 0; }
$NGINX_UPG_SRC
ensure_upgrade_nginx_security_headers "$cfg_a"
EOF
    } >"$probe_ng_b"
    out_b="$(bash "$probe_ng_b" 2>&1)"; rc_b=$?
    if [[ $rc_b -eq 0 ]] && cmp -s "$cfg_a" "$snap_b" && [[ ! -f "${work_ng}/sys_b.log" ]]; then
        ok "ensure_upgrade_nginx_security_headers 二次调用完全幂等"
    else
        ng "ensure_upgrade_nginx_security_headers 二次调用未保持幂等" "rc=$rc_b out=$out_b"
    fi

    # 用例 C：nginx -t 失败时完整还原原文件且不触发 reload
    cfg_c="${work_ng}/inspect_c.conf"
    write_legacy_nginx_cfg "$cfg_c"
    snap_c="$(mktemp)"
    cp -f "$cfg_c" "$snap_c"
    probe_ng_c="$(mktemp)"
    {
        cat <<EOF
DRY_RUN=false
NGINX_SITE_BAK=""
NGINX_MODIFIED=false
SYSTEMCTL_LOG="${work_ng}/sys_c.log"
dim() { echo "DIM:\$*"; }
warn() { echo "WARN:\$*"; }
success() { echo "SUCCESS:\$*"; }
nginx() { return 1; }
systemctl() { echo "SYSTEMCTL:\$*" >> "\$SYSTEMCTL_LOG"; return 0; }
$NGINX_UPG_SRC
ensure_upgrade_nginx_security_headers "$cfg_c"
EOF
    } >"$probe_ng_c"
    out_c="$(bash "$probe_ng_c" 2>&1)"; rc_c=$?
    if [[ $rc_c -eq 0 ]] && cmp -s "$cfg_c" "$snap_c" && [[ ! -f "${work_ng}/sys_c.log" ]] && grep -q 'WARN:' <<<"$out_c"; then
        ok "ensure_upgrade_nginx_security_headers 在 nginx -t 失败时还原原配置且不重载"
    else
        ng "ensure_upgrade_nginx_security_headers 校验失败回滚异常" "rc=$rc_c out=$out_c"
    fi

    # 用例 D：DRY_RUN=true 时原文件保持不变
    cfg_d="${work_ng}/inspect_d.conf"
    write_legacy_nginx_cfg "$cfg_d"
    snap_d="$(mktemp)"
    cp -f "$cfg_d" "$snap_d"
    probe_ng_d="$(mktemp)"
    {
        cat <<EOF
DRY_RUN=true
NGINX_SITE_BAK=""
NGINX_MODIFIED=false
dim() { echo "DIM:\$*"; }
warn() { echo "WARN:\$*"; }
success() { echo "SUCCESS:\$*"; }
nginx() { echo "SHOULD_NOT_RUN"; return 1; }
systemctl() { echo "SHOULD_NOT_RUN"; return 1; }
$NGINX_UPG_SRC
ensure_upgrade_nginx_security_headers "$cfg_d"
EOF
    } >"$probe_ng_d"
    out_d="$(bash "$probe_ng_d" 2>&1)"; rc_d=$?
    if [[ $rc_d -eq 0 ]] && cmp -s "$cfg_d" "$snap_d" && grep -q '\[dry-run\]' <<<"$out_d"; then
        ok "ensure_upgrade_nginx_security_headers 在 DRY_RUN=true 下不修改文件"
    else
        ng "ensure_upgrade_nginx_security_headers DRY_RUN 行为异常" "rc=$rc_d out=$out_d"
    fi

    # 用例 E：目标为符号链接时安全跳过
    cfg_e_real="${work_ng}/inspect_e_real.conf"
    cfg_e_link="${work_ng}/inspect_e_link.conf"
    write_legacy_nginx_cfg "$cfg_e_real"
    ln -s "$cfg_e_real" "$cfg_e_link"
    snap_e="$(mktemp)"
    cp -f "$cfg_e_real" "$snap_e"
    probe_ng_e="$(mktemp)"
    {
        cat <<EOF
DRY_RUN=false
NGINX_SITE_BAK=""
NGINX_MODIFIED=false
dim() { echo "DIM:\$*"; }
warn() { echo "WARN:\$*"; }
success() { echo "SUCCESS:\$*"; }
nginx() { echo "SHOULD_NOT_RUN"; return 1; }
systemctl() { echo "SHOULD_NOT_RUN"; return 1; }
$NGINX_UPG_SRC
ensure_upgrade_nginx_security_headers "$cfg_e_link"
EOF
    } >"$probe_ng_e"
    out_e="$(bash "$probe_ng_e" 2>&1)"; rc_e=$?
    if [[ $rc_e -eq 0 ]] && cmp -s "$cfg_e_real" "$snap_e"; then
        ok "ensure_upgrade_nginx_security_headers 对符号链接目标安全跳过"
    else
        ng "ensure_upgrade_nginx_security_headers 符号链接拦截异常" "rc=$rc_e out=$out_e"
    fi

    # 用例 F：既有配置显式启用 server_tokens on; 时原地替换为 off 且不重复生成指令
    cfg_f="${work_ng}/inspect_f.conf"
    cat >"$cfg_f" <<'EOF'
upstream inspect_backend  { server 127.0.0.1:9000; keepalive 32; }
upstream inspect_frontend { server 127.0.0.1:3000; keepalive 32; }

server {
    listen 80;
    server_name inspect.corp.local;
    server_tokens on;
    add_header X-Permitted-Cross-Domain-Policies "none" always;
    add_header X-Download-Options "noopen" always;
    add_header Content-Security-Policy "default-src 'none'; frame-ancestors 'none'" always;
    return 301 https://$host$request_uri;
}

server {
    listen 443 ssl http2;
    server_name inspect.corp.local;
    server_tokens on;

    ssl_certificate     /etc/ssl/custom.crt;
    ssl_certificate_key /etc/ssl/custom.key;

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
    add_header Content-Security-Policy "default-src 'self'" always;

    location / {
        proxy_pass http://inspect_frontend;
    }
}
EOF
    probe_ng_f="$(mktemp)"
    {
        cat <<EOF
DRY_RUN=false
NGINX_SITE_BAK=""
NGINX_MODIFIED=false
SYSTEMCTL_LOG="${work_ng}/sys_f.log"
dim() { echo "DIM:\$*"; }
warn() { echo "WARN:\$*"; }
success() { echo "SUCCESS:\$*"; }
nginx() { return 0; }
systemctl() { echo "SYSTEMCTL:\$*" >> "\$SYSTEMCTL_LOG"; return 0; }
$NGINX_UPG_SRC
ensure_upgrade_nginx_security_headers "$cfg_f"
EOF
    } >"$probe_ng_f"
    out_f="$(bash "$probe_ng_f" 2>&1)"; rc_f=$?
    blk80_f="$(awk '/^server \{/{in_s=1;buf=$0"\n";next} in_s{buf=buf $0"\n"} in_s&&/^\}/{if(buf~/listen 80;/){printf "%s",buf;exit} in_s=0;buf=""}' "$cfg_f")"
    blk443_f="$(awk '/^server \{/{in_s=1;buf=$0"\n";next} in_s{buf=buf $0"\n"} in_s&&/^\}/{if(buf~/listen 443 ssl/){printf "%s",buf;exit} in_s=0;buf=""}' "$cfg_f")"
    cnt80_f="$(grep -cE '^[[:space:]]*server_tokens([[:space:]]|$)' <<<"$blk80_f" || true)"
    cnt443_f="$(grep -cE '^[[:space:]]*server_tokens([[:space:]]|$)' <<<"$blk443_f" || true)"

    if [[ $rc_f -eq 0 ]] \
        && [[ "$cnt80_f" -eq 1 ]] && [[ "$cnt443_f" -eq 1 ]] \
        && grep -qF 'server_tokens off;' <<<"$blk80_f" \
        && grep -qF 'server_tokens off;' <<<"$blk443_f" \
        && ! grep -qF 'server_tokens on' "$cfg_f"; then
        ok "ensure_upgrade_nginx_security_headers 将已有 server_tokens on 原地替换为 off 且无重复指令"
    else
        ng "ensure_upgrade_nginx_security_headers 原地替换 server_tokens on 异常" "rc=$rc_f cnt80=$cnt80_f cnt443=$cnt443_f out=$out_f"
    fi

    # 用例 G：Nginx >= 1.25.1 时将旧 listen 443 ssl http2 平滑升级为 listen 443 ssl + http2 on
    cfg_g="${work_ng}/inspect_g.conf"
    write_legacy_nginx_cfg "$cfg_g"
    probe_ng_g="$(mktemp)"
    {
        cat <<EOF
DRY_RUN=false
NGINX_SITE_BAK=""
NGINX_MODIFIED=false
SYSTEMCTL_LOG="${work_ng}/sys_g.log"
dim() { echo "DIM:\$*"; }
warn() { echo "WARN:\$*"; }
success() { echo "SUCCESS:\$*"; }
dpkg() {
    if [[ "\${1:-}" == "--compare-versions" ]]; then
        local v1="\$2" op="\$3" v2="\$4" low
        low="\$(printf '%s\n%s\n' "\$v1" "\$v2" | sort -V | head -n1)"
        [[ "\$op" == "ge" && "\$low" == "\$v2" ]]
        return \$?
    fi
    return 0
}
nginx() {
    if [[ "\${1:-}" == "-v" ]]; then
        echo "nginx version: nginx/1.30.8" >&2
        return 0
    fi
    return 0
}
systemctl() { echo "SYSTEMCTL:\$*" >> "\$SYSTEMCTL_LOG"; return 0; }
$NGINX_UPG_SRC
ensure_upgrade_nginx_security_headers "$cfg_g"
EOF
    } >"$probe_ng_g"
    out_g="$(bash "$probe_ng_g" 2>&1)"; rc_g=$?
    blk443_g="$(awk '/^server \{/{in_s=1;buf=$0"\n";next} in_s{buf=buf $0"\n"} in_s&&/^\}/{if(buf~/listen 443 ssl/){printf "%s",buf;exit} in_s=0;buf=""}' "$cfg_g")"
    http2_cnt_g="$(grep -cE '^[[:space:]]*http2[[:space:]]+on;' <<<"$blk443_g" || true)"

    if [[ $rc_g -eq 0 ]] \
        && grep -qF 'listen 443 ssl;' <<<"$blk443_g" \
        && ! grep -qE 'listen[[:space:]]+443[[:space:]]+ssl[[:space:]]+http2' <<<"$blk443_g" \
        && [[ "$http2_cnt_g" -eq 1 ]]; then
        ok "ensure_upgrade_nginx_security_headers 在 Nginx >= 1.25.1 时平滑升级 http2 语法"
    else
        ng "ensure_upgrade_nginx_security_headers http2 语法升级异常" "rc=$rc_g cnt=$http2_cnt_g out=$out_g"
    fi

    rm -rf "$work_ng" "$probe_ng_a" "$probe_ng_b" "$snap_b" "$probe_ng_c" "$snap_c" "$probe_ng_d" "$snap_d" "$probe_ng_e" "$snap_e" "$probe_ng_f" "$probe_ng_g"
fi

printf '\n\033[36mNginx 官方安全版本与迁移升级检查\033[0m\n'

if grep -qF 'NGINX_MIN_VERSION="${NGINX_MIN_VERSION:-1.30.8}"' "$TARGET"; then
    ok "inspect-installer.sh 已锁定 NGINX_MIN_VERSION 默认值为 1.30.8"
else
    ng "inspect-installer.sh 未锁定 NGINX_MIN_VERSION=1.30.8"
fi

if grep -qF 'https://nginx.org/packages/ubuntu' "$TARGET" \
    && grep -qF 'https://nginx.org/keys/nginx_signing.key' "$TARGET" \
    && grep -qF '8540A6F18833A80E9C1653A42FD21310B49F6B46' "$TARGET" \
    && grep -qF '/etc/apt/preferences.d/99nginx' "$TARGET"; then
    ok "inspect-installer.sh 配置了 nginx.org HTTPS 官方源、GPG 指纹校验与 APT Pinning"
else
    ng "inspect-installer.sh 缺少 nginx.org 官方源、GPG 指纹校验或 APT Pinning 配置"
fi

if grep -qF 'NGINX_SITE_FILE="/etc/nginx/conf.d/inspect.conf"' "$TARGET" \
    && grep -qF '/etc/nginx/conf.d/default.conf' "$TARGET"; then
    ok "inspect-installer.sh 使用通用的 /etc/nginx/conf.d/inspect.conf 并清理 default.conf"
else
    ng "inspect-installer.sh 未迁移至 /etc/nginx/conf.d/inspect.conf 或未清理 default.conf"
fi

if grep -qF 'image: nginx:1.30.8-alpine' "$PROJECT_ROOT/docker-compose.prod.yml" \
    && ! grep -qE 'image:[[:space:]]*nginx:alpine([[:space:]]|$)' "$PROJECT_ROOT/docker-compose.prod.yml"; then
    ok "docker-compose.prod.yml 已锁定 image: nginx:1.30.8-alpine"
else
    ng "docker-compose.prod.yml 未锁定 nginx:1.30.8-alpine"
fi

if grep -qF '/etc/nginx/conf.d/inspect.conf' "$UNINSTALL_TARGET" \
    && grep -qF '/etc/nginx/sites-available/inspect' "$UNINSTALL_TARGET"; then
    ok "uninstall.sh 同时支持清理 conf.d/inspect.conf 与旧版 sites-available/inspect"
else
    ng "uninstall.sh 缺少对 conf.d/inspect.conf 或旧版 sites-available/inspect 的清理"
fi

GNV_SRC="$(extract_fn get_nginx_version)"
VNSK_SRC="$(extract_fn verify_nginx_signing_key)"
MLNS_SRC="$(extract_fn migrate_legacy_nginx_site_if_needed)"
IOUN_SRC="$(extract_fn install_or_upgrade_nginx_package)"

if [[ -z "$GNV_SRC" || -z "$VNSK_SRC" || -z "$MLNS_SRC" || -z "$IOUN_SRC" ]]; then
    ng "未能提取 Nginx 版本检查或安装升级函数"
else
    work_nv="$(mktemp -d)"

    # 1. get_nginx_version 行为校验
    probe_gnv="$(mktemp)"
    {
        cat <<EOF
$GNV_SRC
nginx() { echo "nginx version: nginx/1.30.8" >&2; }
v1="\$(get_nginx_version)"
nginx() { echo "nginx version: nginx/1.24.0 (Ubuntu)" >&2; }
v2="\$(get_nginx_version)"
printf '%s|%s\n' "\$v1" "\$v2"
EOF
    } >"$probe_gnv"
    out_gnv="$(bash "$probe_gnv" 2>&1)"; rc_gnv=$?
    if [[ $rc_gnv -eq 0 && "$out_gnv" == "1.30.8|1.24.0" ]]; then
        ok "get_nginx_version 正确提取 1.30.8 与 1.24.0 (Ubuntu) 纯版本号"
    else
        ng "get_nginx_version 提取异常" "rc=$rc_gnv out=$out_gnv"
    fi

    # 2. verify_nginx_signing_key 正向与负向校验
    dummy_ring="${work_nv}/ring.gpg"
    : >"$dummy_ring"
    probe_vnsk="$(mktemp)"
    {
        cat <<EOF
$VNSK_SRC
gpg() { echo "pub   rsa4096 2024-05-29 [SC] 8540A6F18833A80E9C1653A42FD21310B49F6B46"; }
verify_nginx_signing_key "$dummy_ring" || exit 11
gpg() { echo "pub   rsa4096 2024-05-29 [SC] DEADBEEF00000000000000000000000000000000"; }
if verify_nginx_signing_key "$dummy_ring"; then exit 12; fi
echo "KEY_OK"
EOF
    } >"$probe_vnsk"
    out_vnsk="$(bash "$probe_vnsk" 2>&1)"; rc_vnsk=$?
    if [[ $rc_vnsk -eq 0 && "$out_vnsk" == "KEY_OK" ]]; then
        ok "verify_nginx_signing_key 放行官方指纹并拦截伪造指纹"
    else
        ng "verify_nginx_signing_key 校验异常" "rc=$rc_vnsk out=$out_vnsk"
    fi

    # 3. install_or_upgrade_nginx_package 已满足 1.30.8 时跳过 apt
    probe_iou1="$(mktemp)"
    {
        cat <<EOF
NGINX_MIN_VERSION="1.30.8"
DRY_RUN=false
APT_OPTS=""
NGINX_SITE_FILE="${work_nv}/no_site.conf"
NGINX_LEGACY_SITE_AVAILABLE="${work_nv}/no_legacy_avail"
NGINX_LEGACY_SITE_ENABLED="${work_nv}/no_legacy_enabled"
NGINX_MAIN_CONF="${work_nv}/no_nginx.conf"
NGINX_DEFAULT_CONF="${work_nv}/no_default.conf"
info() { echo "INFO:\$*"; }
dim() { echo "DIM:\$*"; }
warn() { echo "WARN:\$*"; }
success() { echo "SUCCESS:\$*"; }
die() { echo "DIE:\$*"; exit 1; }
dpkg() {
    if [[ "\${1:-}" == "--compare-versions" ]]; then
        local v1="\$2" op="\$3" v2="\$4" low
        low="\$(printf '%s\n%s\n' "\$v1" "\$v2" | sort -V | head -n1)"
        [[ "\$op" == "ge" && "\$low" == "\$v2" ]]
        return \$?
    fi
    return 0
}
get_nginx_version() { echo "1.30.8"; }
setup_nginx_official_repo() { echo "SHOULD_NOT_RUN"; return 1; }
apt-get() { echo "SHOULD_NOT_RUN"; return 1; }
$MLNS_SRC
$IOUN_SRC
install_or_upgrade_nginx_package upgrade
EOF
    } >"$probe_iou1"
    out_iou1="$(bash "$probe_iou1" 2>&1)"; rc_iou1=$?
    if [[ $rc_iou1 -eq 0 ]] && grep -qF '已满足安全版本要求' <<<"$out_iou1" && ! grep -qF 'SHOULD_NOT_RUN' <<<"$out_iou1"; then
        ok "install_or_upgrade_nginx_package 在已安装 >= 1.30.8 时幂等跳过"
    else
        ng "install_or_upgrade_nginx_package 跳过分支异常" "rc=$rc_iou1 out=$out_iou1"
    fi

    # 4. install_or_upgrade_nginx_package 在 1.24.0 + DRY_RUN=true 下不执行 apt
    probe_iou2="$(mktemp)"
    {
        cat <<EOF
NGINX_MIN_VERSION="1.30.8"
DRY_RUN=true
APT_OPTS=""
dim() { echo "DIM:\$*"; }
warn() { echo "WARN:\$*"; }
success() { echo "SUCCESS:\$*"; }
die() { echo "DIE:\$*"; exit 1; }
dpkg() {
    if [[ "\${1:-}" == "--compare-versions" ]]; then
        local v1="\$2" op="\$3" v2="\$4" low
        low="\$(printf '%s\n%s\n' "\$v1" "\$v2" | sort -V | head -n1)"
        [[ "\$op" == "ge" && "\$low" == "\$v2" ]]
        return \$?
    fi
    return 0
}
get_nginx_version() { echo "1.24.0"; }
setup_nginx_official_repo() { echo "SHOULD_NOT_RUN"; return 1; }
apt-get() { echo "SHOULD_NOT_RUN"; return 1; }
$IOUN_SRC
install_or_upgrade_nginx_package upgrade
EOF
    } >"$probe_iou2"
    out_iou2="$(bash "$probe_iou2" 2>&1)"; rc_iou2=$?
    if [[ $rc_iou2 -eq 0 ]] && grep -qF '[dry-run]' <<<"$out_iou2" && ! grep -qF 'SHOULD_NOT_RUN' <<<"$out_iou2"; then
        ok "install_or_upgrade_nginx_package 在 DRY_RUN=true 下不修改系统包"
    else
        ng "install_or_upgrade_nginx_package DRY_RUN 分支异常" "rc=$rc_iou2 out=$out_iou2"
    fi

    # 5. upgrade 模式下源不可达或预下载失败时，绝不卸载或停止现有 Nginx
    probe_iou3="$(mktemp)"
    {
        cat <<EOF
NGINX_MIN_VERSION="1.30.8"
DRY_RUN=false
APT_OPTS=""
NGINX_SITE_FILE="${work_nv}/inspect.conf"
dim() { echo "DIM:\$*"; }
warn() { echo "WARN:\$*"; }
success() { echo "SUCCESS:\$*"; }
die() { echo "DIE:\$*"; exit 1; }
dpkg() {
    if [[ "\${1:-}" == "--compare-versions" ]]; then
        local v1="\$2" op="\$3" v2="\$4" low
        low="\$(printf '%s\n%s\n' "\$v1" "\$v2" | sort -V | head -n1)"
        [[ "\$op" == "ge" && "\$low" == "\$v2" ]]
        return \$?
    fi
    return 0
}
get_nginx_version() { echo "1.24.0"; }
setup_nginx_official_repo() { return 1; }
apt-get() { echo "BAD_APT:\$*"; return 1; }
systemctl() { echo "BAD_SYS:\$*"; return 1; }
$IOUN_SRC
install_or_upgrade_nginx_package upgrade
setup_nginx_official_repo() { return 0; }
install_or_upgrade_nginx_package upgrade
EOF
    } >"$probe_iou3"
    out_iou3="$(bash "$probe_iou3" 2>&1)"; rc_iou3=$?
    if [[ $rc_iou3 -eq 0 ]] \
        && grep -qF '无法连接 nginx.org 官方源升级 Nginx' <<<"$out_iou3" \
        && grep -qF '预下载 nginx.org 官方包失败' <<<"$out_iou3" \
        && ! grep -qE 'purge|BAD_SYS' <<<"$out_iou3"; then
        ok "install_or_upgrade_nginx_package 在源/预下载失败时零破坏保留既有 Nginx"
    else
        ng "install_or_upgrade_nginx_package 失败降级保护异常" "rc=$rc_iou3 out=$out_iou3"
    fi

    # 6. migrate_legacy_nginx_site_if_needed 迁移、跳过、幂等与符号链接拒绝校验
    mig_dir="${work_nv}/mig"
    mkdir -p "${mig_dir}/conf.d" "${mig_dir}/sites-available" "${mig_dir}/sites-enabled"
    printf 'server { listen 80; server_name old.example.com; }\n' >"${mig_dir}/sites-available/inspect"
    printf 'server { listen 80 default_server; }\n' >"${mig_dir}/conf.d/default.conf"
    ln -s "${mig_dir}/sites-available/inspect" "${mig_dir}/sites-enabled/inspect"
    printf 'http {\n    include /etc/nginx/conf.d/*.conf;\n}\n' >"${mig_dir}/nginx.conf"

    probe_mig1="$(mktemp)"
    {
        cat <<EOF
set -Eeuo pipefail
DRY_RUN=false
NGINX_MAIN_CONF="${mig_dir}/nginx.conf"
NGINX_DEFAULT_CONF="${mig_dir}/conf.d/default.conf"
NGINX_SITE_FILE="${mig_dir}/conf.d/inspect.conf"
NGINX_LEGACY_SITE_AVAILABLE="${mig_dir}/sites-available/inspect"
NGINX_LEGACY_SITE_ENABLED="${mig_dir}/sites-enabled/inspect"
info() { echo "INFO:\$*"; }
dim() { echo "DIM:\$*"; }
die() { echo "DIE:\$*"; exit 1; }
$MLNS_SRC
migrate_legacy_nginx_site_if_needed
EOF
    } >"$probe_mig1"
    out_mig1="$(bash "$probe_mig1" 2>&1)"; rc_mig1=$?
    if [[ $rc_mig1 -eq 0 ]] \
        && [[ -f "${mig_dir}/conf.d/inspect.conf" ]] \
        && grep -qF 'old.example.com' "${mig_dir}/conf.d/inspect.conf" \
        && [[ ! -e "${mig_dir}/conf.d/default.conf" ]] \
        && [[ ! -e "${mig_dir}/sites-enabled/inspect" && ! -L "${mig_dir}/sites-enabled/inspect" ]]; then
        ok "migrate_legacy_nginx_site_if_needed 在 conf.d 布局下自动迁移旧站点并清理 default.conf 与 sites-enabled/inspect"
    else
        ng "migrate_legacy_nginx_site_if_needed 正向迁移异常" "rc=$rc_mig1 out=$out_mig1"
    fi

    # 6b. nginx.conf 包含 sites-enabled -> 跳过不迁移
    mig_se="${work_nv}/mig_se"
    mkdir -p "${mig_se}/conf.d" "${mig_se}/sites-available"
    printf 'server { listen 80; }\n' >"${mig_se}/sites-available/inspect"
    printf 'http {\n    include /etc/nginx/conf.d/*.conf;\n    include /etc/nginx/sites-enabled/*;\n}\n' >"${mig_se}/nginx.conf"
    probe_mig2="$(mktemp)"
    {
        cat <<EOF
set -Eeuo pipefail
DRY_RUN=false
NGINX_MAIN_CONF="${mig_se}/nginx.conf"
NGINX_DEFAULT_CONF="${mig_se}/conf.d/default.conf"
NGINX_SITE_FILE="${mig_se}/conf.d/inspect.conf"
NGINX_LEGACY_SITE_AVAILABLE="${mig_se}/sites-available/inspect"
NGINX_LEGACY_SITE_ENABLED="${mig_se}/sites-enabled/inspect"
info() { echo "INFO:\$*"; }
dim() { echo "DIM:\$*"; }
die() { echo "DIE:\$*"; exit 1; }
$MLNS_SRC
migrate_legacy_nginx_site_if_needed
EOF
    } >"$probe_mig2"
    out_mig2="$(bash "$probe_mig2" 2>&1)"; rc_mig2=$?
    if [[ $rc_mig2 -eq 0 && ! -e "${mig_se}/conf.d/inspect.conf" ]]; then
        ok "migrate_legacy_nginx_site_if_needed 在 nginx.conf 包含 sites-enabled 时跳过迁移"
    else
        ng "migrate_legacy_nginx_site_if_needed sites-enabled 跳过保护异常" "rc=$rc_mig2 out=$out_mig2"
    fi

    # 6c. conf.d/inspect.conf 已存在 -> 幂等跳过不覆盖
    mig_idem="${work_nv}/mig_idem"
    mkdir -p "${mig_idem}/conf.d" "${mig_idem}/sites-available"
    printf 'NEW_CONTENT\n' >"${mig_idem}/conf.d/inspect.conf"
    printf 'OLD_CONTENT\n' >"${mig_idem}/sites-available/inspect"
    printf 'http {\n    include /etc/nginx/conf.d/*.conf;\n}\n' >"${mig_idem}/nginx.conf"
    probe_mig3="$(mktemp)"
    {
        cat <<EOF
set -Eeuo pipefail
DRY_RUN=false
NGINX_MAIN_CONF="${mig_idem}/nginx.conf"
NGINX_DEFAULT_CONF="${mig_idem}/conf.d/default.conf"
NGINX_SITE_FILE="${mig_idem}/conf.d/inspect.conf"
NGINX_LEGACY_SITE_AVAILABLE="${mig_idem}/sites-available/inspect"
NGINX_LEGACY_SITE_ENABLED="${mig_idem}/sites-enabled/inspect"
info() { echo "INFO:\$*"; }
dim() { echo "DIM:\$*"; }
die() { echo "DIE:\$*"; exit 1; }
$MLNS_SRC
migrate_legacy_nginx_site_if_needed
EOF
    } >"$probe_mig3"
    out_mig3="$(bash "$probe_mig3" 2>&1)"; rc_mig3=$?
    if [[ $rc_mig3 -eq 0 ]] && grep -qF 'NEW_CONTENT' "${mig_idem}/conf.d/inspect.conf" && ! grep -qF 'OLD_CONTENT' "${mig_idem}/conf.d/inspect.conf"; then
        ok "migrate_legacy_nginx_site_if_needed 在 conf.d/inspect.conf 已存在时幂等跳过不覆盖"
    else
        ng "migrate_legacy_nginx_site_if_needed 幂等覆盖保护异常" "rc=$rc_mig3 out=$out_mig3"
    fi

    # 6d. sites-available/inspect 为符号链接 -> 拒绝迁移
    mig_sym="${work_nv}/mig_sym"
    mkdir -p "${mig_sym}/conf.d" "${mig_sym}/sites-available"
    printf 'SECRET\n' >"${mig_sym}/secret.txt"
    ln -s "${mig_sym}/secret.txt" "${mig_sym}/sites-available/inspect"
    printf 'http {\n    include /etc/nginx/conf.d/*.conf;\n}\n' >"${mig_sym}/nginx.conf"
    probe_mig4="$(mktemp)"
    {
        cat <<EOF
set -Eeuo pipefail
DRY_RUN=false
NGINX_MAIN_CONF="${mig_sym}/nginx.conf"
NGINX_DEFAULT_CONF="${mig_sym}/conf.d/default.conf"
NGINX_SITE_FILE="${mig_sym}/conf.d/inspect.conf"
NGINX_LEGACY_SITE_AVAILABLE="${mig_sym}/sites-available/inspect"
NGINX_LEGACY_SITE_ENABLED="${mig_sym}/sites-enabled/inspect"
info() { echo "INFO:\$*"; }
dim() { echo "DIM:\$*"; }
die() { echo "DIE:\$*"; exit 1; }
$MLNS_SRC
migrate_legacy_nginx_site_if_needed
EOF
    } >"$probe_mig4"
    out_mig4="$(bash "$probe_mig4" 2>&1)"; rc_mig4=$?
    if [[ $rc_mig4 -eq 0 && ! -e "${mig_sym}/conf.d/inspect.conf" && ! -L "${mig_sym}/conf.d/inspect.conf" ]]; then
        ok "migrate_legacy_nginx_site_if_needed 在 sites-available/inspect 为符号链接时拒绝迁移"
    else
        ng "migrate_legacy_nginx_site_if_needed 符号链接拒绝保护异常" "rc=$rc_mig4 out=$out_mig4"
    fi

    # 7. install_or_upgrade_nginx_package upgrade 在 >= 1.30.8 与 nginx-common rc 状态两种场景均触发迁移
    mig_upg1="${work_nv}/mig_upg1"
    mkdir -p "${mig_upg1}/conf.d" "${mig_upg1}/sites-available" "${mig_upg1}/sites-enabled"
    printf 'server { listen 80; server_name already130.example.com; }\n' >"${mig_upg1}/sites-available/inspect"
    printf 'http {\n    include /etc/nginx/conf.d/*.conf;\n}\n' >"${mig_upg1}/nginx.conf"
    probe_iou4="$(mktemp)"
    {
        cat <<EOF
set -Eeuo pipefail
NGINX_MIN_VERSION="1.30.8"
DRY_RUN=false
APT_OPTS=""
NGINX_MAIN_CONF="${mig_upg1}/nginx.conf"
NGINX_DEFAULT_CONF="${mig_upg1}/conf.d/default.conf"
NGINX_SITE_FILE="${mig_upg1}/conf.d/inspect.conf"
NGINX_LEGACY_SITE_AVAILABLE="${mig_upg1}/sites-available/inspect"
NGINX_LEGACY_SITE_ENABLED="${mig_upg1}/sites-enabled/inspect"
info() { echo "INFO:\$*"; }
dim() { echo "DIM:\$*"; }
warn() { echo "WARN:\$*"; }
success() { echo "SUCCESS:\$*"; }
die() { echo "DIE:\$*"; exit 1; }
dpkg() {
    if [[ "\${1:-}" == "--compare-versions" ]]; then
        local v1="\$2" op="\$3" v2="\$4" low
        low="\$(printf '%s\n%s\n' "\$v1" "\$v2" | sort -V | head -n1)"
        [[ "\$op" == "ge" && "\$low" == "\$v2" ]]
        return \$?
    fi
    return 0
}
get_nginx_version() { echo "1.30.8"; }
nginx() { echo "NGINX:\$*" >>"${mig_upg1}/nginx.log"; return 0; }
systemctl() { echo "SYS:\$*"; return 0; }
setup_nginx_official_repo() { echo "SHOULD_NOT_RUN"; return 1; }
apt-get() { echo "SHOULD_NOT_RUN"; return 1; }
$MLNS_SRC
$IOUN_SRC
install_or_upgrade_nginx_package upgrade
EOF
    } >"$probe_iou4"
    out_iou4="$(bash "$probe_iou4" 2>&1)"; rc_iou4=$?
    if [[ $rc_iou4 -eq 0 ]] \
        && [[ -f "${mig_upg1}/conf.d/inspect.conf" ]] \
        && grep -qF 'already130.example.com' "${mig_upg1}/conf.d/inspect.conf" \
        && grep -qF 'NGINX:-t' "${mig_upg1}/nginx.log" \
        && grep -qF 'SYS:reload-or-restart nginx' <<<"$out_iou4"; then
        ok "install_or_upgrade_nginx_package upgrade 在已是 >= 1.30.8 时触发旧站点迁移与重载"
    else
        ng "install_or_upgrade_nginx_package >= 1.30.8 迁移异常" "rc=$rc_iou4 out=$out_iou4"
    fi

    mig_upg2="${work_nv}/mig_upg2"
    mkdir -p "${mig_upg2}/conf.d" "${mig_upg2}/sites-available" "${mig_upg2}/sites-enabled"
    printf 'server { listen 80; server_name rc-upgrade.example.com; }\n' >"${mig_upg2}/sites-available/inspect"
    printf 'http {\n    include /etc/nginx/conf.d/*.conf;\n}\n' >"${mig_upg2}/nginx.conf"
    ver_state="${mig_upg2}/ver"
    echo "1.24.0" >"$ver_state"
    probe_iou5="$(mktemp)"
    {
        cat <<EOF
set -Eeuo pipefail
NGINX_MIN_VERSION="1.30.8"
DRY_RUN=false
APT_OPTS=""
NGINX_MAIN_CONF="${mig_upg2}/nginx.conf"
NGINX_DEFAULT_CONF="${mig_upg2}/conf.d/default.conf"
NGINX_SITE_FILE="${mig_upg2}/conf.d/inspect.conf"
NGINX_LEGACY_SITE_AVAILABLE="${mig_upg2}/sites-available/inspect"
NGINX_LEGACY_SITE_ENABLED="${mig_upg2}/sites-enabled/inspect"
info() { echo "INFO:\$*"; }
dim() { echo "DIM:\$*"; }
warn() { echo "WARN:\$*"; }
success() { echo "SUCCESS:\$*"; }
die() { echo "DIE:\$*"; exit 1; }
dpkg() {
    if [[ "\${1:-}" == "--compare-versions" ]]; then
        local v1="\$2" op="\$3" v2="\$4" low
        low="\$(printf '%s\n%s\n' "\$v1" "\$v2" | sort -V | head -n1)"
        [[ "\$op" == "ge" && "\$low" == "\$v2" ]]
        return \$?
    fi
    return 0
}
dpkg-query() { echo "deinstall ok config-files"; return 0; }
get_nginx_version() { cat "$ver_state"; }
setup_nginx_official_repo() { return 0; }
apt-get() {
    if [[ "\$*" == *"install -y -q nginx"* ]]; then
        echo "1.30.8" >"$ver_state"
    fi
    return 0
}
nginx() { echo "NGINX:\$*" >>"${mig_upg2}/nginx.log"; return 0; }
systemctl() { echo "SYS:\$*"; return 0; }
$MLNS_SRC
$IOUN_SRC
install_or_upgrade_nginx_package upgrade
EOF
    } >"$probe_iou5"
    out_iou5="$(bash "$probe_iou5" 2>&1)"; rc_iou5=$?
    if [[ $rc_iou5 -eq 0 ]] \
        && [[ -f "${mig_upg2}/conf.d/inspect.conf" ]] \
        && grep -qF 'rc-upgrade.example.com' "${mig_upg2}/conf.d/inspect.conf" \
        && grep -qF 'NGINX:-t' "${mig_upg2}/nginx.log" \
        && grep -qF 'SYS:reload-or-restart nginx' <<<"$out_iou5"; then
        ok "install_or_upgrade_nginx_package upgrade 在 nginx-common 为 rc 状态时触发旧站点迁移"
    else
        ng "install_or_upgrade_nginx_package rc 状态迁移异常" "rc=$rc_iou5 out=$out_iou5"
    fi

    rm -rf "$work_nv" "$probe_gnv" "$probe_vnsk" "$probe_iou1" "$probe_iou2" "$probe_iou3" \
        "$probe_mig1" "$probe_mig2" "$probe_mig3" "$probe_mig4" "$probe_iou4" "$probe_iou5"
fi

printf '\n'
if [[ "$FAIL" -gt 0 ]]; then
    printf '\033[31m失败 %d 项\033[0m，通过 %d 项\n' "$FAIL" "$PASS"
    exit 1
fi
printf '\033[32m全部通过\033[0m（%d 项）\n' "$PASS"
