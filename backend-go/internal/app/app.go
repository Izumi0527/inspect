package app

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/redis/go-redis/v9"
	"go.uber.org/zap"
	"gorm.io/gorm"

	"github.com/your-org/inspect-system/backend-go/internal/alerts"
	"github.com/your-org/inspect-system/backend-go/internal/auth"
	"github.com/your-org/inspect-system/backend-go/internal/config"
	"github.com/your-org/inspect-system/backend-go/internal/dashboard"
	"github.com/your-org/inspect-system/backend-go/internal/db"
	"github.com/your-org/inspect-system/backend-go/internal/devices"
	"github.com/your-org/inspect-system/backend-go/internal/escalation"
	httpserver "github.com/your-org/inspect-system/backend-go/internal/http"
	handlers "github.com/your-org/inspect-system/backend-go/internal/http/handlers"
	"github.com/your-org/inspect-system/backend-go/internal/inspection"
	"github.com/your-org/inspect-system/backend-go/internal/logger"
	"github.com/your-org/inspect-system/backend-go/internal/logs"
	"github.com/your-org/inspect-system/backend-go/internal/monitoring"
	redisstore "github.com/your-org/inspect-system/backend-go/internal/redis"
	"github.com/your-org/inspect-system/backend-go/internal/reports"
	"github.com/your-org/inspect-system/backend-go/internal/scheduler"
	"github.com/your-org/inspect-system/backend-go/internal/secrets"
	"github.com/your-org/inspect-system/backend-go/internal/settings"
	"github.com/your-org/inspect-system/backend-go/internal/snmpmib"
	"github.com/your-org/inspect-system/backend-go/internal/sshutil"
	"github.com/your-org/inspect-system/backend-go/internal/ws"
)

type maintenanceCheckerAdapter struct {
	writer *monitoring.MetricsWriter
}

func (a maintenanceCheckerAdapter) GetActiveMaintenanceMapForDevices(ctx context.Context, now time.Time) (map[int]alerts.MaintenanceWindowInfo, error) {
	if a.writer == nil {
		return nil, nil
	}
	raw, err := a.writer.GetActiveMaintenanceMapForDevices(ctx, now)
	if err != nil {
		return nil, err
	}
	out := make(map[int]alerts.MaintenanceWindowInfo, len(raw))
	for devID, am := range raw {
		out[devID] = alerts.MaintenanceWindowInfo{
			MaintenanceID: am.MaintenanceID,
			Name:          am.Name,
			Mode:          am.Mode,
		}
	}
	return out, nil
}

// wsAuthAdapter 将 auth.Service 适配为 ws.AccessTokenAuthorizer，避免 ws 包直接依赖 internal/auth 造成循环引用。
type wsAuthAdapter struct {
	Service *auth.Service
}

func (a wsAuthAdapter) AuthorizeAccessToken(ctx context.Context, accessToken string) (string, []string, error) {
	if a.Service == nil {
		return "", nil, ws.ErrPermissionResolveFailed
	}

	user, err := a.Service.GetActiveUserFromToken(ctx, accessToken)
	if err != nil {
		if errors.Is(err, auth.ErrUserInactive) {
			return "", nil, ws.ErrUserInactive
		}
		return "", nil, err
	}

	permissions, err := a.Service.GetPermissionsByRole(ctx, user.Role)
	if err != nil {
		return "", nil, ws.ErrPermissionResolveFailed
	}

	return user.ID, permissions, nil
}

type App struct {
	Config       config.Config
	Logger       *zap.Logger
	DB           *gorm.DB
	Redis        *redis.Client
	Echo         *echo.Echo
	Scheduler    *scheduler.Service
	TrapListener *logs.SNMPTrapListener
	Syslog       *logs.SyslogReceiver

	InspectionSchedulerCancel context.CancelFunc
	InspectionSchedulerDone   <-chan struct{}
	StartupTasksCancel        context.CancelFunc
	StartupTasksDone          <-chan struct{}
}

