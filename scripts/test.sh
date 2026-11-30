#!/usr/bin/env bash
# 企业级网络设备巡检系统 - 测试与质量校验统一入口（Bash 版）
# 封装后端与前端的构建/测试校验，提供单一验证入口，满足项目脚本化规范。
#   - 后端：go build（可跳过）+ backend-go 单测 + tests/backend-go 外置测试模块（支持 --package 单包 TDD）
#   - 前端：tsc 类型检查（可跳过）+ jest 单元测试（支持 --test-path TDD）
#   - 安装包：installer 与 tests/installer PowerShell 脚本回归测试
#   - 部署脚本：tests/deploy 下 inspect-installer.sh 等 Bash 脚本回归测试
#   - E2E：frontend 的 playwright test（仅在 --scope e2e 时显式执行，不含在 all 内）
# 所有步骤默认全部执行并在结尾汇总；任一步骤失败则整体以非零码退出。

set -uo pipefail

SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_ROOT="$(cd -- "$SCRIPT_DIR/.." && pwd)"

SCOPE="all"
SKIP_BUILD=false
SKIP_TYPE_CHECK=false
PACKAGE=""
TEST_PATH=""
SKIP_BACKEND_CHECK=false
SKIP_BROWSER_CHECK=false
BACKEND_HEALTH_URL="${INSPECT_BACKEND_HEALTH_URL:-http://localhost:18080/health}"
E2E_ARGS=()
UNKNOWN_ARGS=()
FAILURES=()

color() {
    local code="$1"; shift
    if [[ -t 1 ]]; then
        printf '\033[%sm%s\033[0m\n' "$code" "$*"
    else
        printf '%s\n' "$*"
    fi
}

write_color() {
    local message="$1"; local color_name="${2:-White}"
    case "$color_name" in
        Red) color "31" "$message" ;;
        Green) color "32" "$message" ;;
        Yellow) color "33" "$message" ;;
        Blue) color "34" "$message" ;;
        Cyan) color "36" "$message" ;;
        Gray) color "90" "$message" ;;
        *) printf '%s\n' "$message" ;;
    esac
}

die() { write_color "❌ $*" "Red"; exit 1; }

show_help() {
    cat <<'EOF'
测试与质量校验统一入口（Bash 版）

用法:
  ./scripts/test.sh [选项]
  ./scripts/test.sh --scope e2e [E2E 选项] [-- playwright 参数...]

选项:
  --scope <all|backend|frontend|installer|deploy|e2e>
                                   校验范围，默认 all（all 不含 e2e）
  --skip-build                     跳过后端 go build
  --skip-type-check                跳过前端 tsc 类型检查
  --package <模式>                 仅测试指定 Go 包（如 ./internal/devices/...，跳过 gofmt 与 go build）
  --test-path <正则>               仅运行路径匹配的前端 jest 用例（TDD 快速反馈，跳过 tsc）
  --skip-backend-check             [e2e] 跳过后端健康检查
  --skip-browser-check             [e2e] 跳过 chromium 安装检查
  --help, -h                       显示帮助

E2E 环境变量与透传（仅 --scope e2e 生效）:
  INSPECT_BACKEND_HEALTH_URL       后端健康端点，默认 http://localhost:18080/health
  PLAYWRIGHT_BASE_URL              前端地址，默认 http://localhost:13000（由 playwright.config.ts 读取）

示例:
  ./scripts/test.sh
  ./scripts/test.sh --scope backend --package ./internal/devices/...
  ./scripts/test.sh --scope frontend --test-path tests/frontend/monitoring
  ./scripts/test.sh --scope e2e
  ./scripts/test.sh --scope e2e --headed --grep 总览
  ./scripts/test.sh --scope e2e -- --ui
EOF
}

parse_args() {
    local has_double_dash=false
    while [[ $# -gt 0 ]]; do
        case "$1" in
            --scope) [[ $# -ge 2 ]] || die "缺少 --scope 参数值"; SCOPE="$2"; shift 2 ;;
            backend|frontend|installer|deploy|e2e|all) SCOPE="$1"; shift ;;
            --skip-build) SKIP_BUILD=true; shift ;;
            --skip-type-check) SKIP_TYPE_CHECK=true; shift ;;
            --package) [[ $# -ge 2 ]] || die "缺少 --package 参数值"; PACKAGE="$2"; shift 2 ;;
            --test-path) [[ $# -ge 2 ]] || die "缺少 --test-path 参数值"; TEST_PATH="$2"; shift 2 ;;
            --skip-backend-check) SKIP_BACKEND_CHECK=true; shift ;;
            --skip-browser-check) SKIP_BROWSER_CHECK=true; shift ;;
            --help|-h) show_help; exit 0 ;;
            --) has_double_dash=true; shift; E2E_ARGS+=("$@"); break ;;
            *) UNKNOWN_ARGS+=("$1"); shift ;;
        esac
    done
    case "$SCOPE" in
        all|backend|frontend|installer|deploy|e2e) ;;
        *) die "--scope 仅支持 all、backend、frontend、installer、deploy、e2e" ;;
    esac

    if [[ "$SCOPE" == "e2e" ]]; then
        if [[ "${#UNKNOWN_ARGS[@]}" -gt 0 ]]; then
            E2E_ARGS=("${UNKNOWN_ARGS[@]}" ${E2E_ARGS[@]+"${E2E_ARGS[@]}"})
        fi
    else
        if [[ "${#UNKNOWN_ARGS[@]}" -gt 0 ]]; then
            die "未知参数: ${UNKNOWN_ARGS[0]}"
        fi
        if [[ "$has_double_dash" == true || "${#E2E_ARGS[@]}" -gt 0 ]]; then
            die "仅 --scope e2e 支持透传额外参数"
        fi
    fi
}

