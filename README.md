# 企业级网络设备巡检系统

管理网络设备、执行巡检策略、采集监控指标、处理告警、查看日志并生成报表。后端为 Go，前端为 Next.js，数据库使用 PostgreSQL + TimescaleDB，缓存使用 Redis。

- **设备与巡检**：支持交换机、路由器、防火墙、服务器等设备台账、网段扫描探测（ICMP / SNMP / SSH & Telnet CLI 连通性与 SSH 主机密钥 TOFU 指纹校验）与统一批量操作；内置按设备类型划分的巡检模板与 Cron 定时策略配置，提供批次执行记录、设备身份快照与结果明细。
- **监控、拓扑与告警**：设备状态、CPU/内存/温度/磁盘/接口带宽等时序性能指标、流量分析与基于 SNMP LLDP 的网络拓扑自动发现；支持阈值告警、Syslog 风暴抑制告警、SNMP Trap 告警、SSH 指纹变更告警及多级告警升级策略。
- **报表与日志**：支持巡检报告（含多设备书签与目录页）、趋势分析报告与监控报表的 PDF / Excel / Word 导出；集成系统日志、设备 CLI 采集日志、Syslog（TCP/UDP 5514）接收器与 SNMP Trap 监听器。
- **系统管理与外观**：用户、角色（RBAC）、安全策略（首次登录强制改密、密码复杂度与历史策略、IP 白名单、CSRF 防护、设备凭据 HKDF 加密）、操作审计、通知、备份与系统配置；支持多主题皮肤（精密仪器、经典、浅色玻璃拟态）切换。

## 技术概览

| 部分 | 当前技术 |
|------|----------|
| 前端 | Next.js 15、React 19、TypeScript 5.7、TanStack Query v5、Zustand、Tailwind CSS v4、Visx / D3 |
| 后端 | Go 1.23、Echo v4、GORM、gosnmp、Zap、JWT、WebSocket、robfig/cron |
| 数据库 | PostgreSQL 16、TimescaleDB 2.15.3 |
| 缓存 | Redis 7 |
| 报表 | PDF（内嵌 Noto Sans SC 中文字体）、Excel、Word 文件导出 |

## 快速使用指南（业务流程）

部署或启动系统后，可按以下流程完成日常巡检与监控接入：

1. **登录与安全初始化**：使用初始管理员账号（默认 `admin` / `admin123`）登录系统，首次登录按安全策略提示完成密码修改。
2. **添加或扫描设备（`设备管理`）**：支持单台录入、Excel 模板批量导入或网段自动扫描发现设备；配置 SNMP（v2c/v3）及 SSH/Telnet CLI 凭据，可通过「连接测试」验证可达性并自动记录 SSH 主机密钥指纹（TOFU）。
3. **配置与执行巡检（`巡检中心`）**：系统已内置交换机、路由器、防火墙、服务器四类标准模板（支持自定义扩展检查项）；可创建即时巡检任务，或配置 Cron 定时巡检策略，实时查看批次进度与单设备巡检结果明细。
4. **监控、拓扑与日志告警（`总览` / `监控中心` / `日志中心` / `告警中心`）**：在总览页查看全局健康态势与 LLDP 自动拓扑；在监控中心查看设备性能与接口流量趋势；在「系统设置 → 日志设置」开启 Syslog / SNMP Trap 接收后，实时汇聚设备日志并触发联动告警。
5. **报告导出与系统运维（`报表中心` / `系统设置`）**：按巡检批次或时间范围生成巡检报告、趋势分析报告并导出为 PDF / Excel / Word；在系统设置中管理 RBAC 角色权限、安全策略、审计日志与数据库备份。

## 生产部署（Ubuntu）

在干净的 Ubuntu Server LTS 上，使用单文件自包含安装器 [`scripts/inspect-installer.sh`](scripts/inspect-installer.sh) 直接拉取 GitHub 预编译 Release，零源码编译完成原生部署（PostgreSQL 16 + Redis + 后端 + 前端 + Nginx）：

```bash
# 推荐：先取回脚本审阅再执行
curl -fsSL --connect-timeout 15 --max-time 60 https://raw.githubusercontent.com/Izumi0527/inspect/main/scripts/inspect-installer.sh -o inspect-installer.sh
# 国内加速备用：
# curl -fsSL --connect-timeout 15 --max-time 60 https://ghfast.top/https://raw.githubusercontent.com/Izumi0527/inspect/main/scripts/inspect-installer.sh -o inspect-installer.sh
less inspect-installer.sh
sudo bash inspect-installer.sh --domain inspect.example.com
```

