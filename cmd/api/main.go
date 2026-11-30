package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/adi6859/travel-swipe-backend/internal/config"
	"github.com/adi6859/travel-swipe-backend/internal/modules/auth"
	"github.com/adi6859/travel-swipe-backend/internal/modules/catalog"
	"github.com/adi6859/travel-swipe-backend/internal/modules/crews"
	"github.com/adi6859/travel-swipe-backend/internal/modules/discovery"
	"github.com/adi6859/travel-swipe-backend/internal/modules/ingest"
	"github.com/adi6859/travel-swipe-backend/internal/modules/matching"
	"github.com/adi6859/travel-swipe-backend/internal/modules/nearby"
	"github.com/adi6859/travel-swipe-backend/internal/modules/notify"
	"github.com/adi6859/travel-swipe-backend/internal/modules/plans"
	"github.com/adi6859/travel-swipe-backend/internal/modules/safety"
	"github.com/adi6859/travel-swipe-backend/internal/modules/social"
	"github.com/adi6859/travel-swipe-backend/internal/modules/travelprofile"
	"github.com/adi6859/travel-swipe-backend/internal/modules/users"
	"github.com/adi6859/travel-swipe-backend/internal/platform/adminauth"
	"github.com/adi6859/travel-swipe-backend/internal/platform/database"
	"github.com/adi6859/travel-swipe-backend/internal/platform/httpx"
	"github.com/adi6859/travel-swipe-backend/internal/platform/logger"
	"github.com/adi6859/travel-swipe-backend/internal/platform/ratelimit"
	"github.com/adi6859/travel-swipe-backend/internal/platform/sms"
	"github.com/adi6859/travel-swipe-backend/internal/server"
	"github.com/adi6859/travel-swipe-backend/pkg/clock"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "fatal:", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	log := logger.New(cfg.App.Name, cfg.App.Env, cfg.App.LogLevel)
	slog.SetDefault(log)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	db, err := database.Open(ctx, cfg.Postgres)
	if err != nil {
		return err
	}
	defer db.Close()

	responder := httpx.NewResponder(log)
	clk := clock.RealClock{}
	txm := database.NewTxManager(db)

	usersRepo := users.NewRepository(db)
	authStore := auth.NewPostgresStore(db)
	authSvc := auth.NewService(
		auth.Config{
			OTPLength:         cfg.Auth.OTPLength,
			OTPTTL:            cfg.Auth.OTPTTL,
			OTPResendCooldown: cfg.Auth.OTPResendCooldown,
			OTPMaxAttempts:    cfg.Auth.OTPMaxAttempts,
			OTPMaxPerPhoneDay: cfg.Auth.OTPMaxPerPhoneDay,
			RefreshTokenTTL:   cfg.Auth.RefreshTokenTTL,
			TestPhoneOTPs:     cfg.Auth.TestPhoneOTPs,
		},
		authStore,
		usersRepo,
		txm,
		auth.NewTokenIssuer(cfg.Auth.JWTSecret, cfg.Auth.JWTIssuer, cfg.Auth.JWTAudience, cfg.Auth.AccessTokenTTL, clk),
		auth.NewSecrets(cfg.Auth.OTPSecret),
		newSMSSender(cfg, log),
		clk,
		log,
	)
	authHandler := auth.NewHandler(authSvc, responder, authRateLimit(cfg, responder))
	usersHandler := users.NewHandler(users.NewService(usersRepo, clk), responder, authHandler.RequireAuthMiddleware())
	travelProfileHandler := travelprofile.NewHandler(
		travelprofile.NewService(travelprofile.NewRepository(db), txm, clk),
		responder,
		authHandler.RequireAuthMiddleware(),
	)

	catalogRepo := catalog.NewRepository(db)
	catalogSvc := catalog.NewService(catalogRepo, clk)
	catalogHandler := catalog.NewHandler(catalogSvc, responder, authHandler.RequireAuthMiddleware())

	var swipeLimiter *ratelimit.Limiter
	if cfg.RateLimit.Enabled {
		swipeLimiter = discovery.NewSwipeLimiter()
	}
	discoverySvc := discovery.NewService(discovery.NewRepository(db), catalogRepo, travelprofile.NewRepository(db), txm, clk)
	discoveryHandler := discovery.NewHandler(discoverySvc, responder, authHandler.RequireAuthMiddleware(), swipeLimiter)

	matchingRepo := matching.NewRepository(db)
	socialSvc := social.NewService(social.NewRepository(db), catalogRepo, matchingRepo, txm, clk)
	socialHandler := social.NewHandler(socialSvc, responder, authHandler.RequireAuthMiddleware(), clk)

	safetySvc := safety.NewService(safety.NewRepository(db), safety.RevokerFunc(
		func(ctx context.Context, userID uuid.UUID, at time.Time) (int, error) {
			return authStore.RevokeUserSessions(ctx, userID, auth.RevokeAdmin, at)
		}), socialSvc, txm, clk)
	safetyHandler := safety.NewHandler(safetySvc, responder, authHandler.RequireAuthMiddleware())
	plansHandler := plans.NewHandler(plans.NewService(plans.NewRepository(db), catalogRepo, txm, clk), responder, authHandler.RequireAuthMiddleware())
	matchingHandler := matching.NewHandler(matching.NewService(matchingRepo, discoverySvc, socialSvc, clk), responder, authHandler.RequireAuthMiddleware(), clk)

	var nearbyLimits nearby.Limiters
	if cfg.RateLimit.Enabled {
		nearbyLimits = nearby.NewLimiters()
	}
	if cfg.Nearby.PinSecret == "" {
		log.Info("NEARBY_PIN_SECRET is not set: map pins use a per-process key and move on restart")
	}
	nearbySvc := nearby.NewService(nearby.NewRepository(db), matchingRepo, nearby.NewPinner(cfg.Nearby.PinSecret), txm, clk)
	nearbyHandler := nearby.NewHandler(nearbySvc, responder, authHandler.RequireAuthMiddleware(), nearbyLimits, clk)
	crewsSvc := crews.NewService(crews.NewRepository(db), txm, clk)
	crewsHandler := crews.NewHandler(crewsSvc, responder, authHandler.RequireAuthMiddleware(), clk)
	safetySvc.RegisterTarget(safety.TargetTypeCrew, crewsSvc)
	notifyHandler := notify.NewHandler(notify.NewService(notify.NewRepository(db), clk), responder, authHandler.RequireAuthMiddleware(), clk)
	relay := notify.NewRelay(db, txm, clk, log)

	sweepCtx, stopSweep := context.WithCancel(ctx)
	var sweepers sync.WaitGroup
	sweepers.Go(func() { socialSvc.RunSweeper(sweepCtx, social.DefaultSweepEvery, log) })
	sweepers.Go(func() { nearbySvc.RunSweeper(sweepCtx, nearby.DefaultSweepEvery, log) })
	sweepers.Go(func() { crewsSvc.RunSweeper(sweepCtx, crews.DefaultSweepEvery, log) })
	sweepers.Go(func() { relay.Run(sweepCtx, notify.DefaultRelayPollEvery) })
	defer func() {
		stopSweep()
		sweepers.Wait()
	}()

	deps := server.Deps{
		Config:    cfg,
		Logger:    log,
		Responder: responder,
		DB:        db,
		Modules: []server.Module{
			authHandler, usersHandler, travelProfileHandler, catalogHandler, discoveryHandler,
			safetyHandler, plansHandler, matchingHandler, socialHandler, nearbyHandler, crewsHandler, notifyHandler,
		},
	}
	if cfg.AdminEnabled() {
		adminAuth, err := adminauth.Require(cfg.Admin.TokenSHA256, responder)
		if err != nil {
			return err
		}
		deps.AdminAuth = adminAuth
		deps.AdminModules = []server.Module{
			ingest.NewAdminHandler(ingest.NewService(ingest.NewRepository(db), txm, clk, log), responder),
			catalog.NewAdminHandler(catalogSvc, responder),
			safety.NewAdminHandler(safetySvc, responder),
		}
	} else {
		log.Info("admin api disabled: ADMIN_API_TOKEN_SHA256 is not set")
	}

	router, err := server.NewRouter(deps)
	if err != nil {
		return err
	}

	srv := &http.Server{
		Addr:              cfg.HTTP.Addr,
		Handler:           router,
		ReadHeaderTimeout: cfg.HTTP.ReadHeaderTimeout,
		ReadTimeout:       cfg.HTTP.ReadTimeout,
		WriteTimeout:      cfg.HTTP.WriteTimeout,
		IdleTimeout:       cfg.HTTP.IdleTimeout,
	}

	errCh := make(chan error, 1)
	go func() {
		log.Info("http server listening", "addr", cfg.HTTP.Addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
	}

	log.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.HTTP.ShutdownTimeout)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}

func newSMSSender(cfg *config.Config, log *slog.Logger) auth.SMSSender {
	if cfg.SMS.Provider == config.SMSProviderMSG91 {
		return sms.NewMSG91Sender(cfg.SMS.MSG91AuthKey, cfg.SMS.MSG91TemplateID, cfg.SMS.MSG91BaseURL)
	}
	return sms.NewConsoleSender(log)
}

func authRateLimit(cfg *config.Config, responder *httpx.Responder) gin.HandlerFunc {
	if !cfg.RateLimit.Enabled {
		return ratelimit.Disabled()
	}
	return ratelimit.PerIP("auth", ratelimit.New(cfg.RateLimit.AuthPerIPPerMinute, time.Minute), responder)
}
