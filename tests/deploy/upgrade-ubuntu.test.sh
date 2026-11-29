#!/usr/bin/env bash
# scripts/upgrade-ubuntu.sh —— 升级入口回归测试
#
# 测试手法与 deploy-ubuntu.test.sh 一致：awk 提取顶层函数定义后 eval（不能
# source 整个脚本——末尾 main "$@" 会立即执行），依赖替身补齐外部符号。

set -uo pipefail

SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_ROOT="$(cd -- "$SCRIPT_DIR/../.." && pwd)"
TARGET="$PROJECT_ROOT/scripts/upgrade-ubuntu.sh"

PASS=0
FAIL=0
ok() { PASS=$((PASS + 1)); printf '  \033[32m✓\033[0m %s\n' "$1"; }
ng() { FAIL=$((FAIL + 1)); printf '  \033[31m✗\033[0m %s\n' "$1"; [[ $# -gt 1 ]] && printf '      %s\n' "$2"; }

[[ -f "$TARGET" ]] || { printf '未找到被测脚本: %s\n' "$TARGET" >&2; exit 1; }

extract_fn() {
    awk -v fn="$1" '
        index($0, fn "() {") == 1 { capture = 1 }
        capture                   { print }
        capture && $0 == "}"      { exit }
    ' "$TARGET"
}

printf '\n\033[36mscripts/upgrade-ubuntu.sh — 参数与版本逻辑\033[0m\n'

# ---------- 用例 1：--version 默认 main ----------
PA_SRC="$(extract_fn parse_args)"
if [[ -z "$PA_SRC" ]]; then
    ng "未能提取 parse_args() 定义"
else
    probe="$(mktemp)"
    {
        printf "TARGET_REF=main\nFORCE=false\nSKIP_BACKUP=false\nDRY_RUN=false\nASSUME_YES=false\nHELP=false\n"
        printf 'die() { echo "DIE:$*"; exit 99; }\n'
        printf '%s\n' "$PA_SRC"
        printf '%s\n' 'parse_args --version v9.9.9; echo "REF=$TARGET_REF"'
    } >"$probe"
    out="$(bash "$probe" 2>&1)"
    rm -f "$probe"
    grep -q 'REF=v9.9.9' <<<"$out" \
        && ok "--version 参数生效" \
        || ng "--version 未生效" "$out"
fi

# ---------- 用例 2：目标 ref 默认 main ----------
grep -q '^TARGET_REF="main"' "$TARGET" \
    && ok "升级目标默认 main 最新" \
    || ng "默认升级目标不是 main"

# ---------- 用例 3：未知参数必须拒绝 ----------
if [[ -n "${PA_SRC:-}" ]]; then
    probe="$(mktemp)"
    {
        printf "TARGET_REF=main\nDRY_RUN=false\nASSUME_YES=false\nHELP=false\n"
        printf 'die() { echo "DIE:$*"; exit 99; }\n'
        printf '%s\n' "$PA_SRC"
        printf '%s\n' 'parse_args --bogus'
    } >"$probe"
    out="$(bash "$probe" 2>&1)"; rc=$?
    rm -f "$probe"
    [[ $rc -eq 99 ]] \
        && ok "未知参数被拒绝（退出码 99）" \
        || ng "未知参数未被拒绝" "rc=$rc out=$out"
else
    ng "跳过未知参数用例（parse_args 未提取）"
fi

# ---------- 用例 4：version_ge 语义比较 ----------
VG_SRC="$(extract_fn version_ge)"
if [[ -z "$VG_SRC" ]]; then
    ng "未能提取 version_ge() 定义"
else
    eval "$VG_SRC"
    version_ge 1.23.5 1.23   && ok "1.23.5 ≥ 1.23（go 版本检测语义）" || ng "1.23.5 ≥ 1.23 判断错误"
    version_ge 1.23 1.23     && ok "1.23 ≥ 1.23（相等通过）"        || ng "相等版本判断错误"
    if version_ge 1.22 1.23; then
        ng "1.22 ≥ 1.23 判断错误（应为否）"
    else
        ok "1.22 < 1.23 正确判否"
    fi
fi

printf '\n\033[36m升级安全网（静态断言）\033[0m\n'

# ---------- 用例 5：升级前默认备份数据库 ----------
grep -q 'pg_dump -h 127.0.0.1 -U inspect_user -d inspect_system -Fc' "$TARGET" \
    && ok "内置 pg_dump 升级前备份" \
    || ng "缺少升级前数据库备份" "生产升级没有回退数据就是裸奔"
grep -q -- '--skip-backup' "$TARGET" \
    && ok "提供 --skip-backup 显式跳过" \
    || ng "缺少 --skip-backup 参数"

# ---------- 用例 6：失败自动回滚旧二进制 ----------
grep -q 'inspect-api.prev' "$TARGET" \
    && ok "升级前保留旧版二进制（inspect-api.prev）" \
    || ng "无旧版二进制副本" "新版本起不来时服务无法恢复"
grep -q 'rollback_and_die' "$TARGET" \
    && ok "验证失败走回滚路径" \
    || ng "缺少回滚处理"

# ---------- 用例 7：源码更新不得清空运行时数据 ----------
grep -q 'reset --hard FETCH_HEAD' "$TARGET" \
    && ok "源码更新用 reset --hard（保留未跟踪文件）" \
    || ng "源码更新方式未用 reset --hard"
# 断言的是实际命令而非全文：脚本注释里解释「为什么不用 clean -fdx」属正常
US_SRC="$(extract_fn update_source)"
if [[ -z "$US_SRC" ]]; then
    ng "未能提取 update_source() 定义"
elif grep -q 'clean -fdx' <<<"$US_SRC"; then
    ng "update_source 含 clean -fdx" "APP_SRC/data 是运行时数据目录，clean -fdx 会清空报告输出"
else
    ok "update_source 命令体无 clean -fdx（APP_SRC/data 运行时数据安全）"
fi

# ---------- 用例 8：版本号必须注入构建 ----------
# 注入目标由构建脚本经 ldflags -X 覆盖 config 包的 buildInjectedVersion
# （与 build-release.sh 同机制）；defaultAppVersion 是源码兜底值，不由脚本注入。
grep -q 'buildInjectedVersion' "$TARGET" \
    && ok "后端构建注入 buildInjectedVersion（与 build-release.sh 同机制）" \
    || ng "后端构建未注入版本号" "/health 版本断言将失真"
grep -q 'NEXT_PUBLIC_APP_VERSION' "$TARGET" \
    && ok "前端构建注入 NEXT_PUBLIC_APP_VERSION" \
    || ng "前端构建未注入版本号"

# ---------- 用例 9：升级成功必须有版本断言 ----------
# 进程活着不代表跑的是新版本：旧二进制残留、启动失败被 Restart=always 掩盖，
# 只有 /health 的 version 等于目标版本才算升级成功。
grep -q '≠ 目标版本' "$TARGET" \
    && ok "以 /health version 是否等于目标版本作为成功判据" \
    || ng "缺少升级后版本断言" "进程全绿但版本没换的形态会被漏过"

# ---------- 用例 10：timeout 必须 --foreground ----------
# deploy-ubuntu.sh 的实测教训：默认 timeout 建后台进程组，被管命令 tcsetattr
# 触发 SIGTTOU 静默停摆。
grep -qE 'timeout --foreground' "$TARGET" \
    && ok "with_timeout 使用 --foreground（不重蹈 SIGTTOU 停摆）" \
    || ng "timeout 缺少 --foreground"

# ---------- 用例 11：run_sh 显式 pipefail ----------
grep -q 'bash -o pipefail -c' "$TARGET" \
    && ok "run_sh/run_build 显式 pipefail" \
    || ng "run_sh 缺少 pipefail" "管道左侧失败会被空输入吞掉"

printf '\n\033[36m单元能力兜底（deploy 侧的单元修复必须随升级落地）\033[0m\n'

# ---------- 用例 12：升级必须补齐后端单元 CAP_NET_RAW ----------
# 主单元由 deploy-ubuntu.sh 渲染、本脚本不重写；284cf2c 之后才携带 CAP_NET_RAW，
# 走升级路径的机器仍在旧单元下运行，探测 exec ping 报 Operation not permitted。
# 判定依据必须是 systemctl show 的实际生效值：drop-in 与主单元任一携带都算已修。
EC_SRC="$(extract_fn ensure_backend_unit_caps)"
if [[ -z "$EC_SRC" ]]; then
    ng "缺少 ensure_backend_unit_caps()" "升级路径不补齐 CAP_NET_RAW，deploy 侧的修复永远到不了真实环境"
else
    ok "存在 ensure_backend_unit_caps() 阶段"
    grep -q 'systemctl show' <<<"$EC_SRC" \
        && ok "以 systemctl show 实际生效值判定能力" \
        || ng "未用 systemctl show 判定能力" "grep 单元文件文本会漏掉 drop-in 形态"

    # 12a：缺 cap_net_raw → 写入 drop-in（Ambient + Bounding 两行）并 daemon-reload
    caps_tmp="$(mktemp -d)"
    probe="$(mktemp)"
    {
        printf 'DRY_RUN=false\nBACKEND_UNIT=inspect-backend\n'
        printf 'BACKEND_UNIT_DROPIN_DIR=%q\n' "$caps_tmp/inspect-backend.service.d"
        printf 'BACKEND_UNIT_DROPIN=%q\n' "$caps_tmp/inspect-backend.service.d/10-net-raw.conf"
        printf 'step_banner() { :; }; info() { :; }; success() { :; }; warn() { :; }; dim() { :; }\n'
        printf 'die() { echo "DIE:$*"; exit 99; }\n'
        printf 'run() { "$@"; }\n'
        printf 'systemctl() { case "$*" in *show*) echo "cap_net_bind_service";; *daemon-reload*) echo "RELOADED";; esac; }\n'
        printf '%s\n' "$EC_SRC"
        printf 'ensure_backend_unit_caps\n'
    } >"$probe"
    out="$(bash "$probe" 2>&1)"; rc=$?
    rm -f "$probe"
    dropin="$caps_tmp/inspect-backend.service.d/10-net-raw.conf"
    if [[ $rc -eq 0 && -f "$dropin" ]] \
        && grep -q '^AmbientCapabilities=.*CAP_NET_RAW' "$dropin" \
        && grep -q '^CapabilityBoundingSet=.*CAP_NET_RAW' "$dropin"; then
        ok "缺 cap_net_raw 时写入 drop-in（Ambient + Bounding 均含 CAP_NET_RAW）"
    else
        ng "缺 cap_net_raw 时未正确写入 drop-in" "rc=$rc out=$out"
    fi
    grep -q 'RELOADED' <<<"$out" \
        && ok "写入 drop-in 后执行 daemon-reload" \
        || ng "写入 drop-in 后未 daemon-reload" "新能力不会生效"
    rm -rf "$caps_tmp"

    # 12b：已持有 cap_net_raw → 不写 drop-in、不 reload
    caps_tmp="$(mktemp -d)"
    probe="$(mktemp)"
    {
        printf 'DRY_RUN=false\nBACKEND_UNIT=inspect-backend\n'
        printf 'BACKEND_UNIT_DROPIN_DIR=%q\n' "$caps_tmp/inspect-backend.service.d"
        printf 'BACKEND_UNIT_DROPIN=%q\n' "$caps_tmp/inspect-backend.service.d/10-net-raw.conf"
        printf 'step_banner() { :; }; info() { :; }; success() { :; }; warn() { :; }; dim() { :; }\n'
        printf 'die() { echo "DIE:$*"; exit 99; }\n'
        printf 'run() { "$@"; }\n'
        printf 'systemctl() { case "$*" in *show*) echo "cap_net_bind_service cap_net_raw";; *daemon-reload*) echo "RELOADED";; esac; }\n'
        printf '%s\n' "$EC_SRC"
        printf 'ensure_backend_unit_caps\n'
    } >"$probe"
    out="$(bash "$probe" 2>&1)"; rc=$?
    rm -f "$probe"
    if [[ $rc -eq 0 && ! -e "$caps_tmp/inspect-backend.service.d/10-net-raw.conf" ]] && ! grep -q 'RELOADED' <<<"$out"; then
        ok "已持有 cap_net_raw 时不写 drop-in、不 reload（幂等）"
    else
        ng "已持有 cap_net_raw 时仍写 drop-in 或 reload" "rc=$rc out=$out"
    fi
    rm -rf "$caps_tmp"

    # 12c：dry-run 只打印不落盘
    caps_tmp="$(mktemp -d)"
    probe="$(mktemp)"
    {
        printf 'DRY_RUN=true\nBACKEND_UNIT=inspect-backend\n'
        printf 'BACKEND_UNIT_DROPIN_DIR=%q\n' "$caps_tmp/inspect-backend.service.d"
        printf 'BACKEND_UNIT_DROPIN=%q\n' "$caps_tmp/inspect-backend.service.d/10-net-raw.conf"
        printf 'step_banner() { :; }; info() { :; }; success() { :; }; warn() { :; }; dim() { echo "DIM:$*"; }\n'
        printf 'die() { echo "DIE:$*"; exit 99; }\n'
        printf 'run() { if [[ "$DRY_RUN" == true ]]; then echo "DRYRUN:$*"; return 0; fi; "$@"; }\n'
        printf 'systemctl() { case "$*" in *show*) echo "cap_net_bind_service";; *daemon-reload*) echo "RELOADED";; esac; }\n'
        printf '%s\n' "$EC_SRC"
        printf 'ensure_backend_unit_caps\n'
    } >"$probe"
    out="$(bash "$probe" 2>&1)"; rc=$?
    rm -f "$probe"
    if [[ $rc -eq 0 && ! -e "$caps_tmp/inspect-backend.service.d/10-net-raw.conf" ]] && ! grep -q '^RELOADED' <<<"$out"; then
        ok "dry-run 不落盘、不 reload"
    else
        ng "dry-run 仍落盘或 reload" "rc=$rc out=$out"
    fi
    rm -rf "$caps_tmp"
fi

# ---------- 用例 13：能力兜底必须位于重启之前 ----------
# 重启后再补能力等于白补：单元能力只在进程启动时套用，需要二次重启。
MAIN_SRC="$(extract_fn main)"
if [[ -z "$MAIN_SRC" ]]; then
    ng "未能提取 main() 定义"
else
    ec_line="$(grep -n 'ensure_backend_unit_caps' <<<"$MAIN_SRC" | head -1 | cut -d: -f1)"
    rv_line="$(grep -n 'restart_and_verify' <<<"$MAIN_SRC" | head -1 | cut -d: -f1)"
    if [[ -n "$ec_line" && -n "$rv_line" && "$ec_line" -lt "$rv_line" ]]; then
        ok "main 中 ensure_backend_unit_caps 位于 restart_and_verify 之前"
    else
        ng "main 未在重启前调用 ensure_backend_unit_caps" "ec_line=${ec_line:-无} rv_line=${rv_line:-无}"
    fi
fi

printf '\n\033[36m网络拉取弹性与超时防护（跨境链路与镜像回退）\033[0m\n'

# ---------- 用例 14：FETCH_TIMEOUT 默认放宽至 600 且支持环境变量覆盖 ----------
grep -qE '^FETCH_TIMEOUT="\$\{FETCH_TIMEOUT:-600\}"' "$TARGET" \
    && ok "FETCH_TIMEOUT 声明为 \${FETCH_TIMEOUT:-600} 格式" \
    || ng "FETCH_TIMEOUT 未使用 \${FETCH_TIMEOUT:-600} 默认值语法"

grep -qE '^FETCH_RETRIES="\$\{FETCH_RETRIES:-3\}"' "$TARGET" \
    && ok "FETCH_RETRIES 声明为 \${FETCH_RETRIES:-3} 格式" \
    || ng "FETCH_RETRIES 未使用 \${FETCH_RETRIES:-3} 默认值语法"

grep -qE '^GH_PROXY="\$\{GH_PROXY:-https://ghfast\.top/\}"' "$TARGET" \
    && ok "GH_PROXY 默认值声明为 https://ghfast.top/" \
    || ng "GH_PROXY 默认值未正确声明"

probe="$(mktemp)"
{
    grep -E '^(FETCH_TIMEOUT|FETCH_RETRIES|GH_PROXY)=' "$TARGET"
    printf 'echo "TO=$FETCH_TIMEOUT RETRIES=$FETCH_RETRIES PROXY=$GH_PROXY"\n'
} >"$probe"
def_out="$(bash "$probe" 2>&1)"
cust_out="$(FETCH_TIMEOUT=120 FETCH_RETRIES=5 GH_PROXY="https://custom.proxy/" bash "$probe" 2>&1)"
rm -f "$probe"

if grep -q 'TO=600 RETRIES=3 PROXY=https://ghfast.top/' <<<"$def_out" \
    && grep -q 'TO=120 RETRIES=5 PROXY=https://custom.proxy/' <<<"$cust_out"; then
    ok "FETCH_TIMEOUT / FETCH_RETRIES / GH_PROXY 支持环境变量覆盖且默认值正确"
else
    ng "环境变量覆盖行为异常" "default=$def_out custom=$cust_out"
fi

# ---------- 用例 15：--gh-proxy 参数解析 ----------
if [[ -z "${PA_SRC:-}" ]]; then
    ng "未能提取 parse_args() 定义"
else
    # 15a: 自定义镜像
    probe="$(mktemp)"
    {
        printf 'TARGET_REF=main\nGH_PROXY="https://ghfast.top/"\n'
        printf 'die() { echo "DIE:$*"; exit 99; }\n'
        printf '%s\n' "$PA_SRC"
        printf 'parse_args --gh-proxy "https://mirror.example.com/"; echo "PROXY=$GH_PROXY"\n'
    } >"$probe"
    out="$(bash "$probe" 2>&1)"
    rm -f "$probe"
    grep -q 'PROXY=https://mirror.example.com/' <<<"$out" \
        && ok "--gh-proxy 支持指定自定义镜像地址" \
        || ng "--gh-proxy 自定义镜像解析失败" "$out"

    # 15b: 传 '' 空串置空直连
    probe="$(mktemp)"
    {
        printf 'TARGET_REF=main\nGH_PROXY="https://ghfast.top/"\n'
        printf 'die() { echo "DIE:$*"; exit 99; }\n'
        printf '%s\n' "$PA_SRC"
        printf 'parse_args --gh-proxy ""; echo "PROXY=[$GH_PROXY]"\n'
    } >"$probe"
    out="$(bash "$probe" 2>&1)"
    rm -f "$probe"
    grep -q 'PROXY=\[\]' <<<"$out" \
        && ok "--gh-proxy 支持传入空串 '' 置空直连" \
        || ng "--gh-proxy 空串置空失败" "$out"

    # 15c: 缺少参数报错
    probe="$(mktemp)"
    {
        printf 'TARGET_REF=main\nGH_PROXY="https://ghfast.top/"\n'
        printf 'die() { echo "DIE:$*"; exit 99; }\n'
        printf '%s\n' "$PA_SRC"
        printf 'parse_args --gh-proxy\n'
    } >"$probe"
    out="$(bash "$probe" 2>&1)"; rc=$?
    rm -f "$probe"
    [[ $rc -eq 99 ]] && grep -q '需要一个参数' <<<"$out" \
        && ok "--gh-proxy 缺少参数时明确报错" \
        || ng "--gh-proxy 缺少参数未被拒绝" "rc=$rc out=$out"
fi

# ---------- 用例 16：fetch_ref 传递低速检测与 shallow 参数 ----------
FR_SRC="$(extract_fn fetch_ref)"
if [[ -z "$FR_SRC" ]]; then
    ng "未能提取 fetch_ref() 定义"
else
    grep -q 'http\.lowSpeedLimit=1024' <<<"$FR_SRC" \
        && ok "fetch_ref 配置 -c http.lowSpeedLimit=1024" \
        || ng "fetch_ref 缺少 lowSpeedLimit=1024"

    grep -q 'http\.lowSpeedTime=30' <<<"$FR_SRC" \
        && ok "fetch_ref 配置 -c http.lowSpeedTime=30" \
        || ng "fetch_ref 缺少 lowSpeedTime=30"

    grep -q -- '--depth=1' <<<"$FR_SRC" \
        && ok "fetch_ref 使用 --depth=1（快速浅拉取）" \
        || ng "fetch_ref 缺少 --depth=1"
fi

# ---------- 用例 17：fetch_ref 首轮失败后回退镜像源并成功拉取 ----------
if [[ -z "$FR_SRC" ]]; then
    ng "跳过 fetch_ref 回退测试（未能提取 fetch_ref）"
else
    probe="$(mktemp)"
    {
        cat <<'EOF'
APP_USER="inspect"
APP_SRC="/opt/inspect/app"
FETCH_RETRIES=3
FETCH_TIMEOUT=600
GH_PROXY="https://ghfast.top/"

step_banner() { :; }
info() { echo "INFO:$*"; }
warn() { echo "WARN:$*"; }
dim() { echo "DIM:$*"; }
die() { echo "DIE:$*"; exit 99; }
sleep() { echo "SLEEP:$*"; }

with_timeout() {
    shift
    "$@"
}

CALL_COUNT=0
sudo() {
    shift 2
    "$@"
}

git() {
    local cmd=""
    while [[ $# -gt 0 ]]; do
        case "$1" in
            -C) shift 2 ;;
            remote)
                if [[ "$2" == "get-url" && "$3" == "origin" ]]; then
                    echo "https://github.com/your-org/inspect-system.git"
                    return 0
                fi
                shift ;;
            fetch)
                cmd="fetch"
                shift ;;
            *)
                if [[ "$cmd" == "fetch" ]]; then
                    CALL_COUNT=$((CALL_COUNT + 1))
                    echo "GIT_FETCH_ATTEMPT_${CALL_COUNT}:$*"
                    if [[ $CALL_COUNT -eq 1 ]]; then
                        return 1
                    fi
                    return 0
                fi
                shift ;;
        esac
    done
}
EOF
        printf '%s\n' "$FR_SRC"
        printf 'fetch_ref main\n'
    } >"$probe"
    out="$(bash "$probe" 2>&1)"; rc=$?
    rm -f "$probe"

    if [[ $rc -eq 0 ]] \
        && grep -q 'GIT_FETCH_ATTEMPT_1:--depth=1 origin main' <<<"$out" \
        && grep -q 'GIT_FETCH_ATTEMPT_2:--depth=1 https://ghfast.top/https://github.com/your-org/inspect-system.git main' <<<"$out" \
        && grep -q '使用镜像: https://ghfast.top/https://github.com/your-org/inspect-system.git' <<<"$out"; then
        ok "fetch_ref 首轮直连 origin 失败后第 2 轮自动回退镜像源并成功拉取"
    else
        ng "fetch_ref 镜像回退测试未达预期" "rc=$rc out=$out"
    fi

    # 17b: 全部重试失败时报错提示 --gh-proxy
    probe="$(mktemp)"
    {
        cat <<'EOF'
APP_USER="inspect"
APP_SRC="/opt/inspect/app"
FETCH_RETRIES=2
FETCH_TIMEOUT=600
GH_PROXY="https://ghfast.top/"
step_banner() { :; }
info() { :; }
warn() { :; }
die() { echo "DIE:$*"; exit 99; }
sleep() { :; }
with_timeout() { shift; "$@"; }
sudo() { shift 2; "$@"; }
git() {
    if [[ "$*" == *"remote get-url origin"* ]]; then
        echo "https://github.com/your-org/inspect-system.git"
        return 0
    fi
    return 1
}
EOF
        printf '%s\n' "$FR_SRC"
        printf 'fetch_ref test-branch\n'
    } >"$probe"
    out="$(bash "$probe" 2>&1)"; rc=$?
    rm -f "$probe"
    if [[ $rc -eq 99 ]] && grep -q '连续 2 次失败，请检查网络或使用 --gh-proxy 指定可用镜像后重试' <<<"$out"; then
        ok "fetch_ref 全部重试失败时 die 提示 --gh-proxy"
    else
        ng "fetch_ref 全部重试失败时未正确提示 --gh-proxy" "rc=$rc out=$out"
    fi
fi

# ---------- 用例 18：with_timeout 超时告警与退出码透传 ----------
WT_SRC="$(extract_fn with_timeout)"
if [[ -z "$WT_SRC" ]]; then
    ng "未能提取 with_timeout() 定义"
else
    # 18a: 超时（124）场景
    probe="$(mktemp)"
    {
        cat <<'EOF'
warn() { echo "WARN:$*"; }
timeout() {
    return 124
}
EOF
        printf '%s\n' "$WT_SRC"
        printf 'with_timeout 10 sleep 20\n'
    } >"$probe"
    out="$(bash "$probe" 2>&1)"; rc=$?
    rm -f "$probe"
    if [[ $rc -eq 124 ]] && grep -q '命令超过 10s 未完成，已超时终止: sleep 20' <<<"$out"; then
        ok "with_timeout 在 124 超时时输出超时告警并返回退出码 124"
    else
        ng "with_timeout 124 超时处理异常" "rc=$rc out=$out"
    fi

    # 18b: 强杀超时（137）场景
    probe="$(mktemp)"
    {
        cat <<'EOF'
warn() { echo "WARN:$*"; }
timeout() {
    return 137
}
EOF
        printf '%s\n' "$WT_SRC"
        printf 'with_timeout 30 mock_build\n'
    } >"$probe"
    out="$(bash "$probe" 2>&1)"; rc=$?
    rm -f "$probe"
    if [[ $rc -eq 137 ]] && grep -q '命令超过 30s 未完成，已超时终止: mock_build' <<<"$out"; then
        ok "with_timeout 在 137 超时时输出超时告警并返回退出码 137"
    else
        ng "with_timeout 137 超时处理异常" "rc=$rc out=$out"
    fi

    # 18c: 正常退出（0）透传且无超时告警
    probe="$(mktemp)"
    {
        cat <<'EOF'
warn() { echo "WARN:$*"; }
timeout() {
    return 0
}
EOF
        printf '%s\n' "$WT_SRC"
        printf 'with_timeout 60 echo ok\n'
    } >"$probe"
    out="$(bash "$probe" 2>&1)"; rc=$?
    rm -f "$probe"
    if [[ $rc -eq 0 ]] && ! grep -q 'WARN:' <<<"$out"; then
        ok "with_timeout 正常退出码 0 透传且无超时告警"
    else
        ng "with_timeout 正常退出码处理异常" "rc=$rc out=$out"
    fi
fi

printf '\n\033[36m安全性、原子性、工具链与参数校验增强\033[0m\n'

# ---------- 用例 19：脚本自身 bash 语法校验 ----------
bash -n "$TARGET" >/dev/null 2>&1 \
    && ok "upgrade-ubuntu.sh 通过 bash -n 语法检查" \
    || ng "upgrade-ubuntu.sh 语法检查失败"

# ---------- 用例 20：--build-mem / --backup-keep 参数与合法性校验 ----------
IP_SRC="$(extract_fn is_positive_int)"
IN_SRC="$(extract_fn is_non_negative_int)"
VP_SRC="$(extract_fn is_valid_port)"
VC_SRC="$(extract_fn validate_config)"
if [[ -z "${PA_SRC:-}" || -z "$IP_SRC" || -z "$IN_SRC" || -z "$VP_SRC" || -z "$VC_SRC" ]]; then
    ng "未能提取参数/配置校验相关函数"
else
    probe="$(mktemp)"
    {
        printf 'TARGET_REF=main\nGH_PROXY=https://ghfast.top/\nBACKEND_PORT=9000\nFRONTEND_PORT=13000\nBUILD_MEM_MB=4096\nBACKUP_KEEP=0\nFETCH_TIMEOUT=600\nFETCH_RETRIES=3\nCMD_TIMEOUT=1800\nBUILD_TIMEOUT=3600\n'
        printf 'die() { echo "DIE:$*"; exit 99; }\n'
        printf '%s\n%s\n%s\n%s\n%s\n' "$PA_SRC" "$IP_SRC" "$IN_SRC" "$VP_SRC" "$VC_SRC"
        printf 'parse_args --build-mem 2048 --backup-keep 5; validate_config; echo "MEM=$BUILD_MEM_MB KEEP=$BACKUP_KEEP"\n'
    } >"$probe"
    out="$(bash "$probe" 2>&1)"; rc=$?
    rm -f "$probe"
    if [[ $rc -eq 0 ]] && grep -q 'MEM=2048 KEEP=5' <<<"$out"; then
        ok "--build-mem 与 --backup-keep 参数解析及配置校验通过"
    else
        ng "--build-mem / --backup-keep 解析或校验异常" "rc=$rc out=$out"
    fi

    # 20b: 缺失参数拒绝
    probe="$(mktemp)"
    {
        printf 'TARGET_REF=main\nBUILD_MEM_MB=4096\nBACKUP_KEEP=0\n'
        printf 'die() { echo "DIE:$*"; exit 99; }\n'
        printf '%s\n' "$PA_SRC"
        printf 'parse_args --build-mem\n'
    } >"$probe"
    out="$(bash "$probe" 2>&1)"; rc=$?
    rm -f "$probe"
    [[ $rc -eq 99 ]] \
        && ok "--build-mem 缺少参数时明确拒绝" \
        || ng "--build-mem 缺少参数未被拒绝" "rc=$rc out=$out"

    # 20c: 非法非数字值在 validate_config 拒绝
    probe="$(mktemp)"
    {
        printf 'TARGET_REF=main\nGH_PROXY=https://ghfast.top/\nBACKEND_PORT=9000\nFRONTEND_PORT=13000\nFETCH_TIMEOUT=600\nFETCH_RETRIES=3\nBUILD_MEM_MB=abc\nCMD_TIMEOUT=1800\nBUILD_TIMEOUT=3600\nBACKUP_KEEP=0\n'
        printf 'die() { echo "DIE:$*"; exit 99; }\n'
        printf '%s\n%s\n%s\n%s\n' "$IP_SRC" "$IN_SRC" "$VP_SRC" "$VC_SRC"
        printf 'validate_config\n'
    } >"$probe"
    out="$(bash "$probe" 2>&1)"; rc=$?
    rm -f "$probe"
    [[ $rc -eq 99 ]] \
        && ok "validate_config 拒绝非正整数 BUILD_MEM_MB" \
        || ng "validate_config 未拒绝非法 BUILD_MEM_MB" "rc=$rc out=$out"

    # 20d: TARGET_REF 以 '-' 开头（Git 选项注入）与非法端口必须拒绝
    probe="$(mktemp)"
    {
        printf 'TARGET_REF=--upload-pack=evil\nGH_PROXY=\nBACKEND_PORT=9000\nFRONTEND_PORT=13000\nFETCH_TIMEOUT=600\nFETCH_RETRIES=3\nBUILD_MEM_MB=4096\nCMD_TIMEOUT=1800\nBUILD_TIMEOUT=3600\nBACKUP_KEEP=0\n'
        printf 'die() { echo "DIE:$*"; exit 99; }\n'
        printf '%s\n%s\n%s\n%s\n' "$IP_SRC" "$IN_SRC" "$VP_SRC" "$VC_SRC"
        printf 'validate_config\n'
    } >"$probe"
    out="$(bash "$probe" 2>&1)"; rc=$?
    rm -f "$probe"
    [[ $rc -eq 99 ]] \
        && ok "validate_config 拒绝以 '-' 开头的 TARGET_REF（防 Git 选项注入）" \
        || ng "validate_config 未拒绝危险 TARGET_REF" "rc=$rc out=$out"

    probe="$(mktemp)"
    {
        printf 'TARGET_REF=main\nGH_PROXY=\nBACKEND_PORT=70000\nFRONTEND_PORT=13000\nFETCH_TIMEOUT=600\nFETCH_RETRIES=3\nBUILD_MEM_MB=4096\nCMD_TIMEOUT=1800\nBUILD_TIMEOUT=3600\nBACKUP_KEEP=0\n'
        printf 'die() { echo "DIE:$*"; exit 99; }\n'
        printf '%s\n%s\n%s\n%s\n' "$IP_SRC" "$IN_SRC" "$VP_SRC" "$VC_SRC"
        printf 'validate_config\n'
    } >"$probe"
    out="$(bash "$probe" 2>&1)"; rc=$?
    rm -f "$probe"
    [[ $rc -eq 99 ]] \
        && ok "validate_config 拒绝越界端口 BACKEND_PORT=70000" \
        || ng "validate_config 未拒绝越界端口" "rc=$rc out=$out"
fi

# ---------- 用例 21：running_version 兼容紧凑与带空格 JSON ----------
RV_SRC="$(extract_fn running_version)"
if [[ -z "$RV_SRC" ]]; then
    ng "未能提取 running_version() 定义"
else
    probe="$(mktemp)"
    {
        printf 'BACKEND_PORT=9000\n'
        printf 'curl() { echo "$MOCK_JSON"; }\n'
        printf '%s\n' "$RV_SRC"
        printf 'MOCK_JSON='\''{"status":"ok","version":"1.2.3"}'\''; echo "V1=$(running_version)"\n'
        printf 'MOCK_JSON='\''{"status": "ok", "version": "1.2.4-rc1"}'\''; echo "V2=$(running_version)"\n'
    } >"$probe"
    out="$(bash "$probe" 2>&1)"
    rm -f "$probe"
    if grep -q 'V1=1.2.3' <<<"$out" && grep -q 'V2=1.2.4-rc1' <<<"$out"; then
        ok "running_version 兼容紧凑及带空格 JSON 响应"
    else
        ng "running_version 解析 JSON 异常" "$out"
    fi
fi

# ---------- 用例 22：trim_version 与 validate_version 防注入口径 ----------
TV_SRC="$(extract_fn trim_version)"
VV_SRC="$(extract_fn validate_version)"
if [[ -z "$TV_SRC" || -z "$VV_SRC" ]]; then
    ng "未能提取 trim_version() / validate_version() 定义"
else
    eval "$TV_SRC"
    eval "$VV_SRC"
    trimmed="$(trim_version $' 1.1.29\r\n')"
    if [[ "$trimmed" == "1.1.29" ]] && validate_version "$trimmed"; then
        ok "trim_version 去除 CRLF/空白且 validate_version 放行合法版本号"
    else
        ng "trim_version / validate_version 对合法版本号处理异常" "trimmed=[$trimmed]"
    fi

    if validate_version "1.0;id" || validate_version "1.0 2.0" || validate_version ""; then
        ng "validate_version 未拦截含注入字符或空的版本号"
    else
        ok "validate_version 拦截含注入字符/空格/空串的版本号"
    fi
fi

# ---------- 用例 23：backup_database 杜绝密码进 bash -c 并含完整性校验 ----------
BD_SRC="$(extract_fn backup_database)"
if [[ -z "$BD_SRC" ]]; then
    ng "未能提取 backup_database() 定义"
else
    if grep -q 'run_sh.*PGPASSWORD' <<<"$BD_SRC"; then
        ng "backup_database 仍通过 run_sh 拼接 PGPASSWORD"
    elif grep -q 'umask 077' <<<"$BD_SRC" \
        && grep -q 'set -o noclobber' <<<"$BD_SRC" \
        && grep -q 'export PGPASSWORD=' <<<"$BD_SRC" \
        && grep -q 'chmod 600' <<<"$BD_SRC" \
        && grep -q 'pg_restore --list' <<<"$BD_SRC"; then
        ok "backup_database 隔离密码传递并降权落盘（umask 077 + noclobber + chmod 600 + pg_restore 校验）"
    else
        ng "backup_database 缺少预期安全/校验机制"
    fi
fi

# ---------- 用例 24：check_toolchain 检查目标版本 FETCH_HEAD 的 go.mod ----------
CT_SRC="$(extract_fn check_toolchain)"
if [[ -z "$CT_SRC" ]]; then
    ng "未能提取 check_toolchain() 定义"
else
    probe="$(mktemp)"
    {
        cat <<'EOF'
DRY_RUN=false
APP_USER="inspect"
APP_SRC="/opt/inspect/app"
APP_ROOT="/opt/inspect"
CURRENT_STAGE=""
GO_BIN="/usr/local/go/bin/go"
step_banner() { :; }; info() { :; }; success() { :; }; warn() { :; }; dim() { :; }
die() { echo "DIE:$*"; exit 99; }
sudo() { shift 2; "$@"; }
git() {
    if [[ "$*" == *"show FETCH_HEAD:backend-go/go.mod"* ]]; then
        printf 'module example.com/test\n\ngo 1.99\n'
        return 0
    fi
    return 1
}
command() {
    case "$2" in
        node|pnpm) return 0 ;;
        *) builtin command "$@" ;;
    esac
}
node() { echo "v20.18.0"; }
pnpm() { echo "9.15.0"; }
EOF
        # 替换 /usr/local/go/bin/go 调用为 mock 函数，避免依赖宿主路径
        sed 's#-x "/usr/local/go/bin/go"#-n "1"#g; s#"/usr/local/go/bin/go"#mock_go#g' <<<"$CT_SRC"
        cat <<'EOF'
