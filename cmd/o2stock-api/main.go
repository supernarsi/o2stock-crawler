package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"o2stock-crawler/internal/config"
	"o2stock-crawler/internal/controller"
	"o2stock-crawler/internal/db"
	"o2stock-crawler/internal/logger"
	"o2stock-crawler/internal/middleware"
	"o2stock-crawler/internal/version"
)

const appName = "o2stock-api"

func main() {
	if len(os.Args) > 1 && (os.Args[1] == "--version" || os.Args[1] == "-v") {
		fmt.Printf("%s %s\n", appName, version.String())
		return
	}
	os.Exit(run())
}

func run() int {
	envRes, envErr := config.LoadEnv()
	cleanup, sink, logErr := logger.Init(logger.LoadConfigFromEnv(appName, version.Version))
	defer cleanup()

	if logErr != nil {
		slog.Warn("init journald logger failed, using stdout", slog.Any("err", logErr))
	}
	if envErr != nil {
		slog.Error("load env failed", slog.Any("err", envErr))
		return 1
	}
	slog.Info("starting service",
		slog.String("version", version.String()),
		slog.String("env_path", envRes.Path),
		slog.String("env_source", envRes.Source),
		slog.String("log_sink", sink),
	)

	if err := runServer(); err != nil {
		slog.Error("api service exited with error", slog.Any("err", err))
		return 1
	}
	return 0
}

func validateAPISecrets(cfg *db.Config) error {
	if cfg.Debug {
		return nil
	}
	invalid := func(value string) bool {
		switch strings.TrimSpace(value) {
		case "", "default_secret", "default_sig_secret", "CHANGE_ME_STRONG_JWT_SECRET", "CHANGE_ME_STRONG_SIGN_SECRET":
			return true
		}
		return false
	}
	if invalid(cfg.JWTSecret) {
		return errors.New("JWT_SECRET must be configured in non-debug mode")
	}
	if cfg.EnableSignature && invalid(cfg.SignatureSecret) {
		return errors.New("SIGNATURE_SECRET must be configured when signatures are enabled")
	}
	return nil
}

