package main

import (
	"bytes"
	"context"
	"embed"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/oauth"
	"github.com/QuantumNous/new-api/relay"
	"github.com/QuantumNous/new-api/router"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	_ "github.com/QuantumNous/new-api/setting/performance_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"

	"github.com/bytedance/gopkg/util/gopool"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/joho/godotenv"

	pprofhandler "net/http/pprof" // #nosec G108 -- registered only on an explicit pprof server when ENABLE_PPROF=true.
)

//go:embed all:web/dist
var buildFS embed.FS

//go:embed web/dist/index.html
var indexPage []byte

func main() {
	startTime := time.Now()

	err := InitResources()
	if err != nil {
		common.FatalLog("failed to initialize resources: " + err.Error())
		return
	}

	common.SysLog("New API " + common.Version + " started")
	if os.Getenv("GIN_MODE") != "debug" {
		gin.SetMode(gin.ReleaseMode)
	}
	if common.DebugEnabled {
		common.SysLog("running in debug mode")
	}

	defer func() {
		err := model.CloseDB()
		if err != nil {
			common.FatalLog("failed to close database: " + err.Error())
		}
	}()

	if common.RedisEnabled {
		// for compatibility with old versions
		common.MemoryCacheEnabled = true
	}
	if common.MemoryCacheEnabled {
		common.SysLog("memory cache enabled")
		common.SysLog(fmt.Sprintf("sync frequency: %d seconds", common.SyncFrequency))

		// Add panic recovery and retry for InitChannelCache
		func() {
			defer func() {
				if r := recover(); r != nil {
					common.SysLog(fmt.Sprintf("InitChannelCache panic: %v, retrying once", r))
					// Retry once
					_, _, fixErr := model.FixAbility()
					if fixErr != nil {
						common.FatalLog(fmt.Sprintf("InitChannelCache failed: %s", fixErr.Error()))
					}
				}
			}()
			model.InitChannelCache()
		}()

		go model.SyncChannelCache(common.SyncFrequency)
	}

	// 热更新配置
	go model.SyncOptions(common.SyncFrequency)
	go service.RunWeComKFInbox()

	// 数据看板
	go model.UpdateQuotaData()

	if os.Getenv("CHANNEL_UPDATE_FREQUENCY") != "" {
		frequency, err := strconv.Atoi(os.Getenv("CHANNEL_UPDATE_FREQUENCY"))
		if err != nil {
			common.FatalLog("failed to parse CHANNEL_UPDATE_FREQUENCY: " + err.Error())
		}
		go controller.AutomaticallyUpdateChannels(frequency)
	}

	go controller.AutomaticallyTestChannels()

	// Online artifact lifecycle cleanup: deleted-object retention and version cap.
	service.StartArtifactCleanupTask()
	service.StartCloudSyncGCTask()
	service.StartBeefTVMediaReconcilerTask()
	service.StartImageReceiptRecoveryTask()
	service.StartImageTransferRecoveryTask()

	// Subscription quota reset task (daily/weekly/monthly/custom)
	service.StartSubscriptionQuotaResetTask()
	model.RegisterBizTopUpCompletedHook(service.NotifyBizPartnerTopUpSucceeded)
	if err := model.SyncBizPartnersFromEnv(); err != nil {
		common.SysError("SyncBizPartnersFromEnv failed: " + err.Error())
	}
	go service.RunBizCreditExpirySweeper()

	// Subscription expiry reminder task: hourly scan, emails subscriptions
	// expiring within the next 3 days exactly once each.
	service.StartSubscriptionExpiryReminderTask()

	// Risk temporary user disable restore task: re-enables users after the
	// root-only 6-hour risk action expires and notifies them by email.
	service.StartRiskTemporaryDisableRestoreTask()

	// Weekly consumption cashback promotion settlement
	service.StartPromotionCashbackTask()
	service.StartGlobalTesterTask()

	// Daily FX (USD/CNY) sync from Frankfurter, keeps USDExchangeRate fresh
	service.StartFXSyncTask()

	// Recover Epay top-up/subscription orders whose asynchronous callback was
	// missed. The task only runs on the master node and reuses idempotent
	// payment completion paths.
	controller.StartEpayReconciliationTask()

	// Wire task polling adaptor factory (breaks service -> relay import cycle)
	service.GetTaskAdaptorFunc = func(platform constant.TaskPlatform) service.TaskPollingAdaptor {
		a := relay.GetTaskAdaptor(platform)
		if a == nil {
			return nil
		}
		return a
	}

	service.ResumeSyncImage = relay.ResumeSyncImage
	stopVideoPollScheduler := service.StartVideoPollScheduler()
	defer stopVideoPollScheduler()

	// Durable online image tasks are drained only by the master node. Keep the
	// worker independent from UI rollout state so already-persisted tasks can
	// still reach a terminal state after a route hard-off or rollback.
	stopOnlineExperienceTaskWorkers := service.StartOnlineExperienceTaskWorkers(relay.ExecuteOnlineExperienceImage)
	defer stopOnlineExperienceTaskWorkers()
	stopOnlineExperienceTaskRecovery := service.StartOnlineExperienceTaskRecovery()
	defer stopOnlineExperienceTaskRecovery()
	stopVideoDelivery := service.StartVideoDelivery()
	defer stopVideoDelivery()

	// Channel upstream model update check task
	controller.StartChannelUpstreamModelUpdateTask()
	// Channel upstream account balance alert task
	controller.StartChannelUpstreamBalanceAlertTask()

	// Channel cooldown reaper: re-enables channels whose temporary cooldown
	// (set by service.CooldownChannel on rate-limit errors) has elapsed.
	if common.IsMasterNode {
		gopool.Go(func() {
			service.RunChannelCooldownReaper()
		})
		model.StartFirstTopupReferralSettlementWorker()
	}

	stopVideoHealthMonitor := service.StartVideoHealthMonitor()
	defer stopVideoHealthMonitor()
	if common.IsMasterNode && constant.UpdateTask {
		gopool.Go(func() {
			controller.UpdateMidjourneyTaskBulk()
		})
		gopool.Go(func() {
			controller.UpdateTaskBulk()
		})
	}
	if os.Getenv("BATCH_UPDATE_ENABLED") == "true" {
		common.BatchUpdateEnabled = true
		common.SysLog("batch update enabled with interval " + strconv.Itoa(common.BatchUpdateInterval) + "s")
		model.InitBatchUpdater()
	}

	if os.Getenv("ENABLE_PPROF") == "true" {
		pprofServer := newPprofServer(pprofListenAddr())
		gopool.Go(func() {
			if err := pprofServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
				log.Println(err)
			}
		})
		go common.Monitor()
		common.SysLog("pprof enabled on " + pprofServer.Addr)
	}

	err = common.StartPyroScope()
	if err != nil {
		common.SysError(fmt.Sprintf("start pyroscope error : %v", err))
	}

	// Initialize HTTP server
	server := gin.New()
	if err = server.SetTrustedProxies(common.TrustedProxyCIDRs); err != nil {
		common.FatalLog("failed to configure trusted proxies: " + err.Error())
	}
	server.TrustedPlatform = ""
	// Only trust hop-by-hop headers rewritten by our reverse proxy. Single-value
	// client IP headers can be spoofed when the origin is reached directly.
	server.RemoteIPHeaders = []string{"X-Forwarded-For", "X-Real-IP"}
	server.Use(gin.CustomRecovery(func(c *gin.Context, err any) {
		common.SysLog(fmt.Sprintf("panic detected: %v", err))
		c.JSON(http.StatusInternalServerError, gin.H{
			"error": gin.H{
				"message": fmt.Sprintf("Panic detected, error: %v. Please submit a issue here: https://github.com/Calcium-Ion/new-api", err),
				"type":    "new_api_panic",
			},
		})
	}))
	// This will cause SSE not to work!!!
	//server.Use(gzip.Gzip(gzip.DefaultCompression))
	server.Use(middleware.RequestId())
	server.Use(middleware.PoweredBy())
	server.Use(middleware.I18n())
	middleware.SetUpLogger(server)
	// Initialize session store
	store := newSessionStore([]byte(common.SessionSecret))
	server.Use(sessions.Sessions("session", store))

	InjectUmamiAnalytics()
	InjectGoogleAnalytics()

	// 设置路由
	router.SetRouter(server, buildFS, indexPage)
	var port = os.Getenv("PORT")
	if port == "" {
		port = strconv.Itoa(*common.Port)
	}

	// Log startup success message
	common.LogStartupSuccess(startTime, port)

	err = runAppHTTPServer(newAppHTTPServer(port, server))
	if err != nil {
		common.FatalLog(err.Error())
	}
}