生产环境建议锁定版本，避免装到预期之外的版本。通过 `--version` 指定发布 tag（如 `v1.1.38`），默认拉取 `latest` Release；国内网络默认通过 `https://ghfast.top/` 加速，可通过 `--gh-proxy ''` 直连 GitHub：

```bash
# 锁定到指定 Release 版本并跳过交互确认（指定 --version 可跳过 GitHub API 查询）
curl -fsSL --connect-timeout 15 --max-time 60 https://raw.githubusercontent.com/Izumi0527/inspect/refs/tags/v1.1.38/scripts/inspect-installer.sh \
  | sudo bash -s -- --domain inspect.example.com --version v1.1.38 --yes

# 国内镜像加速拉取脚本并锁定版本：
curl -fsSL --connect-timeout 15 --max-time 60 https://ghfast.top/https://raw.githubusercontent.com/Izumi0527/inspect/refs/tags/v1.1.38/scripts/inspect-installer.sh \
  | sudo bash -s -- --domain inspect.example.com --version v1.1.38 --yes
```

- `inspect-installer.sh` 为单文件自包含脚本（`--mode auto` 自动识别首次安装或原地升级），常用参数：`--domain`、`--version`、`--gh-proxy`、`--keep-releases`、`--keep-backups`、`--data-dir`、`--pg-data-disk`、`--skip-firewall`、`--dry-run`、`--yes`。
- 首次安装支持**数据盘自动探测与 `--data-dir`**：未传 `--data-dir` / `--pg-data-disk` 时自动探测已挂载的独立可写数据盘（优先 `/data`；若宿主机 `/var/lib/postgresql` 或目标 `postgresql` 目录已存在非空数据则安全跳过），交互模式提示 `[Y/n]` 确认、`--yes` 模式自动启用（将数据库/备份/报告/日志绑定挂载至该目录）；也可显式传 `--data-dir /data` 指定目录，或传 `--data-dir none`（或 `off`）禁用自动探测并留在系统盘。
- 首次执行前建议加 `--dry-run` 预演，不产生任何变更；CI 或 `curl | bash` 等无终端场景必须显式加 `--yes`。
- 卸载：`sudo ./scripts/uninstall.sh` 停服务并保留数据库与备份，`--purge-data` 才彻底删除
  （需二次键入 DELETE 确认）。
- 日志中心会识别设备日志里本系统自己的 SSH 登录记录并默认隐藏，本机 IP 自动探测；
  Docker bridge 等 NAT 部署需在后端环境变量 `LOCAL_IP_ADDRESSES` 填写设备看到的宿主机 IP。
  设备侧开启 Syslog / Trap 推送后（命令见"系统设置 → 日志设置"），定时任务不再登录设备读取 trapbuffer。

### 无域名部署（仅 IP）

`--domain` 同样接受 IP：

```bash
sudo bash inspect-installer.sh --domain 192.168.1.100 --yes
```

- 必须填客户端实际可达的地址，不能填 `127.0.0.1`。
- 预编译 Release 前端使用相对路径访问同源 `/api/v1`；若服务器更换 IP，需同步更新 `/opt/inspect/config/.env` 中的 `CORS_ORIGINS` / `ALLOWED_HOSTS` 及 Nginx 站点与自签证书 SAN，建议为服务器配置静态 IP。

### 消除浏览器证书警告

脚本签发的自签证书已包含 `subjectAltName`（覆盖目标主机、`127.0.0.1` 与 `localhost`），但自签
证书不在系统信任链内，客户端仍需导入一次，否则每次访问都提示「不安全」：

```bash
# 1. 在客户端机器取回证书
scp root@192.168.1.100:/etc/nginx/ssl/inspect.crt .

# 2. 导入系统信任库（按客户端系统三选一）
certutil -addstore -f Root inspect.crt                       # Windows，管理员 PowerShell
sudo security add-trusted-cert -d -r trustRoot \
  -k /Library/Keychains/System.keychain inspect.crt          # macOS
sudo cp inspect.crt /usr/local/share/ca-certificates/ \
  && sudo update-ca-certificates                             # Ubuntu
```

Firefox 使用独立证书库，需在 `设置 → 隐私与安全 → 证书 → 查看证书 → 颁发机构` 中导入。导入后
重启浏览器生效；部署结束时脚本也会打印同样的指引。

