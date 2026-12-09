# Inspect 脚本目录结构

本目录包含项目当前仍在维护的脚本。数据库脚本已收敛为根目录下的
`db-manage.ps1` / `db-manage.sh`，开发脚本已收敛为根目录下的
`dev-start.ps1` / `dev-start.sh`，生产环境启动入口为
`prod-start.ps1` / `prod-start.sh`，测试维护目录目前仅保留缓存清理入口。

## 目录结构

```text
scripts/
├── dev-start.ps1      # 开发环境设置、启动、诊断统一入口
├── dev-start.sh       # 开发环境设置、启动、诊断统一入口 Bash 版
├── prod-start.ps1     # 生产环境 Docker Compose 启动、状态、日志和停止入口
├── prod-start.sh      # 生产环境 Docker Compose 启动、状态、日志和停止入口 Bash 版
├── db-manage.ps1      # 数据库统一管理、初始化、验证与管理员种子
├── db-manage.sh       # 数据库统一管理 Bash 版
├── test.ps1           # 测试与质量校验统一入口（后端、前端、installer、deploy、e2e）
├── test.sh            # 测试与质量校验统一入口 Bash 版
├── clean-cache.ps1    # 缓存、临时文件、日志和测试产物清理
├── clean-cache.sh     # 缓存、临时文件、日志和测试产物清理 Bash 版
├── inspect-installer.sh # Ubuntu 生产环境一键安装与原地升级器（预编译 Release，单文件自包含）
├── uninstall.sh       # Ubuntu 卸载（默认保留数据库与备份，--purge-data 才彻底删除）
├── disk-inspect.sh    # Ubuntu 生产环境磁盘空间与快速增长只读排查脚本（单文件自包含）
├── build-installer.ps1 # 构建 Windows Inno Setup 安装包（PowerShell 版）
├── mib/
│   └── extract-huawei-knowledge.py # 华为 4 类官方 .docx 知识库与兼容告警字典抽取脚本
├── lib/
│   ├── common.ps1     # 本地开发/运维脚本共享公共库（PowerShell 版）
│   └── common.sh      # 本地开发/运维脚本共享公共库（Bash 版）
└── README.md
```

> Python 后端相关脚本已迁移至 `legacy/scripts/`，仅保留历史参考。

> `inspect-installer.sh`、`uninstall.sh`、`disk-inspect.sh` 是**目标平台专用**脚本，运行于待部署或已部署的
> Ubuntu 主机而非开发机，因此不提供 `.ps1` 对应版本。详见 [docs/deployment/ubuntu-production.md](../docs/deployment/ubuntu-production.md)。

## 公共脚本库（scripts/lib/）

- `scripts/lib/common.sh` & `scripts/lib/common.ps1`：供 `dev-start.*`、`prod-start.*`、`db-manage.*` 复用的仓库根解析、`.env` 读取、Docker Compose 自动探测、端口提取与 `VERSION` 读取工具。
  > `inspect-installer.sh` 刻意保持零外部脚本 `source` 依赖的独立单文件形态，以支持直接通过 `curl | sudo bash` 远程引导执行。

## Ubuntu 一键安装与原地升级（inspect-installer.sh）

面向「干净 Ubuntu Server 首次安装」与「已部署环境原地升级」的统一入口（`--mode auto` 自动检测 `/opt/inspect/config/.env` 是否存在，目标机无需 `git` / `Go` / `pnpm`）：

### 首次安装