func runAppHTTPServer(server *http.Server) error {
	if server == nil {
		return errors.New("app HTTP server is required")
	}
	serveErrors := make(chan error, 1)
	go func() {
		serveErrors <- server.ListenAndServe()
	}()

	shutdownSignals := make(chan os.Signal, 1)
	signal.Notify(shutdownSignals, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(shutdownSignals)

	select {
	case err := <-serveErrors:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return fmt.Errorf("failed to start HTTP server: %w", err)
	case sig := <-shutdownSignals:
		common.SysLog("graceful shutdown started: signal=" + sig.String())
		service.BeginManagedImageAsyncDrain()
		drainCtx, cancelDrain := context.WithTimeout(context.Background(), appDrainTimeout())
		shutdownErr := server.Shutdown(drainCtx)
		cancelDrain()

		imageDrainCtx, cancelImageDrain := context.WithTimeout(context.Background(), service.ManagedImageAsyncDrainTimeout())
		imageDrainErr := service.WaitManagedImageAsyncDrain(imageDrainCtx)
		cancelImageDrain()

		if shutdownErr == nil && imageDrainErr == nil {
			common.SysLog("graceful shutdown completed")
			return nil
		}
		// Log drain timeout clearly without misreporting a startup failure or leaving
		// a retired blue/green slot stuck in systemd failed state after SIGTERM.
		common.SysError("graceful shutdown incomplete: " + errors.Join(shutdownErr, imageDrainErr).Error())
		return nil
	}
}

func appDrainTimeout() time.Duration {
	const fallbackSeconds = 600
	raw := strings.TrimSpace(os.Getenv("APP_DRAIN_SECONDS"))
	seconds, err := strconv.Atoi(raw)
	if err != nil || seconds <= 0 {
		seconds = fallbackSeconds
	}
	return time.Duration(seconds) * time.Second
}

func pprofListenAddr() string {
	if addr := strings.TrimSpace(os.Getenv("PPROF_ADDR")); addr != "" {
		return addr
	}
	return "127.0.0.1:8005"
}

func newPprofServer(addr string) *http.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("/debug/pprof/", pprofhandler.Index)
	mux.HandleFunc("/debug/pprof/cmdline", pprofhandler.Cmdline)
	mux.HandleFunc("/debug/pprof/profile", pprofhandler.Profile)
	mux.HandleFunc("/debug/pprof/symbol", pprofhandler.Symbol)
	mux.HandleFunc("/debug/pprof/trace", pprofhandler.Trace)
	return &http.Server{
		Addr:              addr,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       30 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}
}