若已持有受信任 CA 签发的证书，在部署前放到 `/etc/nginx/ssl/inspect.crt` 与 `inspect.key`，
脚本检测到其 SAN 已覆盖目标主机便会保留不动。

### 版本升级（已部署环境）

已部署机器同样使用 [`scripts/inspect-installer.sh`](scripts/inspect-installer.sh) 原地升级（检测到 `/opt/inspect/config/.env` 存在时自动进入升级模式，也可显式 `--mode upgrade`）：

```bash
curl -fsSL --connect-timeout 15 --max-time 60 https://raw.githubusercontent.com/Izumi0527/inspect/main/scripts/inspect-installer.sh \
  | sudo bash -s -- --yes                                # 升级到最新 Release
# 国内镜像加速拉取脚本并升级到最新 Release：
curl -fsSL --connect-timeout 15 --max-time 60 https://ghfast.top/https://raw.githubusercontent.com/Izumi0527/inspect/main/scripts/inspect-installer.sh \
  | sudo bash -s -- --yes
sudo bash inspect-installer.sh --version v1.1.38 --yes   # 锁定到指定 Release 版本
sudo bash inspect-installer.sh --dry-run                 # 仅打印将执行的操作，不产生任何变更
sudo bash inspect-installer.sh --force --yes             # 目标与当前一致时仍强制重新下载覆盖
sudo bash inspect-installer.sh --keep-releases 3 --yes   # 升级成功后保留最近 3 个历史版本（默认 2）
```

升级流程：探测当前版本与目标 Release → 下载并校验 sha256 → 升级前 `pg_dump` 备份 → 解压到 `/opt/inspect/releases/<version>` →
原子切换 `/opt/inspect/current` 软链 → 校验后端 `CAP_NET_RAW` 能力 → 重启服务 → **以 `/health` 返回的 version 是否等于目标版本作为升级成功依据** → 清理过期历史版本。
后端健康检查或版本断言失败时自动将 `/opt/inspect/current` 软链切回上一版本并恢复服务。

- 版本号权威源为仓库根 `VERSION` 文件：发布新版本时先更新该文件并提交，打 `v*` tag 后由 `.github/workflows/release.yml` 构建双架构预编译 Release 产物（经 ldflags 注入后端 `/health`、经 `NEXT_PUBLIC_APP_VERSION` 注入前端）。
- 升级前自动执行 `pg_dump` 备份到 `/opt/inspect/backups/postgres/`（`--skip-backup` 可跳过，
  不建议在生产环境使用），升级成功后默认保留最近 3 份升级前快照（可通过 `--keep-backups <N>` 调整）；每日定时备份默认保留 7 天；数据库结构变更由后端启动迁移自动完成。
- 历史版本目录位于 `/opt/inspect/releases/<version>`，默认保留当前版本及最近 2 个历史版本（可通过 `--keep-releases <N>` 调整）；`/opt/inspect/config`、`/opt/inspect/data` 等配置与运行时数据目录不受影响。
- 本地开发环境更新代码只需 `git pull` 后重启前后端服务。
- 设备探测排障：页面上探测结果会直接附带失败原因；后端在 `LOG_LEVEL=debug` 下会记录每次探测的
  ICMP/SNMP 结论与耗时（`/opt/inspect/logs/backend/app.log`），ping 无法执行会以 WARN 浮出。
  「手工 ping 正常但探测判离线」先查 `systemctl show inspect-backend -p AmbientCapabilities`
  是否含 `cap_net_raw`。

### Windows 安装包

项目支持生成 Inno Setup `.exe` 安装包（通过 `.\scripts\build-installer.ps1` 构建），安装后自动准备 `config/.env`、创建运行目录、启动
Docker 数据库服务、等待后端迁移完成，并初始化默认管理员、角色权限与业务种子数据。
详见 [installer/README.md](installer/README.md)。

## 本地开发

### 1. 准备环境

```powershell
if (-not (Test-Path ".env")) { Copy-Item ".env.example" ".env" }
```

| 服务 | 开发端口 |
|------|------|
| 前端 | `http://localhost:13000` |
| 后端 | `http://127.0.0.1:18080` |
| PostgreSQL | `localhost:15500` |
| Redis | `localhost:16380` |

### 2. 启动

```powershell
.\scripts\dev-start.ps1 -Diagnose          # 环境诊断
.\scripts\dev-start.ps1 -Setup             # 初始化（配置、数据库、依赖）
.\scripts\dev-start.ps1 -Services all -Wait # 启动全部服务
```

```bash
./scripts/dev-start.sh --diagnose
./scripts/dev-start.sh --setup
./scripts/dev-start.sh --services all --wait
```