func newAPIHandler(database *db.DB, dbCfg *db.Config) http.Handler {
	apiCtl := controller.NewAPI(database, dbCfg)
	authCtl := controller.NewAuthController(database, dbCfg)

	// Recovery 和 RequestID 包裹整个 mux，覆盖方法不匹配和未注册路径。
	globalMiddlewares := []middleware.Middleware{
		middleware.ClientMiddleware,
		middleware.CORS,
		middleware.Logging,
		middleware.SignatureMiddleware(dbCfg),
	}

	// 创建路由器并注册路由
	// 公开接口使用 OptionalMiddleware，以便在有 Token 时获取用户信息
	router := middleware.NewRouter(append(globalMiddlewares, authCtl.OptionalMiddleware)...)

	// --- 公开接口 --- //
	router.RegisterAPI("/login", authCtl.Login(), http.MethodPost)
	router.RegisterAPI("/players", apiCtl.Players(), http.MethodGet)
	router.RegisterAPI("/player-history", apiCtl.PlayerHistory(), http.MethodGet)
	router.RegisterAPI("/items", apiCtl.Items(), http.MethodGet)
	router.RegisterAPI("/item-history", apiCtl.ItemHistory(), http.MethodGet)
	router.RegisterAPI("/multi-players-history", apiCtl.MultiPlayersHistory(), http.MethodGet)
	router.RegisterAPI("/players/investment-stats", apiCtl.PlayerInvestmentStats(), http.MethodGet)
	router.RegisterAPI("/feedback", apiCtl.Feedback(), http.MethodPost)

	// 内部调试：推送指定用户的球员回本订阅消息（需要 DEBUG=true 且 Header: x-debug=SIGNATURE_DEBUG_KEY）
	router.RegisterAPI("/debug/wechat/breakeven", apiCtl.DebugSendPlayerBreakEvenNotify(), http.MethodPost)

	// --- 需要鉴权的接口 --- //
	authGroup := middleware.NewRouter(append(globalMiddlewares, authCtl.Middleware)...)
	authGroup.RegisterAPI("/player/in", apiCtl.PlayerIn(), http.MethodPost)
	authGroup.RegisterAPI("/player/out", apiCtl.PlayerOut(), http.MethodPost)
	authGroup.RegisterAPI("/item/in", apiCtl.ItemIn(), http.MethodPost)
	authGroup.RegisterAPI("/item/out", apiCtl.ItemOut(), http.MethodPost)
	authGroup.RegisterAPI("/u-player/record", apiCtl.PlayerOwnEdit(), http.MethodPut)
	authGroup.RegisterAPI("/u-player/record", apiCtl.PlayerOwnDel(), http.MethodDelete)
	authGroup.RegisterAPI("/u-players", apiCtl.UserPlayers(), http.MethodGet)
	authGroup.RegisterAPI("/u-items", apiCtl.UserItems(), http.MethodGet)
	authGroup.RegisterAPI("/u-fav-players", apiCtl.UserFavList(), http.MethodGet)
	authGroup.RegisterAPI("/player/fav", apiCtl.UserFavPlayer(), http.MethodPost)
	authGroup.RegisterAPI("/player/fav", apiCtl.UserUnFavPlayer(), http.MethodDelete)
	authGroup.RegisterAPI("/player-price/notify", apiCtl.PlayerPriceNotify(), http.MethodPost)
	authGroup.RegisterAPI("/item-price/notify", apiCtl.ItemPriceNotify(), http.MethodPost)
	authGroup.RegisterAPI("/item/fav", apiCtl.FavItem(), http.MethodPost)
	authGroup.RegisterAPI("/item/fav", apiCtl.UnFavItem(), http.MethodDelete)
	authGroup.RegisterAPI("/u-fav-items", apiCtl.UserFavItems(), http.MethodGet)
	authGroup.RegisterAPI("/u-own-goods", apiCtl.UserUnifiedOwnGoods(), http.MethodGet)
	authGroup.RegisterAPI("/ipi/rank", apiCtl.IPIRank(), http.MethodGet)
	authGroup.RegisterAPI("/ipi/player", apiCtl.IPIPlayer(), http.MethodGet)
	authGroup.RegisterAPI("/nba/lineups", apiCtl.NBALineups(), http.MethodGet)
	authGroup.RegisterAPI("/nba/lineup/subscribe", apiCtl.SubscribeLineup(), http.MethodPost)

	mux := http.NewServeMux()

	// 监控与测试接口，不需要任何鉴权/签名等中间件，直接挂在 mux 上
	mux.HandleFunc("/", apiCtl.Test())
	mux.HandleFunc("/healthz", middleware.CORS(apiCtl.Healthz()))
	mux.HandleFunc("/crawler/healthz", apiCtl.CrawlerHealthz())

	router.Apply(mux)
	authGroup.Apply(mux)

	return middleware.RecoveryMiddleware(middleware.RequestIDMiddleware(mux.ServeHTTP))
}

func runServer() error {

	dbCfg, err := db.LoadConfigFromEnv()
	if err != nil {
		return fmt.Errorf("load db config: %w", err)
	}

	if err := validateAPISecrets(dbCfg); err != nil {
		return err
	}

	database, err := db.Open(dbCfg)
	if err != nil {
		return fmt.Errorf("open db: %w", err)
	}
	defer database.Close()

	addr := os.Getenv("API_ADDR")
	if addr == "" {
		addr = "127.0.0.1:8080"
	}

	srv := &http.Server{
		Addr:              addr,
		Handler:           newAPIHandler(database, dbCfg),
		ReadHeaderTimeout: 3 * time.Second,
		ReadTimeout:       5 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	errCh := make(chan error, 1)
	go func() {
		slog.Info("o2stock-api listening", slog.String("addr", addr))
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
			return
		}
		errCh <- nil
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		slog.Info("shutdown signal received, draining connections")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			return fmt.Errorf("graceful shutdown: %w", err)
		}
		slog.Info("o2stock-api stopped cleanly")
		return nil
	}
}