func resolveAppListenAddr(listenHost, port string, dedicated bool) (string, error) {
	host := strings.TrimSpace(listenHost)
	port = strings.TrimSpace(port)
	if port == "" {
		return "", fmt.Errorf("empty listen port")
	}
	if host == "" {
		if dedicated {
			return net.JoinHostPort("127.0.0.1", port), nil
		}
		return ":" + port, nil
	}
	trimmed := strings.TrimPrefix(strings.TrimSuffix(host, "]"), "[")
	if ip := net.ParseIP(trimmed); ip != nil {
		return net.JoinHostPort(ip.String(), port), nil
	}
	if strings.Contains(host, ":") {
		return "", fmt.Errorf("invalid LISTEN_HOST %q: provide a bare IP or hostname without port", listenHost)
	}
	return net.JoinHostPort(host, port), nil
}

func newAppHTTPServer(port string, handler http.Handler) *http.Server {
	addr, err := resolveAppListenAddr(os.Getenv("LISTEN_HOST"), port, service.IsDedicatedBeefTVServer())
	if err != nil {
		common.FatalLog(fmt.Sprintf("invalid app listen address: %v", err))
	}
	return &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}
}

func newSessionStore(secret []byte) cookie.Store {
	store := cookie.NewStore(secret)
	store.Options(sessions.Options{
		Path:     "/",
		MaxAge:   2592000, // 30 days
		HttpOnly: true,
		Secure:   sessionCookieSecure(),
		SameSite: http.SameSiteStrictMode,
	})
	return store
}

func sessionCookieSecure() bool {
	if raw := strings.TrimSpace(os.Getenv("SESSION_COOKIE_SECURE")); raw != "" {
		secure, err := strconv.ParseBool(raw)
		if err != nil {
			common.SysLog("invalid SESSION_COOKIE_SECURE value, falling back to ServerAddress scheme")
		} else {
			return secure
		}
	}
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(system_setting.ServerAddress)), "https://")
}

func InjectUmamiAnalytics() {
	analyticsInjectBuilder := &strings.Builder{}
	if os.Getenv("UMAMI_WEBSITE_ID") != "" {
		umamiSiteID := os.Getenv("UMAMI_WEBSITE_ID")
		umamiScriptURL := os.Getenv("UMAMI_SCRIPT_URL")
		if umamiScriptURL == "" {
			umamiScriptURL = "https://analytics.umami.is/script.js"
		}
		analyticsInjectBuilder.WriteString("<script defer src=\"")
		analyticsInjectBuilder.WriteString(umamiScriptURL)
		analyticsInjectBuilder.WriteString("\" data-website-id=\"")
		analyticsInjectBuilder.WriteString(umamiSiteID)
		analyticsInjectBuilder.WriteString("\"></script>")
	}
	analyticsInjectBuilder.WriteString("<!--Umami QuantumNous-->\n")
	analyticsInject := analyticsInjectBuilder.String()
	indexPage = bytes.ReplaceAll(indexPage, []byte("<!--umami-->\n"), []byte(analyticsInject))
}