`-Services` 可单独指定 `database` / `backend` / `frontend`。数据库单独操作用
`.\scripts\db-manage.ps1 start|status|init|seed-admin`。脚本不可用时的手动启动步骤见
[scripts/README.md](scripts/README.md)。

### 3. 登录账号

开发环境默认管理员为 `admin` / `admin123`。账号不存在时执行 `.\scripts\db-manage.ps1 seed-admin`。

> 安全提示：使用默认口令初始化的管理员**首次登录会被强制要求修改密码**，改密前无法访问业务
> 接口。生产环境请在安装时设置强口令。

### 4. 测试与质量校验

统一入口，覆盖后端 `go build` + 单测（含 `tests/backend-go` 外置模块）、前端 `tsc` 类型检查 + Jest 单测、安装包与部署脚本回归：

```powershell
.\scripts\test.ps1                          # 全量（backend + frontend + installer + deploy）
.\scripts\test.ps1 -Scope backend           # all | backend | frontend | installer | deploy
.\scripts\test.ps1 -Package ./internal/devices/...  # 后端单包 TDD 快速反馈
.\scripts\test.ps1 -TestPath tests/frontend/devices # 前端定向 Jest 快速反馈
```

```bash
./scripts/test.sh --scope frontend
./scripts/test.sh --skip-build --skip-type-check
```

## 关键配置

本地开发使用根目录 `.env`：

```env
SERVER_HOST=127.0.0.1
SERVER_PORT=18080

NEXT_PUBLIC_API_URL=http://127.0.0.1:18080
NEXT_PUBLIC_WS_URL=ws://127.0.0.1:18080

DATABASE_URL=postgresql://inspect_dev:dev_password_2024@localhost:15500/inspect_system_dev
REDIS_URL=redis://:dev_redis_2024@127.0.0.1:16380/0
```

> 后端端口变更时，`SERVER_PORT`、`NEXT_PUBLIC_API_URL`、`NEXT_PUBLIC_WS_URL` **三项必须同步
> 修改并重启前后端**。Windows 上若端口被系统 TCP 排除范围保留，改用 `18080` 或其他可用端口。

## 常见入口

| 入口 | 地址 |
|------|------|
| 前端页面 | `http://localhost:13000` |
| 在线文档 | `http://localhost:13000/docs` |
| 后端健康检查 | `http://127.0.0.1:18080/health` |
| API 根路径 | `http://127.0.0.1:18080/api/v1` |
| WebSocket | `ws://127.0.0.1:18080/api/v1/ws/:user_id` |

## 更多文档

- [脚本总览](scripts/README.md)：所有脚本的完整参数与示例（部署、开发、数据库、测试、清理）。
- [项目详细架构文档](docs/PROJECT_ARCHITECTURE.md)
- [后端说明](backend-go/README.md) ｜ [安装包说明](installer/README.md)

常用脚本速查：

| 脚本 | 用途 |
|------|------|
| `inspect-installer.sh` / `uninstall.sh` | Ubuntu 生产环境一键安装、原地升级（预编译 Release，失败自动回滚）与卸载（原生，无 Docker） |
| `prod-start.*` | 生产环境 Docker Compose 启动、停止、状态与日志 |
| `dev-start.*` / `db-manage.*` | 开发环境启动、数据库管理 |
| `test.*` / `clean-cache.*` | 测试质量校验（含 `--scope e2e` / `-Scope e2e` Playwright 端到端测试）、清理缓存与运行时数据 |
| `build-installer.ps1` | 构建 Windows Inno Setup 安装包（Linux Release 产物由 `.github/workflows/release.yml` 统一构建） |

## 注意事项

- 生产环境必须替换 `.env.example` 中的默认密钥、数据库密码和 Redis 密码。
- `data/`、`logs/`、`backend-go/data/` 是运行时目录，不提交到 Git；报表导出写入 `data/reports`。
- 权限最终以后端校验为准，前端隐藏入口只用于改善体验。

## Star History

<div align="center">

**🌟 如果这个项目对你有帮助，请给个 Star 支持一下！**

[![Star History Chart](https://api.star-history.com/svg?repos=Izumi0527/inspect&type=Date)](https://star-history.com/#Izumi0527/inspect&Date)

Made with ❤️ by Izumi0527

**项目版本**: v1.1.38 | **API版本**: v1.1.38 | **最后更新**: 2026-12-05

版本号权威源为仓库根 `VERSION` 文件

</div>