func New() (*App, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, err
	}

	log, err := logger.New(cfg)
	if err != nil {
		return nil, err
	}

	if _, err := snmpmib.DefaultRegistry(); err != nil {
		return nil, fmt.Errorf("load SNMP MIB registry failed: %w", err)
	}

	dbConn, err := db.OpenPostgres(cfg)
	if err != nil {
		return nil, err
	}

	if err := db.Migrate(dbConn, cfg, log); err != nil {
		return nil, err
	}

	// 启动时幂等同步内置巡检模板（华为交换机/路由器等），使内置检查项随版本演进自动加载。
	// 尽力而为：失败仅告警，不阻塞主服务启动。
	if err := inspection.EnsureBuiltinTemplates(context.Background(), dbConn, log); err != nil && log != nil {
		log.Warn("同步内置巡检模板失败（将继续启动）", zap.Error(err))
	}
	if err := monitoring.EnsureBuiltinMonitorTemplates(context.Background(), dbConn, log); err != nil && log != nil {
		log.Warn("同步内置监控方案失败（将继续启动）", zap.Error(err))
	}
	if err := monitoring.AutoBindLegacyDevices(context.Background(), dbConn, log); err != nil && log != nil {
		log.Warn("存量设备自动匹配监控方案失败（将继续启动）", zap.Error(err))
	}
	if err := alerts.EnsureBuiltinAlertRules(context.Background(), dbConn, log); err != nil && log != nil {
		log.Warn("同步内置高危告警规则失败（将继续启动）", zap.Error(err))
	}

	redisClient, err := redisstore.NewClient(cfg)
	if err != nil {
		// 开发/调试环境允许无 Redis 启动：相关功能将自动降级（监控缓存、限流、健康检查等）。
		// 生产环境仍保持“Redis 不可用则启动失败”，避免静默降级造成不可预期行为。
		if cfg.Debug {
			log.Warn("redis_unavailable_continue_without_redis", zap.Error(err))
			redisClient = nil
		} else {
			return nil, err
		}
	}

	wsManager := ws.NewManager()
	authService := auth.NewService(dbConn, cfg, log)
	wsHandler := ws.NewHandlerWithOrigins(wsManager, wsAuthAdapter{Service: authService}, log, cfg.CorsOrigins)
	metricsWriter := monitoring.NewMetricsWriter(dbConn, wsManager, log)

	// 初始化监控数据缓存
	cacheConfig := monitoring.DefaultCacheConfig()
	cacheConfig.Enabled = cfg.MonitoringCacheEnabled
	if cfg.MonitoringCacheTTL > 0 {
		cacheConfig.DevicePerformanceTTL = cfg.MonitoringCacheTTL
		cacheConfig.TemperatureTTL = cfg.MonitoringCacheTTL
		cacheConfig.NetworkTrafficTTL = cfg.MonitoringCacheTTL
	}
	metricsCache := monitoring.NewMetricsCache(redisClient, cacheConfig, log)
	metricsWriter.SetCache(metricsCache)

	monitoringHandler := handlers.MonitoringHandler{
		Writer:          metricsWriter,
		ReportOutputDir: cfg.ReportOutputDir,
	}

	monitoringHandler.Auth = authService
	monitoringHandler.DownloadTokens = handlers.NewReportDownloadTokenStore(redisClient, log)
	monitoringHandler.DownloadTokenTTL = cfg.MonitoringReportDownloadTokenTTL
	monitoringHandler.DownloadTokenMaxUses = cfg.MonitoringReportDownloadTokenMaxUses
	authHandler := handlers.AuthHandler{
		Service: authService,
		Cookie: handlers.CookieConfig{
			Secure:   cfg.CookieSecure,
			SameSite: cfg.CookieSameSiteMode(),
			Domain:   cfg.CookieDomain,
		},
	}

	inspectionService := inspection.NewService(dbConn, log).WithNotifier(wsManager)

	// 初始化设备凭据加密器（CREDENTIAL_ENC_KEY 回退 SECRET_KEY，经 HKDF 派生独立子密钥）。
	// 未配置密钥时：开发模式降级为明文并告警；生产模式拒绝启动（fail-closed）。
	if master := strings.TrimSpace(cfg.CredentialEncKey); master != "" {
		credCipher, cipherErr := secrets.NewCipher(master)
		if cipherErr != nil {
			return nil, fmt.Errorf("初始化设备凭据加密失败: %w", cipherErr)
		}
		devices.SetCredentialCipher(credCipher)
	} else if cfg.Debug {
		log.Warn("未配置 CREDENTIAL_ENC_KEY/SECRET_KEY，设备 CLI 凭据将以明文存储（仅限开发）")
	} else {
		return nil, fmt.Errorf("生产环境必须配置 CREDENTIAL_ENC_KEY 或 SECRET_KEY 以加密设备凭据")
	}

	deviceService := devices.NewService(dbConn, log)
	probeService := devices.NewProbeService(log)
	snmpCollector := devices.NewSNMPCollector(log)
	scanner := devices.NewScanner(dbConn, log, probeService).WithNotifier(wsManager)
	devicesHandler := handlers.DevicesHandler{
		Service:       deviceService,
		Scanner:       scanner,
		Probe:         probeService,
		SNMPCollector: snmpCollector,
		Inspection:    inspectionService,
		Metrics:       metricsWriter,
		HostKeys:      sshutil.NewSSHHostKeyStore(dbConn, log),
		Auth:          authService,
	}

	reportService := reports.NewService(dbConn, log).WithNotifier(wsManager)

	reportHandler := handlers.ReportsHandler{
		Service:   reportService,
		Auth:      authService,
		OutputDir: cfg.ReportsOutputDir,
	}

	// 提前创建 settingsService：inspection/scheduler/alerts 通用依赖
	settingsService := settings.NewService(dbConn, redisClient, cfg, log)

	// 自助改密复用 settings 的改密逻辑（含密码策略、清除强制改密标志、登出会话）。
	authHandler.Settings = settingsService
	// 登录/登出/失败尝试写入审计日志。
	authHandler.Audit = settingsService
	// 报告趋势/统计的日/周/月分桶按业务时区（system.timezone）截断，与筛选边界同一口径。
	reportHandler.Settings = settingsService

	alertService := alerts.NewService(dbConn, log)
	alertService.SetSettings(settingsService)
	monitoringHandler.Alerts = alertService
	alertEvaluator := alerts.NewEvaluator(dbConn, wsManager, settingsService, log)
	alertEvaluator.SetMaintenanceChecker(maintenanceCheckerAdapter{writer: metricsWriter})
	alertsHandler := handlers.AlertsHandler{
		Service:  alertService,
		Auth:     authService,
		WS:       wsManager,
		Settings: settingsService,
	}

	escalationService := escalation.NewService(dbConn, log)
	escalationHandler := handlers.EscalationHandler{
		Service: escalationService,
		Auth:    authService,
	}

	inspectionHandler := handlers.InspectionHandler{
		Service:         inspectionService,
		Reports:         reportService,
		Auth:            authService,
		Settings:        settingsService,
		DeviceService:   deviceService,
		ProbeService:    probeService,
		SNMPCollector:   snmpCollector,
		HostKeys:        sshutil.NewSSHHostKeyStore(dbConn, log),
		WS:              wsManager,
		Logger:          log,
		ReportOutputDir: cfg.ReportsOutputDir,
	}

	inspectionSchedulerCtx, inspectionSchedulerCancel := context.WithCancel(context.Background())
	inspectionSchedulerDone := inspectionHandler.StartStrategyScheduler(inspectionSchedulerCtx)

	settingsHandler := handlers.SettingsHandler{
		Service: settingsService,
		Auth:    authService,
	}

	logsService := logs.NewService(dbConn, log)
	logsService.SetLocalIPs(cfg.LocalIPAddresses)
	logsService.SetSettings(settingsService)

	// 创建 Trap 告警桥接器（scheduler 和 trapListener 都需要）
	trapAlertBridge := alerts.NewTrapAlertBridge(dbConn, wsManager, log)

	// Syslog 告警桥接器（用于日志级别联动告警 + 风暴保护）
	syslogAlertBridge := alerts.NewSyslogAlertBridge(dbConn, redisClient, wsManager, log)

	// SSH 主机密钥指纹变化告警桥：注入为进程级通知器后，全部 SSH 连接点
	// （日志采集/连接测试/配置备份/巡检）的 TOFU 校验失败都会产生告警，
	// 重置指纹记录时自动解除。
	sshutil.SetHostKeyAlertNotifier(alerts.NewSSHHostKeyAlertBridge(dbConn, wsManager, log))

	schedulerService := scheduler.NewService(
		dbConn,
		log,
		deviceService,
		probeService,
		scanner,
		snmpCollector,
		metricsWriter,
		redisClient,
		settingsService,
		reportService,
		cfg.ReportsOutputDir,
		alertEvaluator,
		trapAlertBridge,
		logsService,
	)
	if err := schedulerService.Start(); err != nil {
		// 提前返回前停止巡检策略调度器，避免 context/goroutine 泄漏（go vet lostcancel）
		inspectionSchedulerCancel()
		return nil, err
	}
	schedulerHandler := handlers.SchedulerHandler{
		Service: schedulerService,
		Auth:    authService,
	}

	dashboardService := dashboard.NewService(dbConn, alertService, metricsWriter, schedulerService, redisClient, log)
	dashboardHandler := handlers.DashboardHandler{
		Service: dashboardService,
		Auth:    authService,
	}

	syslogReceiver := logs.NewSyslogReceiver(logsService, log)
	syslogReceiver.SetAlertCreator(syslogAlertBridge)

	// 启动时从系统设置中加载 syslog 配置并尽力应用（失败不阻塞主服务启动）。
	{
		syslogCfg := readSyslogConfigFromSettings(context.Background(), settingsService)
		if _, err := syslogReceiver.Apply(context.Background(), syslogCfg); err != nil && log != nil {
			log.Warn("Syslog配置应用失败（将继续启动主服务）", zap.Error(err))
		}
	}

	logsHandler := handlers.LogsHandler{
		Service:  logsService,
		Auth:     authService,
		Settings: settingsService,
		Syslog:   syslogReceiver,
		Logger:   log,
	}
	knowledgeHandler := handlers.KnowledgeHandler{
		Auth: authService,
	}
	trapListener := logs.NewSNMPTrapListener(logsService, log, cfg.SnmpTrapAddress(), cfg.SnmpTrapEnabled)
	trapListener.SetAlertCreator(trapAlertBridge)

	if err := trapListener.Start(); err != nil {
		// 提前返回前停止巡检策略调度器，避免 context/goroutine 泄漏（go vet lostcancel）
		inspectionSchedulerCancel()
		return nil, err
	}

	server := httpserver.NewServer(
		cfg,
		log,
		wsHandler,
		&authHandler,
		&monitoringHandler,
		&alertsHandler,
		&escalationHandler,
		&devicesHandler,
		&schedulerHandler,
		&reportHandler,
		&inspectionHandler,
		&settingsHandler,
		&dashboardHandler,
		&logsHandler,
		&knowledgeHandler,
	)

	startupTasksCtx, startupTasksCancel := context.WithCancel(context.Background())
	startupTasksDone := startStartupMaintenanceTasks(
		startupTasksCtx,
		log,
		inspectionService,
		reportService,
		deviceService,
		settingsService,
	)

	return &App{
		Config:                    cfg,
		Logger:                    log,
		DB:                        dbConn,
		Redis:                     redisClient,
		Echo:                      server,
		Scheduler:                 schedulerService,
		TrapListener:              trapListener,
		Syslog:                    syslogReceiver,
		InspectionSchedulerCancel: inspectionSchedulerCancel,
		InspectionSchedulerDone:   inspectionSchedulerDone,
		StartupTasksCancel:        startupTasksCancel,
		StartupTasksDone:          startupTasksDone,
	}, nil
}