```bash
# 从 GitHub 拉取最新 Release 并完成原生安装（PostgreSQL 16 + Redis + 后端 + 前端 + Nginx）
curl -fsSL --connect-timeout 15 --max-time 60 https://raw.githubusercontent.com/Izumi0527/inspect/main/scripts/inspect-installer.sh \
  | sudo bash -s -- --domain inspect.example.com --yes

# 国内镜像加速拉取脚本并锁定到指定 Release 版本，同时将数据（数据库/备份/报告/日志）挂载到已有数据盘 /data（指定 --version 可跳过 GitHub API 查询）
curl -fsSL --connect-timeout 15 --max-time 60 https://ghfast.top/https://raw.githubusercontent.com/Izumi0527/inspect/refs/tags/v1.1.40/scripts/inspect-installer.sh \
  | sudo bash -s -- --domain inspect.example.com --version v1.1.40 \
    --data-dir /data --yes

# 如需仅将 PostgreSQL 挂载到独立裸盘，可使用 --pg-data-disk /dev/sdb（与 --data-dir 互斥）
curl -fsSL --connect-timeout 15 --max-time 60 https://raw.githubusercontent.com/Izumi0527/inspect/refs/tags/v1.1.40/scripts/inspect-installer.sh \
  | sudo bash -s -- --domain inspect.example.com --version v1.1.40 \
    --pg-data-disk /dev/sdb --yes
```

- **数据盘自动探测与 `--data-dir`**：首次安装时若未指定 `--data-dir` 或 `--pg-data-disk`，脚本会自动探测已挂载的独立可写数据盘（优先 `/data`，否则取可用空间最大的非系统分区且 ≥ 10 GB）；若宿主机 `/var/lib/postgresql` 或目标盘 `postgresql` 目录已存在非空数据则安全跳过自动挂载以防遮盖。交互模式默认提示 `[Y/n]` 确认，`--yes` 模式自动启用（将 `/var/lib/postgresql`、`/opt/inspect/backups`、`/opt/inspect/data`、`/opt/inspect/logs` 绑定挂载至该目录并写入 `/etc/fstab`）；如需强制留在系统盘，可显式传入 `--data-dir none`（或 `off`）。

### 一键原地升级

```bash
# 升级到最新 Release（自动检测 /opt/inspect/config/.env）
curl -fsSL --connect-timeout 15 --max-time 60 https://raw.githubusercontent.com/Izumi0527/inspect/main/scripts/inspect-installer.sh \
  | sudo bash -s -- --yes

# 国内镜像加速拉取脚本并升级到最新 Release
curl -fsSL --connect-timeout 15 --max-time 60 https://ghfast.top/https://raw.githubusercontent.com/Izumi0527/inspect/main/scripts/inspect-installer.sh \
  | sudo bash -s -- --yes

# 指定目标版本 / 预演 / 强制同版本覆盖 / 自定义历史版本保留数
sudo ./scripts/inspect-installer.sh --version v1.2.0 --yes
sudo ./scripts/inspect-installer.sh --dry-run
sudo ./scripts/inspect-installer.sh --force --yes
sudo ./scripts/inspect-installer.sh --keep-releases 3 --keep-backups 3 --yes
sudo ./scripts/inspect-installer.sh --skip-backup --yes   # 跳过升级前 pg_dump 备份（不建议生产使用）
```

### 升级、回滚与版本清理机制

- **版本切换与自动回滚**：解压目标 Release 至 `/opt/inspect/releases/<version>` 后原子切换 `/opt/inspect/current` 软链，重启服务并校验 `/health` 返回版本号是否与目标一致；若重启或健康检查/版本断言失败，自动将 `/opt/inspect/current` 切回上一版本、还原 systemd 单元并重启恢复服务。`.env`、`credentials.txt` 与数据库全程保留。
- **版本与备份清理（`--keep-releases <N>` / `--keep-backups <N>`）**：升级成功后自动清理 `/opt/inspect/releases/` 下的过期版本目录，默认保留当前软链指向版本及最近 `2` 个历史版本（须为正整数）；同时清理 `/opt/inspect/backups/postgres/` 下的过期升级前快照 `inspect-pre-upgrade-*.dump`，默认保留最近 `3` 份（不触碰每日定时备份 `inspect_*.dump`，每日备份默认保留 `7` 天）。
- **加速与直连**：国内网络默认使用 `GH_PROXY=https://ghfast.top/` 加速 GitHub 下载，可通过 `--gh-proxy ''` 直连 GitHub。
- **全部逻辑包在 `main()` 内、最后一行才调用**，避免 `curl | bash` 未完整下载即执行到一半；无控制终端或后台进程组场景需显式传入 `--yes`。