mock_go() {
    if [[ "$1" == "env" && "$2" == "GOVERSION" ]]; then
        echo "go1.23.5"
        return 0
    fi
    return 0
}
EOF
        printf '%s\n' "$VG_SRC"
        printf 'check_toolchain\n'
    } >"$probe"
    out="$(bash "$probe" 2>&1)"; rc=$?
    rm -f "$probe"
    if [[ $rc -eq 99 ]] && grep -q '低于目标版本 go.mod 要求的 1.99' <<<"$out"; then
        ok "check_toolchain 按目标 FETCH_HEAD:go.mod 校验 Go 版本并拒绝低版本"
    else
        ng "check_toolchain 未按目标 go.mod 拒绝低版本" "rc=$rc out=$out"
    fi
fi

# ---------- 用例 25：fetch_ref 遇到永久性错误立即快速失败，不重复重试 ----------
if [[ -z "$FR_SRC" ]]; then
    ng "跳过 fetch_ref 快速失败测试（未能提取 fetch_ref）"
else
    probe="$(mktemp)"
    {
        cat <<'EOF'
APP_USER="inspect"
APP_SRC="/opt/inspect/app"
FETCH_RETRIES=3
FETCH_TIMEOUT=600
GH_PROXY="https://ghfast.top/"
step_banner() { :; }; info() { echo "INFO:$*"; }; warn() { echo "WARN:$*"; }
die() { echo "DIE:$*"; exit 99; }
sleep() { echo "SLEEP:$*"; }
with_timeout() { shift; "$@"; }
CALL_COUNT=0
sudo() { shift 2; "$@"; }
git() {
    if [[ "$*" == *"remote get-url origin"* ]]; then
        echo "https://github.com/your-org/inspect-system.git"
        return 0
    fi
    if [[ "$*" == *"fetch"* ]]; then
        CALL_COUNT=$((CALL_COUNT + 1))
        echo "ATTEMPT=$CALL_COUNT"
        echo "fatal: couldn't find remote ref no-such-tag" >&2
        return 128
    fi
    return 0
}
EOF
        printf '%s\n' "$FR_SRC"
        printf 'fetch_ref no-such-tag\n'
    } >"$probe"
    out="$(bash "$probe" 2>&1)"; rc=$?
    rm -f "$probe"
    if [[ $rc -eq 99 ]] \
        && grep -q 'ATTEMPT=1' <<<"$out" \
        && ! grep -q 'ATTEMPT=2' <<<"$out" \
        && grep -q '目标不存在或认证失败' <<<"$out"; then
        ok "fetch_ref 遇到不存在的 ref 立即快速失败（不无效重试）"
    else
        ng "fetch_ref 永久错误未快速失败" "rc=$rc out=$out"
    fi