// startStartupMaintenanceTasks 在独立后台协程中串行执行幂等的历史数据回填与残留清理，
// 避免扫描 TimescaleDB 压缩 hypertable 等耗时操作阻塞 HTTP 监听端口与 /health 健康检查。
func startStartupMaintenanceTasks(
	ctx context.Context,
	log *zap.Logger,
	inspectionService *inspection.Service,
	reportService *reports.Service,
	deviceService *devices.Service,
	settingsService *settings.Service,
) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		if ctx.Err() != nil {
			return
		}
		if backfilled, err := inspectionService.BackfillLegacyBatchIDs(ctx); err != nil {
			if ctx.Err() == nil && log != nil {
				log.Warn("巡检执行批次历史数据回填失败，执行历史将按查询时归并兜底", zap.Error(err))
			}
		} else if backfilled > 0 && log != nil {
			log.Info("已为历史巡检记录回填执行批次标识", zap.Int64("rows", backfilled))
		}
		if ctx.Err() != nil {
			return
		}
		if backfilled, err := reportService.BackfillInspectionReportDeviceIDs(ctx); err != nil {
			if ctx.Err() == nil && log != nil {
				log.Warn("巡检报告设备范围历史数据回填失败，报表列表将不展示这些报告的设备数", zap.Error(err))
			}
		} else if backfilled > 0 && log != nil {
			log.Info("已为历史巡检报告回填设备范围", zap.Int64("rows", backfilled))
		}
		if ctx.Err() != nil {
			return
		}
		if snapshotted, err := deviceService.BackfillInspectionDeviceSnapshots(ctx); err != nil {
			if ctx.Err() == nil && log != nil {
				log.Warn("历史巡检设备快照回填失败", zap.Error(err))
			}
		} else if snapshotted > 0 && log != nil {
			log.Info("已为历史巡检回填设备快照", zap.Int64("rows", snapshotted))
		}
		if ctx.Err() != nil {
			return
		}
		if pruned, err := deviceService.PruneDeletedDevicesFromStrategies(ctx); err != nil {
			if ctx.Err() == nil && log != nil {
				log.Warn("清理巡检策略中已删除设备的引用失败", zap.Error(err))
			}
		} else if pruned > 0 && log != nil {
			log.Info("已清理巡检策略中已删除设备的引用", zap.Int64("strategies", pruned))
		}
		if ctx.Err() != nil {
			return
		}
		purgeStartedAt := time.Now()
		if purged, err := deviceService.PurgeOrphanMonitoringData(ctx); err != nil {
			if ctx.Err() == nil && log != nil {
				log.Warn("清理已删除设备残留的监控数据失败", zap.Error(err), zap.Duration("elapsed", time.Since(purgeStartedAt)))
			}
		} else if purged > 0 && log != nil {
			log.Info("已清理已删除设备残留的监控数据", zap.Int64("devices", purged), zap.Duration("elapsed", time.Since(purgeStartedAt)))
		}
		if ctx.Err() != nil {
			return
		}
		if removed, err := settingsService.PurgeLegacySecuritySettings(ctx); err != nil {
			if ctx.Err() == nil && log != nil {
				log.Warn("清理遗留安全策略配置失败", zap.Error(err))
			}
		} else if removed > 0 && log != nil {
			log.Info("已清理遗留安全策略配置行", zap.Int64("rows", removed))
		}
	}()
	return done
}

