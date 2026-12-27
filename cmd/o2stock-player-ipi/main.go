package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"o2stock-crawler/internal/config"
	"o2stock-crawler/internal/db"
	"o2stock-crawler/internal/db/repositories"
	"o2stock-crawler/internal/logger"
	"o2stock-crawler/internal/service"
	"o2stock-crawler/internal/version"
)

const appName = "o2stock-player-ipi"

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
		slog.Error("加载环境变量文件失败", slog.Any("err", envErr))
		return 1
	}
	slog.Info("starting task",
		slog.String("version", version.String()),
		slog.String("env_path", envRes.Path),
		slog.String("env_source", envRes.Source),
		slog.String("log_sink", sink),
	)

	if err := runTask(); err != nil {
		slog.Error("player-ipi exited with error", slog.Any("err", err))
		return 1
	}
	return 0
}

func runTask() error {

	dbCfg, err := db.LoadConfigFromEnv()
	if err != nil {
		return fmt.Errorf("加载数据库配置失败: %w", err)
	}

	database, err := db.Open(dbCfg)
	if err != nil {
		return fmt.Errorf("打开数据库失败: %w", err)
	}
	defer database.Close()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	ipiCfg := config.LoadIPIConfigFromEnv()
	slog.Info("loaded IPI config",
		slog.String("season", ipiCfg.Season),
		slog.Float64("w_sperf", ipiCfg.Weights.SPerf),
		slog.Float64("w_vgap", ipiCfg.Weights.VGap),
		slog.Float64("w_mgrowth", ipiCfg.Weights.MGrowth),
		slog.Int("history_days", ipiCfg.HistoryDays),
	)

	ipiService := service.NewIPIServiceWithConfig(database, ipiCfg)
	ipiRepo := repositories.NewIPIRepository(database.DB)

	slog.Info("开始执行 IPI 批量计算")
	start := time.Now()

	results, err := ipiService.BatchCalcIPI(ctx, nil)
	if err != nil {
		return fmt.Errorf("IPI 批量计算失败: %w", err)
	}

	if len(results) == 0 {
		return fmt.Errorf("IPI 批次为空，保留上次成功时间，请核对赛季 %s 和数据完整性", ipiCfg.Season)
	}
	calculatedAt := time.Now()
	if err := ipiRepo.SaveBatch(ctx, results, calculatedAt); err != nil {
		return fmt.Errorf("写入 player_ipi 失败: %w", err)
	}

	taskStatusRepo := repositories.NewTaskStatusRepository(database.DB)
	if err := taskStatusRepo.Upsert(ctx, appName, time.Now()); err != nil {
		slog.ErrorContext(ctx, "更新任务状态失败", slog.String("task", appName), slog.Any("err", err))
	} else {
		slog.Info("更新任务状态成功", slog.String("task", appName))
	}

	slog.Info("IPI 批量计算完成",
		slog.Duration("elapsed", time.Since(start)),
		slog.Int("rows", len(results)),
		slog.String("calculated_at", calculatedAt.Format(time.RFC3339)),
	)
	return nil
}
