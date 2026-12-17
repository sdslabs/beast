package api

import (
	"context"
	"errors"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/sdslabs/beastv4/core/cache"
	log "github.com/sirupsen/logrus"
	ginSwagger "github.com/swaggo/gin-swagger"
	swaggerFiles "github.com/swaggo/gin-swagger/swaggerFiles"

	"github.com/sdslabs/beastv4/api/docs"
	"github.com/sdslabs/beastv4/core"
	"github.com/sdslabs/beastv4/core/config"
	"github.com/sdslabs/beastv4/core/database"
	"github.com/sdslabs/beastv4/core/manager"
	"github.com/sdslabs/beastv4/pkg/auth"
	"github.com/sdslabs/beastv4/pkg/remoteManager"
	"github.com/sdslabs/beastv4/pkg/scheduler"
	"github.com/sdslabs/beastv4/pkg/sse"
	wpool "github.com/sdslabs/beastv4/pkg/workerpool"
)

const (
	DEFAULT_BEAST_PORT = ":5005"
)

var BeastScheduler scheduler.Scheduler = scheduler.NewScheduler()

var (
	httpServerMu sync.Mutex
	httpServer   *http.Server
)

func ShutdownHTTPServer(timeout time.Duration) {
	httpServerMu.Lock()
	srv := httpServer
	httpServerMu.Unlock()
	if srv == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Warnf("HTTP server shutdown error: %v", err)
	}
}

func runBeastApiBootsteps(defaultauthorpassword string) error {
	manager.RunBeastBootsteps(defaultauthorpassword)

	return nil
}

// @title Beast API
// @version 1.0
// @description Beast the automatic deployment tool for playCTF

// @contact.name SDSLabs
// @contact.url https://chat.sdslabs.co
// @contact.email contact.sdslabs.co.in

// @license.name Apache 2.0
// @license.url http://www.apache.org/licenses/LICENSE-2.0.html

// @BasePath /

// @securityDefinitions.apikey ApiKeyAuth
// @in header
// @name Authorization
// @description Paste the complete header value, including the Bearer prefix.

func RunBeastApiServer(listener net.Listener, defaultauthorpassword string, autoDeploy, healthProbe, periodicSync bool, noCache bool) error {
	log.Info("Bootstrapping Beast API server")

	config.InitConfig()

	manager.Q = wpool.InitQueue(core.MAX_QUEUE_SIZE, nil)
	manager.Q.StartWorkers(&manager.Worker{})

	auth.Init(core.ITERATIONS, core.HASH_LENGTH, core.TIMEPERIOD, core.ISSUER, config.Cfg.JWTSecret, []string{core.USER_ROLES["author"]}, []string{core.USER_ROLES["admin"]}, []string{core.USER_ROLES["contestant"]})
	remoteManager.Init()
	database.Init()
	cache.Init()
	go manager.InstanceCleanupProber()

	// Initialise and start the Hub
	// Must be started before the Notification Router, since SSE handler has access to SSE Hub
	sse.Init()

	runBeastApiBootsteps(defaultauthorpassword)

	// Initialize Gin router.
	router := initGinRouter()

	if len(docs.SwaggerJSON()) > 0 {
		router.GET("/api/docs/*any", ginSwagger.WrapHandler(swaggerFiles.Handler))
	} else {
		log.Warn("Swagger specification not generated; run `make swagger` to enable /api/docs")
	}
	router.GET("/", func(c *gin.Context) {
		c.JSON(http.StatusOK, HTTPPlainResp{
			Message: WELCOME_TEXT,
		})
	})

	router.GET("/help", func(c *gin.Context) {
		c.JSON(http.StatusOK, HTTPPlainResp{
			Message: HELP_TEXT,
		})
	})

	log.Info("Starting beast scheduler")
	BeastScheduler.Start()
	startDynamicScoreWorker()

	if periodicSync {
		log.Infof("Scheduling periodic remote sync and auto update for beast with period: %v", config.Cfg.RemoteSyncPeriod)
		BeastScheduler.ScheduleEvery(config.Cfg.RemoteSyncPeriod, manager.AutoUpdate)
	}

	if healthProbe || config.Cfg.HealthProber {
		go manager.BeastHeathCheckProber(config.Cfg.TickerFrequency)
	}

	if autoDeploy {
		manager.InitialAutoDeploy()
	}

	if noCache {
		log.Infof("Starting Beast server in no cache mode")
	}

	srv := &http.Server{
		Addr:    listener.Addr().String(),
		Handler: router,
	}
	httpServerMu.Lock()
	httpServer = srv
	httpServerMu.Unlock()

	if err := srv.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
