package api

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net/http"
	"strconv"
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
	shutdownTimeout    = 30 * time.Second
)

var BeastScheduler scheduler.Scheduler = scheduler.NewScheduler()

func runBeastApiBootsteps(defaultauthorpassword string) error {
	return manager.RunBeastBootsteps(defaultauthorpassword)
}

// @title Beast API
// @version 0.2
// @description Authenticated API for Beast CTF challenge deployment and competition services.

// @contact.name SDSLabs
// @contact.url https://chat.sdslabs.co
// @contact.email contact@sdslabs.co.in

// @license.name Apache 2.0
// @license.url https://www.apache.org/licenses/LICENSE-2.0.html

// @BasePath /
// @schemes https

// @securityDefinitions.apikey ApiKeyAuth
// @in header
// @name Authorization

func listenAddress(port string) (string, error) {
	if port == "" {
		return DEFAULT_BEAST_PORT, nil
	}
	value, err := strconv.Atoi(port)
	if err != nil || value < 1 || value > 65535 {
		return "", fmt.Errorf("invalid API port %q", port)
	}
	return ":" + strconv.Itoa(value), nil
}

func newHTTPServer(address string, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              address,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    64 << 10,
		TLSConfig: &tls.Config{
			MinVersion: tls.VersionTLS12,
		},
	}
}

// httpLifecycle stops streams before draining and joins handlers even when
// Shutdown times out. Closing connections alone does not wait for handlers.
type httpLifecycle struct {
	mu       sync.Mutex
	draining bool
	streams  chan struct{}
	handlers sync.WaitGroup
}

type streamShutdownKey struct{}

func newHTTPLifecycle() *httpLifecycle {
	return &httpLifecycle{streams: make(chan struct{})}
}

func (l *httpLifecycle) wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		l.mu.Lock()
		if l.draining {
			l.mu.Unlock()
			http.Error(w, "server shutting down", http.StatusServiceUnavailable)
			return
		}
		l.handlers.Add(1)
		l.mu.Unlock()
		defer l.handlers.Done()
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), streamShutdownKey{}, l.streams)))
	})
}

func (l *httpLifecycle) shutdown(server *http.Server, timeout time.Duration) error {
	l.mu.Lock()
	l.draining = true
	close(l.streams)
	l.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	err := server.Shutdown(ctx)
	if err != nil {
		// Shutdown leaves active connections open on timeout. Close cancels
		// their request contexts, then join before shared dependencies close.
		err = errors.Join(err, server.Close())
	}
	l.handlers.Wait()
	return err
}

func RunBeastApiServer(ctx context.Context, port, defaultauthorpassword string, autoDeploy, healthProbe, periodicSync bool, noCache bool) error {
	log.Info("Bootstrapping Beast API server")

	if err := config.InitConfig(); err != nil {
		return err
	}

	address, err := listenAddress(port)
	if err != nil {
		return err
	}

	auth.Init(core.ITERATIONS, core.HASH_LENGTH, core.TIMEPERIOD, core.ISSUER, config.Cfg.JWTSecret, []string{core.USER_ROLES["author"], core.USER_ROLES["maintainer"]}, []string{core.USER_ROLES["admin"]}, []string{core.USER_ROLES["contestant"]})
	if err := database.Init(); err != nil {
		if database.Db != nil {
			if sqlDB, dbErr := database.Db.DB(); dbErr == nil {
				_ = sqlDB.Close()
			}
		}
		return err
	}
	cache.Configure(config.Cfg.RedisConf.User, config.Cfg.RedisConf.Password, config.Cfg.RedisConf.Host, config.Cfg.RedisConf.Port, config.Cfg.RedisConf.Db, config.Cfg.RedisConf.TLS, config.Cfg.RedisConf.CAFile, config.Cfg.RedisConf.ServerName)
	if err := cache.Init(); err != nil {
		if sqlDB, dbErr := database.Db.DB(); dbErr == nil {
			_ = sqlDB.Close()
		}
		return err
	}
	if err := remoteManager.Init(); err != nil {
		_ = cache.Close()
		if sqlDB, dbErr := database.Db.DB(); dbErr == nil {
			_ = sqlDB.Close()
		}
		return err
	}
	manager.Q = wpool.InitQueue(core.MAX_QUEUE_SIZE, nil)
	manager.Q.StartWorkers(&manager.Worker{})
	backgroundCtx, stopBackground := context.WithCancel(ctx)
	dynamicScoreDone := startDynamicScoreWorker(backgroundCtx)
	instanceCleanupDone := make(chan struct{})
	go func() {
		defer close(instanceCleanupDone)
		manager.InstanceCleanupProber(backgroundCtx)
	}()
	healthCheckDone := make(chan struct{})
	if healthProbe || config.Cfg.HealthProber {
		go func() {
			defer close(healthCheckDone)
			manager.BeastHealthCheckProber(backgroundCtx, config.Cfg.TickerFrequency)
		}()
	} else {
		close(healthCheckDone)
	}
	defer func() {
		stopBackground()
		<-dynamicScoreDone
		<-instanceCleanupDone
		<-healthCheckDone
	}()

	// Initialise and start the Hub
	// Must be started before the Notification Router, since SSE handler has access to SSE Hub
	sse.Init()
	defer sse.Shutdown()

	if err := runBeastApiBootsteps(defaultauthorpassword); err != nil {
		return err
	}

	// Initialize Gin router.
	router := initGinRouter()

	// Setup gin middlewares
	router.Use(gin.Logger())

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

	if periodicSync {
		log.Infof("Scheduling periodic remote sync and auto update for beast with period: %v", config.Cfg.RemoteSyncPeriod)
		if err := BeastScheduler.ScheduleEvery(config.Cfg.RemoteSyncPeriod, manager.AutoUpdate); err != nil {
			return fmt.Errorf("schedule periodic remote sync: %w", err)
		}
	}

	if autoDeploy {
		manager.InitialAutoDeploy()
	}

	if noCache {
		log.Infof("Starting Beast server in no cache mode")
	}
	lifecycle := newHTTPLifecycle()
	server := newHTTPServer(address, lifecycle.wrap(router))
	serverErr := make(chan error, 1)
	go func() {
		serverErr <- server.ListenAndServeTLS(config.Cfg.ServerConfig.TLSCertFile, config.Cfg.ServerConfig.TLSKeyFile)
	}()

	select {
	case err := <-serverErr:
		if shutdownErr := lifecycle.shutdown(server, shutdownTimeout); shutdownErr != nil {
			return errors.Join(err, fmt.Errorf("shut down Beast API: %w", shutdownErr))
		}
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return fmt.Errorf("serve Beast API: %w", err)
	case <-ctx.Done():
		shutdownErr := lifecycle.shutdown(server, shutdownTimeout)
		err := <-serverErr
		if shutdownErr != nil {
			return fmt.Errorf("shut down Beast API: %w", shutdownErr)
		}
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("serve Beast API: %w", err)
		}
		return nil
	}
}