fi

# ---------- 用例 26：并发锁与磁盘检查、暂存构建与全量回滚 ----------
PF_SRC="$(extract_fn preflight)"
BB_SRC="$(extract_fn build_backend)"
BF_SRC="$(extract_fn build_frontend)"
RB_SRC="$(extract_fn rollback_and_die)"
RV2_SRC="$(extract_fn restart_and_verify)"

if grep -q 'flock -n 9' <<<"$PF_SRC" && grep -q 'df -Pm' <<<"$PF_SRC"; then
    ok "preflight 包含 flock 并发互斥锁与磁盘空间检查"
else
    ng "preflight 缺少 flock 或磁盘空间检查"
fi

if grep -q -- '-o "\$STAGE_BIN"' <<<"$BB_SRC" && ! grep -q 'inspect-api"' <<<"$BB_SRC"; then
    ok "build_backend 仅编译至暂存产物 STAGE_BIN（不提前覆盖运行中二进制）"
else
    ng "build_backend 未隔离暂存产物"
fi

if grep -q 'FRONTEND_NEXT_PREV' <<<"$BF_SRC" && grep -q 'rollback_before_swap' <<<"$BF_SRC"; then
    ok "build_frontend 备份 .next.prev 并在失败时走构建期回滚"
else
    ng "build_frontend 缺少 .next 备份或构建期回滚"