func (a *App) Start() error {
	host, port, err := normalizeHostPort(a.Config.ServerHost, a.Config.ServerPort)
	if err != nil {
		return err
	}
	listener, resolvedAddr, err := a.openHTTPListener(host, port)
	if err != nil {
		return err
	}

	resolvedHost, resolvedPort := splitHostPort(resolvedAddr, host, port)
	a.Config.ServerHost = resolvedHost
	a.Config.ServerPort = resolvedPort

	if a.Logger != nil {
		// 打印启动横幅
		env := "production"
		if a.Config.Debug {
			env = "development"
		}
		logger.PrintBanner(a.Config.AppVersion, env)
		logger.PrintStartupInfo(a.Logger, a.Config.ServerPort, env)
	}

	a.Echo.Listener = listener
	return a.Echo.Start(resolvedAddr)
}

func (a *App) Shutdown(ctx context.Context) error {
	shutdownCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	if a.Logger != nil {
		logger.PrintShutdownInfo(a.Logger)
	}

	if err := a.Echo.Shutdown(shutdownCtx); err != nil {
		return err
	}

	if a.Redis != nil {
		_ = a.Redis.Close()
	}
	if a.Scheduler != nil {
		_ = a.Scheduler.Stop(shutdownCtx)
	}
	if a.TrapListener != nil {
		_ = a.TrapListener.Stop(shutdownCtx)
	}
	if a.Syslog != nil {
		_ = a.Syslog.Stop(shutdownCtx)
	}
	if a.InspectionSchedulerCancel != nil {
		a.InspectionSchedulerCancel()
	}
	if a.StartupTasksCancel != nil {
		a.StartupTasksCancel()
	}
	if a.InspectionSchedulerDone != nil {
		select {
		case <-a.InspectionSchedulerDone:
		case <-shutdownCtx.Done():
			return shutdownCtx.Err()
		}
	}
	if a.StartupTasksDone != nil {
		select {
		case <-a.StartupTasksDone:
		case <-shutdownCtx.Done():
			return shutdownCtx.Err()
		}
	}

	if a.DB != nil {
		if sqlDB, err := a.DB.DB(); err == nil {
			_ = sqlDB.Close()
		}
	}

	if a.Logger != nil {
		_ = a.Logger.Sync()
	}

	return nil
}