# 执行一个校验步骤：成功打勾、失败记录并继续（不中断后续步骤）。
run_step() {
    local name="$1"; local working_directory="$2"; shift 2

    write_color "" "White"
    write_color "🔄 ${name}..." "Cyan"
    if [[ ! -d "$working_directory" ]]; then
        write_color "⚠️ 跳过 ${name}：目录不存在 (${working_directory})" "Yellow"
        return
    fi

    if (cd "$working_directory" && "$@"); then
        write_color "✅ ${name} 通过" "Green"
    else
        write_color "❌ ${name} 失败" "Red"
        FAILURES+=("$name")
    fi
}

# gofmt -l 列出未格式化文件时退出码仍为 0，须自行判空才能当门禁。
# 依赖 .gitattributes 的 `*.go text eol=lf`，否则 Windows 上 CRLF 检出会让全仓文件都被报出。
gofmt_check() {
    local unformatted
    unformatted="$(gofmt -l "$@")"
    if [[ -n "$unformatted" ]]; then
        while IFS= read -r file; do
            printf '   未格式化: %s\n' "$file"
        done <<< "$unformatted"
        echo "文件未经 gofmt 格式化，请运行 gofmt -w"
        return 1
    fi
}

go_package_test() {
    local name="$1"; local working_directory="$2"; local pattern="$3"
    if [[ ! -d "$working_directory" ]]; then
        return
    fi

    local found=""
    found="$(cd "$working_directory" && go list "$pattern" 2>/dev/null || true)"
    if [[ -z "$found" ]]; then
        write_color "⏭️ 跳过 ${name}：模块内无匹配包 (${pattern})" "Gray"
        return
    fi

    run_step "$name" "$working_directory" go test "$pattern" -count=1
}

test_backend() {
    local backend_dir="$PROJECT_ROOT/backend-go"
    local tests_dir="$PROJECT_ROOT/tests/backend-go"

    if [[ -n "$PACKAGE" ]]; then
        go_package_test "后端主模块测试 ($PACKAGE)" "$backend_dir" "$PACKAGE"
        go_package_test "后端外置测试模块 ($PACKAGE)" "$tests_dir" "$PACKAGE"
        return
    fi

    run_step "后端格式检查 (gofmt -l)" "$backend_dir" gofmt_check ./cmd ./internal
    run_step "外置测试格式检查 (gofmt -l)" "$tests_dir" gofmt_check .
    if [[ "$SKIP_BUILD" != true ]]; then
        run_step "后端构建 (go build ./...)" "$backend_dir" go build ./...
    fi
    run_step "后端主模块测试 (backend-go)" "$backend_dir" go test ./... -count=1
    run_step "后端外置测试模块 (tests/backend-go)" "$tests_dir" go test ./... -count=1
}

test_frontend() {
    local frontend_dir="$PROJECT_ROOT/frontend"

    if [[ -n "$TEST_PATH" ]]; then
        run_step "前端单元测试 (jest: $TEST_PATH)" "$frontend_dir" pnpm test --runInBand "$TEST_PATH"
        return
    fi

    if [[ "$SKIP_TYPE_CHECK" != true ]]; then
        run_step "前端类型检查 (tsc --noEmit)" "$frontend_dir" pnpm run type-check
    fi
    run_step "前端单元测试 (jest)" "$frontend_dir" pnpm test --runInBand
}

find_powershell_host() {
    if command -v powershell.exe >/dev/null 2>&1; then
        command -v powershell.exe
        return
    fi
    if command -v pwsh >/dev/null 2>&1; then
        command -v pwsh
        return
    fi
    die "未找到 powershell.exe 或 pwsh，无法运行安装脚本测试"
}