fi

if grep -q 'journalctl -u' <<<"$RB_SRC" \
    && grep -q 'FRONTEND_NEXT_PREV' <<<"$RB_SRC" \
    && grep -q 'reset --hard' <<<"$RB_SRC"; then
    ok "rollback_and_die 含日志诊断及二进制/前端产物/源码全量回滚"
else
    ng "rollback_and_die 缺少完整回滚能力"
fi

ec_idx="$(grep -n 'ensure_backend_unit_caps' <<<"$RV2_SRC" || true)"
if [[ -z "$ec_idx" ]] && grep -q '重启前端服务' <<<"$RV2_SRC"; then
    ok "restart_and_verify 先验证后端再重启前端"
else
    ng "restart_and_verify 未按先后端后前端分步重启"
fi

# ---------- 用例 27：prune_old_backups 备份保留策略行为验证 ----------
PB_SRC="$(extract_fn prune_old_backups)"
if [[ -z "$PB_SRC" ]]; then
    ng "未能提取 prune_old_backups() 定义"
else
    bk_tmp="$(mktemp -d)"
    for n in 1 2 3 4 5; do
        touch -d "2026-01-0${n} 00:00:00" "$bk_tmp/inspect-pre-upgrade-2026010${n}_000000.dump"
    done
    probe="$(mktemp)"
    {
        printf 'DRY_RUN=false\nSKIP_BACKUP=false\nBACKUP_KEEP=2\nAPP_USER=inspect\n'
        printf 'BACKUP_DIR=%q\n' "$bk_tmp"
        printf 'dim() { :; }; warn() { :; }\n'
        printf 'sudo() { shift 2; "$@"; }\n'
        printf '%s\n%s\n' "$IN_SRC" "$PB_SRC"
        printf 'prune_old_backups\n'
    } >"$probe"
    bash "$probe" >/dev/null 2>&1
    rm -f "$probe"
    remain_count="$(ls -1 "$bk_tmp"/inspect-pre-upgrade-*.dump 2>/dev/null | wc -l | tr -d ' ')"
    if [[ "$remain_count" == "2" ]] \
        && [[ -f "$bk_tmp/inspect-pre-upgrade-20260105_000000.dump" ]] \
        && [[ -f "$bk_tmp/inspect-pre-upgrade-20260104_000000.dump" ]]; then
        ok "prune_old_backups (BACKUP_KEEP=2) 仅保留最新 2 份备份"
    else
        ng "prune_old_backups 清理数量或保留目标不符合预期" "remain=$remain_count"
    fi

    # BACKUP_KEEP=0 不删除
    probe="$(mktemp)"
    {
        printf 'DRY_RUN=false\nSKIP_BACKUP=false\nBACKUP_KEEP=0\nAPP_USER=inspect\n'
        printf 'BACKUP_DIR=%q\n' "$bk_tmp"
        printf 'dim() { :; }; warn() { :; }\n'
        printf 'sudo() { shift 2; "$@"; }\n'
        printf '%s\n%s\n' "$IN_SRC" "$PB_SRC"
        printf 'prune_old_backups\n'
    } >"$probe"
    bash "$probe" >/dev/null 2>&1
    rm -f "$probe"
    remain_zero="$(ls -1 "$bk_tmp"/inspect-pre-upgrade-*.dump 2>/dev/null | wc -l | tr -d ' ')"
    if [[ "$remain_zero" == "2" ]]; then
        ok "prune_old_backups (BACKUP_KEEP=0) 保留全部备份不删除"
    else
        ng "prune_old_backups (BACKUP_KEEP=0) 误删备份" "remain=$remain_zero"
    fi
    rm -rf "$bk_tmp"
