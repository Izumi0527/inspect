package http

import (
	"strings"

	"github.com/labstack/echo/v4"
	echomw "github.com/labstack/echo/v4/middleware"
	"go.uber.org/zap"

	"github.com/your-org/inspect-system/backend-go/internal/authcookie"
	"github.com/your-org/inspect-system/backend-go/internal/config"
	handlers "github.com/your-org/inspect-system/backend-go/internal/http/handlers"
	mw "github.com/your-org/inspect-system/backend-go/internal/http/middleware"
	"github.com/your-org/inspect-system/backend-go/internal/ws"
)

const (
	headerPermittedCrossDomainPolicies = "X-Permitted-Cross-Domain-Policies"
	permittedCrossDomainPoliciesNone   = "none"
	headerDownloadOptions              = "X-Download-Options"
	downloadOptionsNoOpen              = "noopen"
	headerContentSecurityPolicy        = "Content-Security-Policy"
	apiContentSecurityPolicy           = "default-src 'none'; object-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'self'"
)

func NewServer(
	cfg config.Config,
	logger *zap.Logger,
	wsHandler *ws.Handler,
	authHandler *handlers.AuthHandler,
	monitoringHandler *handlers.MonitoringHandler,
	alertsHandler *handlers.AlertsHandler,
	escalationHandler *handlers.EscalationHandler,
	devicesHandler *handlers.DevicesHandler,
	schedulerHandler *handlers.SchedulerHandler,
	reportsHandler *handlers.ReportsHandler,
	inspectionHandler *handlers.InspectionHandler,
	settingsHandler *handlers.SettingsHandler,
	dashboardHandler *handlers.DashboardHandler,
	logsHandler *handlers.LogsHandler,
	knowledgeHandler ...*handlers.KnowledgeHandler,
) *echo.Echo {
	e := echo.New()
	e.HideBanner = true

	// 来源 IP 提取：仅当直连对端是本机回环（同机 nginx 反代）时才信任 X-Real-IP，
	// 其余情况一律取 TCP 对端地址。默认实现会无条件相信 X-Forwarded-For，
	// 会让 IP 白名单、审计日志与登录 IP 被任意请求头伪造。
	e.IPExtractor = echo.ExtractIPFromRealIPHeader(echo.TrustLinkLocal(false), echo.TrustPrivateNet(false))

	// 使用带日志的错误处理器
	if logger != nil {
		e.HTTPErrorHandler = mw.ErrorHandlerWithLogger(logger)
	} else {
		e.HTTPErrorHandler = mw.ErrorHandler
	}

	e.Pre(responseSecurityHeaders())
	e.Use(echomw.Recover())
	e.Use(mw.RequestTracking)

	if logger != nil {
		e.Use(mw.RequestLogger(logger))
	}

	e.Use(echomw.CORSWithConfig(echomw.CORSConfig{
		AllowOrigins: cfg.CorsOrigins,
		AllowMethods: []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"},
		// 显式放行认证与 JSON 请求所需请求头，避免浏览器对 Authorization+通配符组合发出弃用告警。
		AllowHeaders:     []string{"Authorization", "Content-Type", "Accept", "Origin", "X-Requested-With", "X-Request-ID", authcookie.CSRFHeader},
		AllowCredentials: true,
	}))
	e.Use(responseCompression())

	handlers.HealthHandler{Version: cfg.AppVersion}.Register(e)

	api := e.Group("/api/v1")
	// 限制请求体大小，避免批量接口/读取 raw body 被超大 payload 拖垮
	api.Use(echomw.BodyLimit("10M"))
	// IP 白名单（安全策略）：挂在认证之前，未登录请求（含登录端点）同样受限。
	if settingsHandler != nil && settingsHandler.Service != nil {
		api.Use(mw.IPAllowlist(settingsHandler.Service))
	}
	// 全局认证中间件：对非白名单路由强制校验 Bearer token（认证），
	// 各 handler 仍各自做权限点（授权）检查。新增端点即使漏写授权也不会缺失认证。
	if authHandler != nil && authHandler.Service != nil {
		api.Use(mw.Authentication(authHandler.Service, publicAPIPaths()))
		// CSRF（double-submit）：仅对携带 csrf cookie 的状态变更请求强制，兼容 Bearer 过渡前端。
		api.Use(mw.CSRFProtection(csrfExemptPaths()))
		// 强制改密闸：被标记 force_password_change 的用户在改密前不能访问业务端点。
		api.Use(mw.EnforcePasswordChange(forcePasswordChangeExemptPaths()))
	}
	// 审计中间件：对变更类请求按路由规则自动写入审计日志（认证之后，取 context 用户）。
	if settingsHandler != nil && settingsHandler.Service != nil {
		api.Use(mw.AuditTrail(settingsHandler.Service))
	}
	if authHandler != nil {
		authHandler.Register(api)
	}
	if wsHandler != nil {
		wsHandler.Register(api)
	}
	if monitoringHandler != nil {
		monitoringHandler.Register(api)
	}
	if alertsHandler != nil {
		alertsHandler.Register(api)
	}
	if escalationHandler != nil {
		escalationHandler.Register(api)
	}
	if devicesHandler != nil {
		devicesHandler.Register(api)
	}
	if schedulerHandler != nil {
		schedulerHandler.Register(api)
	}
	if reportsHandler != nil {
		reportsHandler.Register(api)
	}
	if inspectionHandler != nil {
		inspectionHandler.Register(api)
	}
	if settingsHandler != nil {
		settingsHandler.Register(api)
	}
	if dashboardHandler != nil {
		dashboardHandler.Register(api)
	}
	if logsHandler != nil {
		logsHandler.Register(api)
	}
	for _, kh := range knowledgeHandler {
		if kh != nil {
			kh.Register(api)
		}
	}

	return e
}