test_installer() {
    local ps_host
    ps_host="$(find_powershell_host)"

    local test_files=()
    if [[ -d "$PROJECT_ROOT/tests/installer" ]]; then
        while IFS= read -r -d '' file; do test_files+=("$file"); done < <(find "$PROJECT_ROOT/tests/installer" -maxdepth 1 -type f -name '*.test.ps1' -print0)
    fi
    if [[ -d "$PROJECT_ROOT/installer/tests" ]]; then
        while IFS= read -r -d '' file; do test_files+=("$file"); done < <(find "$PROJECT_ROOT/installer/tests" -maxdepth 1 -type f -name '*.tests.ps1' -print0)
    fi

    if [[ "${#test_files[@]}" -eq 0 ]]; then
        write_color "⚠️ 跳过安装脚本测试：未找到测试文件" "Yellow"
        return
    fi

    local sorted_files=()
    while IFS= read -r file; do sorted_files+=("$file"); done < <(printf '%s\n' "${test_files[@]}" | sort)

    local test_file
    for test_file in "${sorted_files[@]}"; do
        run_step "安装脚本测试 ($(basename "$test_file"))" "$PROJECT_ROOT" "$ps_host" -NoProfile -ExecutionPolicy Bypass -File "$test_file"
    done
}

test_deploy() {
    local test_files=()
    if [[ -d "$PROJECT_ROOT/tests/deploy" ]]; then
        while IFS= read -r -d '' file; do test_files+=("$file"); done < <(find "$PROJECT_ROOT/tests/deploy" -maxdepth 1 -type f -name '*.test.sh' -print0)
    fi

    if [[ "${#test_files[@]}" -eq 0 ]]; then
        write_color "⚠️ 跳过部署脚本测试：未找到测试文件" "Yellow"
        return
    fi

    local sorted_files=()
    while IFS= read -r file; do sorted_files+=("$file"); done < <(printf '%s\n' "${test_files[@]}" | sort)

    local test_file
    for test_file in "${sorted_files[@]}"; do
        run_step "部署脚本测试 ($(basename "$test_file"))" "$PROJECT_ROOT" bash "$test_file"
    done
}

check_e2e_backend() {
    write_color "" "White"
    write_color "🔄 检查后端健康端点 ($BACKEND_HEALTH_URL)..." "Cyan"
    if curl -fsS --max-time 5 "$BACKEND_HEALTH_URL" >/dev/null 2>&1; then
        write_color "✅ 后端在线" "Green"
        return 0
    fi
    write_color "❌ 后端不可达；E2E 的 global-setup 需要真实登录，请先运行 ./scripts/dev-start.sh" "Red"
    write_color "   如后端跑在其他地址，设置 INSPECT_BACKEND_HEALTH_URL 或加 --skip-backend-check" "Yellow"
    return 1
}

# playwright 的浏览器与库版本一一绑定，升级 @playwright/test 后须重新安装对应 revision；
# install 本身幂等：已安装时只校验标记文件、不联网。
check_e2e_browser() {
    local frontend_dir="$1"
    write_color "" "White"
    write_color "🔄 确保 chromium 已安装（与 @playwright/test 版本匹配）..." "Cyan"
    if (cd "$frontend_dir" && pnpm exec playwright install chromium); then
        write_color "✅ chromium 已就绪" "Green"
        return 0
    fi
    write_color "❌ chromium 安装失败" "Red"
    return 1
}

test_e2e() {
    local frontend_dir="$PROJECT_ROOT/frontend"
    if [[ ! -d "$frontend_dir" ]]; then
        write_color "❌ 前端目录不存在: $frontend_dir" "Red"
        FAILURES+=("前端 E2E 测试 (frontend 目录不存在)")
        return
    fi

    if [[ "$SKIP_BACKEND_CHECK" != true ]]; then
        if ! check_e2e_backend; then
            FAILURES+=("E2E 后端健康检查 ($BACKEND_HEALTH_URL)")
            return
        fi
    fi

    if [[ "$SKIP_BROWSER_CHECK" != true ]]; then
        if ! check_e2e_browser "$frontend_dir"; then
            FAILURES+=("E2E chromium 安装检查")
            return
        fi
    fi

    local step_name="前端 E2E 测试 (playwright)"
    if [[ "${#E2E_ARGS[@]}" -gt 0 ]]; then
        step_name="前端 E2E 测试 (playwright: ${E2E_ARGS[*]})"
    fi
    local prev_failures="${#FAILURES[@]}"
    run_step "$step_name" "$frontend_dir" pnpm test:e2e ${E2E_ARGS[@]+"${E2E_ARGS[@]}"}
    if [[ "${#FAILURES[@]}" -gt "$prev_failures" ]]; then
        write_color "   报告: frontend/playwright-report/index.html" "Yellow"
    fi
}

main() {
    parse_args "$@"

    write_color "🧪 测试校验入口 (范围: $SCOPE)" "Blue"
    write_color "============================================================" "Cyan"

    case "$SCOPE" in
        backend) test_backend ;;
        frontend) test_frontend ;;
        installer) test_installer ;;
        deploy) test_deploy ;;
        e2e) test_e2e ;;
        all) test_backend; test_frontend; test_installer; test_deploy ;;
    esac

    write_color "" "White"
    write_color "============================================================" "Cyan"
    if [[ "${#FAILURES[@]}" -gt 0 ]]; then
        write_color "❌ 校验失败的步骤 (${#FAILURES[@]}):" "Red"
        local item
        for item in "${FAILURES[@]}"; do
            write_color "   - $item" "Red"
        done
        exit 1
    fi

    write_color "✅ 全部校验通过" "Green"
}

main "$@"