> `raw.githubusercontent.com` 存在约 5 分钟 CDN 缓存，脚本推送后不会立即生效；
> 调试期可加 `-H 'Cache-Control: no-cache'`。

## 卸载（uninstall.sh）

```bash
# 预演：打印将要执行的全部操作，不做任何改动
sudo ./scripts/uninstall.sh --dry-run

# 默认卸载：停服务、删单元与站点、删源码与构建产物；保留数据库、config、backups
sudo ./scripts/uninstall.sh

# 彻底删除：额外删掉数据库、凭据、备份与 inspect 系统用户（需键入 DELETE 二次确认）
sudo ./scripts/uninstall.sh --purge-data
```

分级设计：默认卸载是**可逆的**（重新部署即可恢复服务，数据仍在），破坏性操作必须同时满足
「显式传 `--purge-data`」与「手工键入 DELETE」两个条件，`--yes` 可跳过后者。

中转目录 `/usr/local/src/inspect` 刻意不删除：卸载脚本自身就在其中，删掉它等于在执行过程中
删除自己（bash 惰性读取脚本文件，可能导致执行截断），且用户随后无法再次运行卸载——例如先做
默认卸载、稍后才决定 `--purge-data`。该目录会在残留清单中列出，由人工决定何时 `rm -rf`。

刻意不自动处理的部分：`postgresql` / `redis` / `nginx` / `nodejs` / `go` 等共享软件包不卸载，
`/etc/fstab` 的 pgdata / `--data-dir` 挂载项不修改，数据盘不卸载也不格式化——脚本执行完会打印残留清单，
由人工决策。若安装时启用了 `--data-dir` 绑定挂载，卸载前请先确认是否需要保留数据盘中的数据目录。
`--reset-firewall` 用于撤销本项目新增的 ufw 规则（5514/tcp、5514/udp、162/udp；不触碰 22 / 80 / 443）。

## Linux 发布产物（GitHub Actions）

Linux Release 构建已收口至 [`.github/workflows/release.yml`](../.github/workflows/release.yml)，不再在 `scripts/` 下维护本地 `build-release.*` 脚本。

推送 `v*` tag 触发 `.github/workflows/release.yml`，流水线会校验 tag 与 `VERSION` 文件一致
（不一致直接失败），构建双架构（`amd64` / `arm64`）预编译 Release 压缩包（含静态后端二进制、前端构建产物、`database/database-init-complete.sql`、`VERSION`、`LICENSE`）与 `.sha256` 校验文件，再创建 GitHub Release。

## Windows 安装包（build-installer.ps1）

基于 `installer/inspect.iss` 构建 Windows Inno Setup 安装包（产出 `build/installer-output/InspectSetup.exe`），
自动校验 `installer/config/.env.example` 契约并为 `installer/scripts/*.ps1` 补齐 UTF-8 BOM，
从仓库根 `VERSION` 注入版本号后依次构建后端、前端并调用 `ISCC` 打包：

```powershell
.\scripts\build-installer.ps1 [-SkipBackend] [-SkipFrontend] [-SkipInstaller]
```

## 华为知识库抽取（mib/extract-huawei-knowledge.py）

仅依赖 Python 标准库，从华为 4 类官方 `.docx` 文档（MIB 上/下册、日志参考、告警处理，默认扫描 `docs/vendor/`）
流式抽取全量 MIB / 告警 / 日志知识库、VRP 模块设施映射与兼容版告警字典：

```bash
python3 scripts/mib/extract-huawei-knowledge.py [--docx <path>] [--only-alarms] [--out-json <path>] [--out-ts <path>] [--dry-run]
```

- 默认全量生成：`huawei-mib-catalog.json.gz`、`huawei-alarms-kb.json.gz`、`huawei-logs-kb.json.gz`、`huawei-alarms.json`、`vrp_modules_generated.go` 与 `trap-oids.ts`；
- `--only-alarms`：仅生成兼容版 `huawei-alarms.json`（`--out-json`）与 `trap-oids.ts`（`--out-ts`）；
- `--docx`：指定单个 MIB `.docx` 覆盖默认的 `--docx-dir` 自动扫描；`--dry-run` 仅解析输出统计不落盘。