// publicAPIPaths 列出 /api/v1 下无需 Bearer 认证的公开端点（echo 路由模板，含分组前缀）。
// 这些端点要么是认证引导（登录/刷新），要么使用 Bearer 以外的认证方式：
//   - /api/v1/auth/login        登录引导，无 token
//   - /api/v1/auth/login-options 登录页在认证前读取的策略开关（“记住我”是否可用）
//   - /api/v1/auth/refresh      刷新引导，携带 refresh token（在 body）而非 Bearer access token
//   - /api/v1/ws/:user_id       WebSocket 升级，使用 Sec-WebSocket-Protocol 子协议传递 token
//   - /api/v1/monitoring/reports/download  报表一次性下载 token（在表单），供浏览器直接下载
//
// 其余端点（含 /auth/logout、/auth/me、/auth/profile、/auth/verify 等）一律经全局认证中间件。
func publicAPIPaths() map[string]struct{} {
	return map[string]struct{}{
		"/api/v1/auth/login":                  {},
		"/api/v1/auth/login-options":          {},
		"/api/v1/auth/refresh":                {},
		"/api/v1/ws/:user_id":                 {},
		"/api/v1/monitoring/reports/download": {},
	}
}

// forcePasswordChangeExemptPaths 列出“强制改密”用户在完成改密前仍可访问的端点
// （echo 路由模板，含分组前缀）：改密本身、查看自身信息、登出、token 校验。
// 其余 /api/v1 业务端点在用户改密前一律由 EnforcePasswordChange 闸返回 403。
func forcePasswordChangeExemptPaths() map[string]struct{} {
	return map[string]struct{}{
		"/api/v1/auth/change-password": {},
		"/api/v1/auth/me":              {},
		"/api/v1/auth/profile":         {},
		"/api/v1/auth/logout":          {},
		"/api/v1/auth/verify":          {},
	}
}

// csrfExemptPaths 列出豁免 CSRF 校验的端点（echo 路由模板，含分组前缀）：
//   - /auth/login、/auth/refresh：认证引导，请求时尚无 csrf token；refresh 轮换不向攻击者泄露 token；
//   - /monitoring/reports/download：浏览器原生 form POST 触发下载，无法设置自定义请求头，
//     且自带一次性下载 token 防护。
func csrfExemptPaths() map[string]struct{} {
	return map[string]struct{}{
		"/api/v1/auth/login":                  {},
		"/api/v1/auth/refresh":                {},
		"/api/v1/monitoring/reports/download": {},
	}
}

// responseCompression 在客户端声明 Accept-Encoding: gzip 且响应不小于 1KB 时压缩响应体。
// Ubuntu 部署的 nginx 只压缩 text/html，Windows 安装包与开发环境由浏览器直连后端，
// 监控时序这类大 JSON 此前在所有部署形态下都不压缩。
// 跳过两类请求：WebSocket 升级（连接交给 ws 处理器劫持）；带 Range 的请求（c.File 回 206 部分内容，
// 压缩后 Content-Range 指向的字节区间就对不上了）。
func responseCompression() echo.MiddlewareFunc {
	return echomw.GzipWithConfig(echomw.GzipConfig{
		MinLength: 1024,
		Skipper: func(c echo.Context) bool {
			header := c.Request().Header
			return strings.EqualFold(header.Get(echo.HeaderUpgrade), "websocket") || header.Get("Range") != ""
		},
	})
}

// responseSecurityHeaders 为所有后端 HTTP 响应统一补充安全响应头：
// 1. X-Permitted-Cross-Domain-Policies: none 禁用 Adobe Flash / Acrobat 等插件的跨域策略文件加载；
// 2. X-Download-Options: noopen 防止旧版 IE 在响应上下文中直接打开下载附件（覆盖直连、错误响应与 CORS 预检）；
// 3. Content-Security-Policy 限制 API 响应的默认资源加载、插件、base-uri、表单提交与嵌套来源。
func responseSecurityHeaders() echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			c.Response().Header().Set(headerPermittedCrossDomainPolicies, permittedCrossDomainPoliciesNone)
			c.Response().Header().Set(headerDownloadOptions, downloadOptionsNoOpen)
			c.Response().Header().Set(headerContentSecurityPolicy, apiContentSecurityPolicy)
			return next(c)
		}
	}
}