fi

# ---------- 用例 28：工作目录切换与 pnpm 错误透出 ----------
CT_SRC="$(extract_fn check_toolchain)"
RBS_SRC="$(extract_fn rollback_before_swap)"
if [[ -z "$CT_SRC" || -z "$RBS_SRC" ]]; then
    ng "未能提取 check_toolchain() 或 rollback_before_swap() 定义"
else
    tc_tmp="$(mktemp -d)"
    caller_dir="$tc_tmp/caller"
    app_root="$tc_tmp/app_root"
    mock_bin="$tc_tmp/bin"
    mkdir -p "$caller_dir" "$app_root/app/frontend" "$mock_bin"

    cat >"$mock_bin/git" <<'EOF'
#!/usr/bin/env bash
exit 1
EOF
    cat >"$mock_bin/go" <<'EOF'
#!/usr/bin/env bash
echo "go1.23.5"
EOF
    cat >"$mock_bin/node" <<'EOF'
#!/usr/bin/env bash
echo "v20.18.0"
EOF
    cat >"$mock_bin/pnpm" <<'EOF'
#!/usr/bin/env bash
if [[ "${MOCK_PNPM_FAIL:-false}" == "true" ]]; then
    echo "Error: EACCES: permission denied, open '/home/cai/package.json'" >&2
    exit 1