## 快速开始

### 环境设置

```powershell
.\scripts\dev-start.ps1 -Setup
```

```bash
./scripts/dev-start.sh --setup
```

### 启动开发服务

```powershell
.\scripts\dev-start.ps1
```

```bash
./scripts/dev-start.sh
```

也可以手动启动：

```powershell
cd backend-go
go run ./cmd/api

cd frontend
pnpm dev
```

## 开发环境管理

统一入口：

```powershell
.\scripts\dev-start.ps1 [-Setup] [-Diagnose] [-Services <database|backend|frontend|all>]
```

```bash
./scripts/dev-start.sh [--setup] [--diagnose] [--services <database|backend|frontend|all>]
```

常用命令：

```powershell
# 初始化完整开发环境（前置检查、配置文件、数据库、后端、前端、测试验证）
.\scripts\dev-start.ps1 -Setup

# 初始化开发环境但跳过测试验证
.\scripts\dev-start.ps1 -Setup -SkipTests

# 初始化开发环境但跳过数据库环境设置
.\scripts\dev-start.ps1 -Setup -SkipDatabase

# 启动全部开发服务
.\scripts\dev-start.ps1

# 仅启动数据库
.\scripts\dev-start.ps1 -Services database

# 启动数据库和后端
.\scripts\dev-start.ps1 -Services backend

# 仅启动前端
.\scripts\dev-start.ps1 -Services frontend

# 跳过启动后的健康检查
.\scripts\dev-start.ps1 -SkipHealthCheck

# 仅执行开发环境诊断，不启动服务
.\scripts\dev-start.ps1 -Diagnose

# 输出更详细的诊断信息
.\scripts\dev-start.ps1 -Diagnose -Verbose
```

```bash
# 初始化完整开发环境（前置检查、配置文件、数据库、后端、前端、测试验证）
./scripts/dev-start.sh --setup

# 初始化开发环境但跳过测试验证
./scripts/dev-start.sh --setup --skip-tests

# 初始化开发环境但跳过数据库环境设置
./scripts/dev-start.sh --setup --skip-database

# 启动全部开发服务
./scripts/dev-start.sh

# 仅启动数据库
./scripts/dev-start.sh --services database

# 启动数据库和后端
./scripts/dev-start.sh --services backend

# 仅启动前端
./scripts/dev-start.sh --services frontend

# 跳过启动后的健康检查
./scripts/dev-start.sh --skip-health-check

# 仅执行开发环境诊断，不启动服务
./scripts/dev-start.sh --diagnose

# 输出更详细的诊断信息
./scripts/dev-start.sh --diagnose --verbose
```

`dev-start.ps1 -Setup` 已合并原环境设置脚本能力：

- 检查 Git、Docker、Node.js、pnpm、Go 等前置工具
- 创建根环境文件和 `frontend/.env.local`
- 拉取并启动数据库容器
- 下载 Go 依赖并执行数据库迁移
- 安装前端依赖并执行类型检查、代码检查
- 可选执行后端和前端测试验证（内部委托调用 `scripts/test.ps1` / `scripts/test.sh`）
- 启动数据库服务时内部委托调用 `scripts/db-manage.ps1` / `scripts/db-manage.sh`

`dev-start.ps1` 默认启动开发服务：

- `database`：启动 PostgreSQL 与 Redis
- `backend`：启动数据库与 Go 后端 API
- `frontend`：启动前端开发服务器
- `all`：启动数据库、后端和前端

诊断模式会检查必需工具、Docker 服务、数据库容器、配置文件、目录结构、
端口占用和 Docker 网络，并给出下一步建议。

## 生产环境管理

统一入口：

```powershell
.\scripts\prod-start.ps1 [-Action <start|stop|restart|status|logs|build|pull|config|down>]
```

```bash
./scripts/prod-start.sh [--action <start|stop|restart|status|logs|build|pull|config|down>]
```

生产脚本默认使用 `docker-compose.prod.yml`，环境变量文件优先级为：