func InjectGoogleAnalytics() {
	analyticsInjectBuilder := &strings.Builder{}
	if os.Getenv("GOOGLE_ANALYTICS_ID") != "" {
		gaID := os.Getenv("GOOGLE_ANALYTICS_ID")
		// Google Analytics 4 (gtag.js)
		analyticsInjectBuilder.WriteString("<script async src=\"https://www.googletagmanager.com/gtag/js?id=")
		analyticsInjectBuilder.WriteString(gaID)
		analyticsInjectBuilder.WriteString("\"></script>")
		analyticsInjectBuilder.WriteString("<script>")
		analyticsInjectBuilder.WriteString("window.dataLayer = window.dataLayer || [];")
		analyticsInjectBuilder.WriteString("function gtag(){dataLayer.push(arguments);}")
		analyticsInjectBuilder.WriteString("gtag('js', new Date());")
		analyticsInjectBuilder.WriteString("gtag('config', '")
		analyticsInjectBuilder.WriteString(gaID)
		analyticsInjectBuilder.WriteString("');")
		analyticsInjectBuilder.WriteString("</script>")
	}
	analyticsInjectBuilder.WriteString("<!--Google Analytics QuantumNous-->\n")
	analyticsInject := analyticsInjectBuilder.String()
	indexPage = bytes.ReplaceAll(indexPage, []byte("<!--Google Analytics-->\n"), []byte(analyticsInject))
}

func InitResources() error {
	// Initialize resources here if needed
	// This is a placeholder function for future resource initialization
	err := godotenv.Load(".env")
	if err != nil {
		if common.DebugEnabled {
			common.SysLog("No .env file found, using default environment variables. If needed, please create a .env file and set the relevant variables.")
		}
	}

	// 加载环境变量
	common.InitEnv()
	if _, wechatErr := operation_setting.InitWeChatPayNativeFromEnv(); wechatErr != nil {
		common.SysError("[WARNING] WeChat Pay Native config error: " + wechatErr.Error())
	}
	if _, alipayErr := operation_setting.InitAlipayDirectFromEnv(); alipayErr != nil {
		common.SysError("[WARNING] Alipay Direct config error: " + alipayErr.Error())
	}

	if err = service.InitObjectStorage(); err != nil {
		return err
	}
	if err = service.InitCloudSyncStorage(context.Background()); err != nil {
		return err
	}

	logger.SetupLogger()

	// Initialize model settings
	ratio_setting.InitRatioSettings()

	service.InitHttpClient()

	service.InitTokenEncoders()

	// Initialize SQL Database
	err = model.InitDB()
	if err != nil {
		common.FatalLog("failed to initialize database: " + err.Error())
		return err
	}

	model.CheckSetup()

	// Initialize options, should after model.InitDB()
	model.InitOptionMap()

	// 清理旧的磁盘缓存文件
	common.CleanupOldCacheFiles()

	// 初始化模型
	model.GetPricing()

	// Initialize SQL Database
	err = model.InitLogDB()
	if err != nil {
		return err
	}
	if common.IsMasterNode {
		if err := model.BackfillQuotaDataMarket(); err != nil {
			common.SysError("quota_data market backfill failed: " + err.Error())
		}
	}

	// Initialize Redis
	err = common.InitRedisClient()
	if err != nil {
		return err
	}

	// 启动系统监控
	common.StartSystemMonitor()

	// Initialize i18n
	err = i18n.Init()
	if err != nil {
		common.SysError("failed to initialize i18n: " + err.Error())
		// Don't return error, i18n is not critical
	} else {
		common.SysLog("i18n initialized with languages: " + strings.Join(i18n.SupportedLanguages(), ", "))
	}
	// Register user language loader for lazy loading
	i18n.SetUserLangLoader(model.GetUserLanguage)
	i18n.SetSiteLangResolver(service.SiteLocaleForHost)

	// Load custom OAuth providers from database
	err = oauth.LoadCustomProviders()
	if err != nil {
		common.SysError("failed to load custom OAuth providers: " + err.Error())
	}

	validatePaymentConfig()

	return nil
}

func validatePaymentConfig() {
	if setting.StripeApiSecret != "" && setting.StripeWebhookSecret == "" {
		common.SysError("[CRITICAL] Stripe API Secret 已配置但 Webhook Secret 为空，Stripe webhook 将拒绝所有请求")
	}
	if setting.CreemApiKey != "" && setting.CreemWebhookSecret == "" {
		common.SysError("[WARNING] Creem API Key 已配置但 Webhook Secret 为空")
	}
}