fi
if [[ "$PWD" != "${EXPECTED_PNPM_CWD:-}" ]]; then
    echo "EACCES: permission denied, open \"$PWD/package.json\"" >&2
    exit 1
fi
echo "9.15.0"
EOF
    chmod +x "$mock_bin/git" "$mock_bin/go" "$mock_bin/node" "$mock_bin/pnpm"

    # 28a：check_toolchain 在调用者目录启动时，必须切换到 app_root/app/frontend 执行 pnpm
    probe="$(mktemp)"
    {
        printf 'PATH=%q:"$PATH"\n' "$mock_bin"
        printf 'DRY_RUN=false\nAPP_USER=inspect\n'
        printf 'APP_ROOT=%q\nAPP_SRC=%q\n' "$app_root" "$app_root/app"
        printf 'GO_BIN=""\nPNPM_ERR_FILE=""\nCURRENT_STAGE=""\n'
        printf 'EXPECTED_PNPM_CWD=%q\n' "$app_root/app/frontend"
        printf 'export EXPECTED_PNPM_CWD\n'
        printf 'step_banner() { :; }; info() { :; }; warn() { :; }\n'
        printf 'success() { echo "SUCCESS:$*"; }\n'
        printf 'die() { echo "DIE:$*"; exit 99; }\n'
        printf 'sudo() { shift 2; "$@"; }\n'
        printf '%s\n%s\n' "$VG_SRC" "$CT_SRC"
        printf 'cd %q || exit 1\n' "$caller_dir"
        printf 'check_toolchain\n'
    } >"$probe"
    out="$(bash "$probe" 2>&1)"; rc=$?
    rm -f "$probe"
    if [[ $rc -eq 0 ]] && grep -q 'pnpm 9.15.0' <<<"$out"; then
        ok "28a: check_toolchain 切换工作目录至 frontend 后成功执行 pnpm"
    else
        ng "28a: check_toolchain 未正确切换工作目录或 pnpm 检查失败" "rc=$rc out=$out"
    fi

    # 28b：mock pnpm 失败时，真实 stderr 错误必须透出并在 die 中提示目录权限
    probe="$(mktemp)"
    {
        printf 'PATH=%q:"$PATH"\n' "$mock_bin"
        printf 'DRY_RUN=false\nAPP_USER=inspect\n'
        printf 'APP_ROOT=%q\nAPP_SRC=%q\n' "$app_root" "$app_root/app"
        printf 'GO_BIN=""\nPNPM_ERR_FILE=""\nCURRENT_STAGE=""\n'
        printf 'export MOCK_PNPM_FAIL=true\n'
        printf 'step_banner() { :; }; info() { :; }; warn() { :; }\n'
        printf 'success() { echo "SUCCESS:$*"; }\n'
        printf 'die() { echo "DIE:$*"; exit 99; }\n'
        printf 'sudo() { shift 2; "$@"; }\n'
        printf '%s\n%s\n' "$VG_SRC" "$CT_SRC"
        printf 'cd %q || exit 1\n' "$caller_dir"
        printf 'check_toolchain\n'
    } >"$probe"
    out="$(bash "$probe" 2>&1)"; rc=$?
    rm -f "$probe"
    if [[ $rc -eq 99 ]] \
        && grep -q 'DIE:用户 inspect 执行 pnpm 失败' <<<"$out" \
        && grep -q 'EACCES: permission denied' <<<"$out"; then
        ok "28b: check_toolchain 在 pnpm 失败时透出真实 stderr 错误"
    else
        ng "28b: check_toolchain 未透出 pnpm 真实报错或退出码异常" "rc=$rc out=$out"
    fi

    # 28c：静态断言 preflight / build_frontend / rollback_before_swap / rollback_and_die 切换目录
    if grep -q 'cd "\$APP_ROOT"' <<<"$PF_SRC" \
        && grep -q 'cd "\${APP_SRC}/frontend"' <<<"$BF_SRC" \
        && grep -q 'cd "\${APP_SRC}/frontend"' <<<"$RBS_SRC" \
        && grep -q 'cd "\${APP_SRC}/frontend"' <<<"$RB_SRC"; then
        ok "28c: preflight / build_frontend / rollback_* 均包含目标工作目录切换"
    else
        ng "28c: 部分关键函数缺少工作目录切换"
    fi

    rm -rf "$tc_tmp"
fi

printf '\n'
if [[ "$FAIL" -gt 0 ]]; then
    printf '\033[31m失败 %d 项\033[0m，通过 %d 项\n' "$FAIL" "$PASS"
    exit 1
fi
printf '\033[32m全部通过\033[0m（%d 项）\n' "$PASS"