1. `-EnvFile` 显式指定的文件
2. 根目录 `.env.production`
3. 根目录 `.env`
4. 当前 PowerShell 进程中的环境变量

Bash 版同样遵循上述优先级，最后回退到当前 Shell 进程中的环境变量。

启动前会检查生产必需变量：

- `POSTGRES_PASSWORD`
- `REDIS_PASSWORD`
- `SECRET_KEY`
- `JWT_SECRET_KEY`

常用命令：

```powershell
# 启动生产核心服务
.\scripts\prod-start.ps1

# 使用指定生产环境变量文件启动
.\scripts\prod-start.ps1 -EnvFile .env.production

# 启动前拉取镜像，并重新构建本地镜像
.\scripts\prod-start.ps1 -Pull -Build

# 启用 Nginx profile（要求先准备 config/nginx 与 ssl 目录）
.\scripts\prod-start.ps1 -WithNginx

# 仅查看生产服务状态
.\scripts\prod-start.ps1 -Action status

# 查看后端日志
.\scripts\prod-start.ps1 -Action logs -Service backend -Follow

# 校验生产 Compose 配置
.\scripts\prod-start.ps1 -Action config

# 预览将要执行的 docker compose 命令，不实际执行
.\scripts\prod-start.ps1 -DryRun

# 停止生产服务
.\scripts\prod-start.ps1 -Action stop
```

```bash
# 启动生产核心服务
./scripts/prod-start.sh

# 使用指定生产环境变量文件启动
./scripts/prod-start.sh --env-file .env.production

# 启动前拉取镜像，并重新构建本地镜像
./scripts/prod-start.sh --pull --build

# 启用 Nginx profile（要求先准备 config/nginx 与 ssl 目录）
./scripts/prod-start.sh --with-nginx

# 仅查看生产服务状态
./scripts/prod-start.sh --action status

# 查看后端日志
./scripts/prod-start.sh --action logs --service backend --follow

# 校验生产 Compose 配置
./scripts/prod-start.sh --action config

# 预览将要执行的 docker compose 命令，不实际执行
./scripts/prod-start.sh --dry-run

# 停止生产服务
./scripts/prod-start.sh --action stop
```

`down` 动作会移除生产容器和网络；如需删除数据卷必须显式追加
`-RemoveVolumes`，执行前请确认已有备份。

## 数据库管理

统一入口：

```powershell
.\scripts\db-manage.ps1 <start|stop|reset|backup|status|logs|init|verify|seed-admin> [-Force] [-Help]
```

```bash
./scripts/db-manage.sh <start|stop|reset|backup|status|logs|init|verify|seed-admin>
```

`-Help` 显示 PowerShell 版详细帮助；`-Force` 用于 `init` / `reset` 操作跳过交互确认。
如果 Bash 环境提示没有执行权限，可改用 `bash scripts/db-manage.sh ...` 执行。

常用命令：

```powershell
# 启动 PostgreSQL 与 Redis
.\scripts\db-manage.ps1 start

# 查看数据库服务状态
.\scripts\db-manage.ps1 status

# 查看数据库服务日志
.\scripts\db-manage.ps1 logs

# 执行完整初始化（基础配置 + 内置模板）
.\scripts\db-manage.ps1 init

# 仅执行基础初始化
.\scripts\db-manage.ps1 init -InitOnly

# 仅导入内置模板
.\scripts\db-manage.ps1 init -TemplatesOnly

# 静态验证整合 SQL、文档归档和 Docker 引用
.\scripts\db-manage.ps1 verify

# 初始化默认管理员账号与 RBAC（用默认口令 admin123 初始化时，首登将被强制改密；建议直接设置强口令）
.\scripts\db-manage.ps1 seed-admin -Username admin -Password '<your-strong-password>' -Email admin@admin.com -Role superadmin

# 停止服务
.\scripts\db-manage.ps1 stop
```