func normalizeHostPort(host string, port int) (string, int, error) {
	trimmedHost := strings.TrimSpace(host)
	if trimmedHost == "" {
		trimmedHost = "0.0.0.0"
	}
	if port <= 0 || port > 65535 {
		return "", 0, fmt.Errorf("SERVER_PORT 未配置或非法: %d", port)
	}
	return trimmedHost, port, nil
}

func splitHostPort(address, fallbackHost string, fallbackPort int) (string, int) {
	host, portStr, err := net.SplitHostPort(strings.TrimSpace(address))
	if err != nil {
		return fallbackHost, fallbackPort
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port <= 0 {
		return host, fallbackPort
	}
	return host, port
}

func (a *App) openHTTPListener(host string, port int) (net.Listener, string, error) {
	addr := fmt.Sprintf("%s:%d", host, port)
	listener, err := net.Listen("tcp", addr)
	if err == nil {
		return listener, listener.Addr().String(), nil
	}

	// 开发环境降级：当端口被系统保留（Windows excluded port range）或被占用时，自动选择可用端口继续启动。
	if !a.Config.Debug || !shouldFallbackListenError(err) {
		return nil, "", err
	}

	if a.Logger != nil {
		a.Logger.Warn("http_listen_failed_try_fallback_port",
			zap.String("addr", addr),
			zap.Error(err),
		)
	}

	const maxAttempts = 200
	for i := 1; i <= maxAttempts; i++ {
		candidate := port + i
		if candidate > 65535 {
			break
		}
		candidateAddr := fmt.Sprintf("%s:%d", host, candidate)
		l, listenErr := net.Listen("tcp", candidateAddr)
		if listenErr != nil {
			continue
		}

		if a.Logger != nil {
			a.Logger.Warn("http_listen_fallback_port_selected",
				zap.Int("port", candidate),
				zap.String("addr", candidateAddr),
				zap.String("hint", "请同步更新前端 NEXT_PUBLIC_API_URL / NEXT_PUBLIC_WS_URL，或在 .env 中设置 SERVER_PORT"),
			)
		}

		return l, l.Addr().String(), nil
	}

	return nil, "", err
}

func shouldFallbackListenError(err error) bool {
	// address already in use（跨平台）
	if errors.Is(err, syscall.EADDRINUSE) {
		return true
	}
	// permission denied（跨平台）
	if errors.Is(err, syscall.EACCES) {
		return true
	}

	// Windows: WSAEACCES(10013) / WSAEADDRINUSE(10048) 常见于 excluded port range 或端口占用。
	var opErr *net.OpError
	if errors.As(err, &opErr) {
		var sysErr *os.SyscallError
		if errors.As(opErr.Err, &sysErr) {
			if errno, ok := sysErr.Err.(syscall.Errno); ok {
				if int(errno) == 10013 || int(errno) == 10048 {
					return true
				}
			}
		}
	}

	lower := strings.ToLower(err.Error())
	if strings.Contains(lower, "access permissions") {
		return true
	}
	if strings.Contains(lower, "permission denied") {
		return true
	}
	if strings.Contains(lower, "address already in use") {
		return true
	}
	if strings.Contains(lower, "only one usage of each socket address") {
		return true
	}
	return false
}

type syslogSettingGetter interface {
	GetSetting(ctx context.Context, key string) (*settings.SettingItem, error)
}

func readSyslogConfigFromSettings(ctx context.Context, getter syslogSettingGetter) logs.SyslogConfig {
	// 默认值（与 handler/前端展示保持一致）。
	cfg := logs.SyslogConfig{
		Enabled:               false,
		Protocol:              "both",
		Host:                  "0.0.0.0",
		Port:                  5514,
		MaxMessageBytes:       8192,
		AlertsEnabled:         true,
		AlertsMaxNewPerMinute: 30,
	}
	if getter == nil {
		return cfg
	}

	readString := func(key string) (string, bool) {
		item, err := getter.GetSetting(ctx, key)
		if err != nil || item == nil {
			return "", false
		}
		switch v := item.Value.(type) {
		case string:
			return v, true
		default:
			return fmt.Sprint(v), true
		}
	}
	readBool := func(key string) (bool, bool) {
		item, err := getter.GetSetting(ctx, key)
		if err != nil || item == nil {
			return false, false
		}
		switch v := item.Value.(type) {
		case bool:
			return v, true
		case string:
			trimmed := strings.ToLower(strings.TrimSpace(v))
			if trimmed == "true" {
				return true, true
			}
			if trimmed == "false" {
				return false, true
			}
			return false, false
		case int:
			return v != 0, true
		case int64:
			return v != 0, true
		case float64:
			return v != 0, true
		default:
			return false, false
		}
	}
	readInt := func(key string) (int, bool) {
		item, err := getter.GetSetting(ctx, key)
		if err != nil || item == nil {
			return 0, false
		}
		switch v := item.Value.(type) {
		case int:
			return v, true
		case int64:
			return int(v), true
		case float64:
			return int(v), true
		case string:
			parsed, err := strconv.Atoi(strings.TrimSpace(v))
			if err == nil {
				return parsed, true
			}
			return 0, false
		default:
			return 0, false
		}
	}

	if v, ok := readBool("logs.syslog.enabled"); ok {
		cfg.Enabled = v
	}
	if v, ok := readString("logs.syslog.protocol"); ok {
		value := strings.ToLower(strings.TrimSpace(v))
		if value == "udp" || value == "tcp" || value == "both" {
			cfg.Protocol = value
		}
	}
	if v, ok := readString("logs.syslog.host"); ok {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			cfg.Host = trimmed
		}
	}
	if v, ok := readInt("logs.syslog.port"); ok {
		if v > 0 && v <= 65535 {
			cfg.Port = v
		}
	}
	if v, ok := readInt("logs.syslog.max_message_bytes"); ok {
		if v >= 256 && v <= 1024*1024 {
			cfg.MaxMessageBytes = v
		}
	}
	if v, ok := readBool("logs.syslog.alerts.enabled"); ok {
		cfg.AlertsEnabled = v
	}
	if v, ok := readInt("logs.syslog.alerts.max_new_per_minute"); ok {
		if v >= 0 && v <= 10000 {
			cfg.AlertsMaxNewPerMinute = v
		}
	}

	return cfg
}