```bash
# 启动 PostgreSQL 与 Redis
./scripts/db-manage.sh start

# 查看数据库服务状态
./scripts/db-manage.sh status

# 执行完整初始化（基础配置 + 内置模板）
./scripts/db-manage.sh init --force

# 仅执行基础初始化
./scripts/db-manage.sh init --init-only --force

# 仅导入内置模板
./scripts/db-manage.sh init --templates-only --force

# 静态验证整合 SQL、文档归档和 Docker 引用
./scripts/db-manage.sh verify

# 初始化默认管理员账号与 RBAC（用默认口令 admin123 初始化时，首登将被强制改密；建议直接设置强口令）
./scripts/db-manage.sh seed-admin --username admin --password '<your-strong-password>' --email admin@admin.com --role superadmin
```

`db-manage.ps1 init` 和 `db-manage.sh init` 均已合并原独立初始化脚本的能力：

- 基础数据库初始化
- TimescaleDB 扩展、hypertable、压缩策略和保留策略配置
- 带宽单位迁移
- 18 个内置巡检模板导入
- 静态整合验证

## 测试与维护

测试与质量校验已收敛到统一入口 `scripts/test.ps1` / `scripts/test.sh`，
封装后端构建+测试与前端类型检查+单元测试，并支持按范围选择。
缓存清理收敛到 `scripts/clean-cache.ps1` / `scripts/clean-cache.sh`。

### 测试统一入口

```powershell
# 默认全量校验（backend + frontend + installer + deploy，不含 e2e）
.\scripts\test.ps1

# 仅后端（go build + backend-go 单测 + tests/backend-go 外置测试模块）
.\scripts\test.ps1 -Scope backend

# 指定单个 Go 包快速 TDD 回归（跳过 go build）
.\scripts\test.ps1 -Scope backend -Package ./internal/snmpmib

# 仅前端（tsc 类型检查 + jest 单元测试，支持 -TestPath 定向）
.\scripts\test.ps1 -Scope frontend

# 安装包脚本 / 部署脚本回归测试
.\scripts\test.ps1 -Scope installer
.\scripts\test.ps1 -Scope deploy

# 跳过后端构建 / 前端类型检查
.\scripts\test.ps1 -SkipBuild -SkipTypeCheck
```

```bash
# 默认全量校验（backend + frontend + installer + deploy，不含 e2e）
./scripts/test.sh

# 仅后端 / 指定单个 Go 包（跳过 gofmt 与 go build）
./scripts/test.sh --scope backend
./scripts/test.sh --scope backend --package ./internal/snmpmib

# 仅前端（支持 --test-path 定向）
./scripts/test.sh --scope frontend

# 安装包脚本 / 部署脚本回归测试
./scripts/test.sh --scope installer
./scripts/test.sh --scope deploy

# 跳过后端构建 / 前端类型检查
./scripts/test.sh --skip-build --skip-type-check
```

> 后端测试分为两部分：`backend-go` 主模块自带的少量单测，以及
> `tests/backend-go` 外置测试模块（契约/单元测试主体，通过 sqlmock 离线运行）。
> 统一入口会依次执行两者。

#### 前端 E2E 测试（`--scope e2e` / `-Scope e2e`）

E2E（`tests/frontend/e2e`，Playwright）已整合进 `scripts/test.ps1` / `scripts/test.sh` 的
`e2e` scope。由于它需要真实后端登录且会拉起浏览器，**默认 `all` 范围不包含 `e2e`**，需显式指定：

- 前置检查后端健康端点（默认 `http://localhost:18080/health`，可用 `INSPECT_BACKEND_HEALTH_URL` 覆盖）；
  可通过 `-SkipBackendCheck` / `--skip-backend-check` 跳过
- 自动确保 Chromium 与 `@playwright/test` 版本匹配（`playwright install` 幂等）；
  可通过 `-SkipBrowserCheck` / `--skip-browser-check` 跳过
- 前端 dev server 由 `frontend/playwright.config.ts` 的 `webServer` 自动拉起或复用
- 其余参数透传给 `playwright test`（Bash 版支持在 `--` 后透传或直接追加 Playwright 参数）

```powershell
.\scripts\test.ps1 -Scope e2e                              # 全部用例
.\scripts\test.ps1 -Scope e2e --ui                         # UI 模式
.\scripts\test.ps1 -Scope e2e --headed --grep 总览         # 有头模式 + 标题过滤
.\scripts\test.ps1 -Scope e2e -SkipBackendCheck --list
```

```bash
./scripts/test.sh --scope e2e
./scripts/test.sh --scope e2e -- --ui
./scripts/test.sh --scope e2e --headed --grep 总览
./scripts/test.sh --scope e2e --skip-backend-check --list
```

失败报告在 `frontend/playwright-report/index.html`，登录态缓存在
`frontend/test-results/.auth/`，两者均已 gitignore。

### 底层验证命令（参考）

需要单独定位某模块时，可直接运行对应命令：

```powershell
# 后端测试
Push-Location backend-go
go test ./...
Pop-Location

# 前端类型检查
Push-Location frontend
pnpm run type-check
Pop-Location

# 前端单元测试
Push-Location frontend
pnpm test -- --runInBand
Pop-Location

# 前端 E2E 测试
Push-Location frontend
pnpm run test:e2e
Pop-Location
```

### 缓存清理

```powershell
# 交互式选择清理项
.\scripts\clean-cache.ps1

# 预览将要清理的内容，不实际删除
.\scripts\clean-cache.ps1 -All -WhatIf

# 清理所有缓存并跳过确认
.\scripts\clean-cache.ps1 -All -Force

# 仅清理前端构建缓存
.\scripts\clean-cache.ps1 -Frontend

# 仅清理 Go 构建缓存和编译产物
.\scripts\clean-cache.ps1 -GoBuild

# 仅清理历史重复报表输出目录（backend-go/backend-go）
.\scripts\clean-cache.ps1 -ReportArtifacts

# 仅清理 Playwright 测试报告和结果
.\scripts\clean-cache.ps1 -Playwright
```

```bash
# 交互式选择清理项
./scripts/clean-cache.sh

# 预览将要清理的内容，不实际删除
./scripts/clean-cache.sh --all --what-if

# 清理所有缓存并跳过确认
./scripts/clean-cache.sh --all --force

# 仅清理前端构建缓存
./scripts/clean-cache.sh --frontend

# 仅清理 Go 构建缓存和编译产物
./scripts/clean-cache.sh --go-build

# 仅清理历史重复报表输出目录（backend-go/backend-go）
./scripts/clean-cache.sh --report-artifacts

# 仅清理 Playwright 测试报告和结果
./scripts/clean-cache.sh --playwright
```

`clean-cache.ps1` 支持的清理目标：

- `-Backend`：后端覆盖率文件、临时目录和 Go 编译/测试缓存
- `-Frontend`：Next.js、Turbo、ESLint、SWC 和前端构建缓存
- `-Logs`：超过 7 天的项目日志
- `-Temp`：`.DS_Store`、`Thumbs.db`、`*.tmp`
- `-ProjectFiles`：运行时配置、Lint 报告、覆盖率和 MCP 快照
- `-GoBuild`：Go 项目缓存目录、编译产物和根目录覆盖率文件
- `-ReportArtifacts`：历史重复报表输出目录（仅 `backend-go/backend-go`，不清理当前 `backend-go/data/reports`）
- `-PackageCache`：项目内 pnpm store
- `-Playwright`：Playwright 报告、测试结果和 MCP 快照
- `-All`：执行以上全部清理项

安全选项：

- `-WhatIf`：仅预览，不实际删除
- `-Force`：跳过确认
- `-Verbose`：输出详细跳过原因和路径信息

## 使用建议

1. 新环境优先运行 `dev-start.ps1 -Setup`。
2. 日常开发优先使用 `dev-start.ps1`。
3. 生产部署优先使用 `prod-start.ps1` 包装 `docker-compose.prod.yml`。
4. 数据库操作在 Windows PowerShell 下使用 `db-manage.ps1`，在 Bash 环境下使用 `db-manage.sh`。
5. 开发、生产和缓存维护在 Bash 环境下分别使用 `dev-start.sh`、`prod-start.sh`、`clean-cache.sh`。
6. 提交前按改动范围运行后端、前端或 E2E 定向测试。
7. 新增脚本时同步更新本文件。
