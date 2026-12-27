package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"o2stock-crawler/internal/config"
	"o2stock-crawler/internal/db"
	"o2stock-crawler/internal/db/repositories"
	"o2stock-crawler/internal/logger"
	"o2stock-crawler/internal/service"
	"o2stock-crawler/internal/version"
)

const appName = "o2stock-crawler-tx"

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
		slog.Error("tx crawler exited with error", slog.Any("err", err))
		return 1
	}
	return 0
}

func runTask() error {

	if len(os.Args) < 2 {
		printUsage()
		return fmt.Errorf("未指定子命令")
	}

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

	command := os.Args[1]
	switch command {
	case "tx-nba":
		today := time.Now().Format("2006-01-02")
		date := today
		flag := 2
		noSeason := false

		for i := 2; i < len(os.Args); i++ {
			arg := os.Args[i]
			if arg == "--no-season" {
				noSeason = true
			} else if !strings.HasPrefix(arg, "-") && date == today {
				date = arg
				flag = 1
			}
		}

		txService := service.NewTxNBAService(database)
		pids, err := txService.CrawlDailyStats(ctx, date, flag)
		if err != nil {
			return fmt.Errorf("抓取腾讯 NBA 数据失败: %w", err)
		}

		if !noSeason && len(pids) > 0 {
			if err := txService.SyncPlayerSeasonStats(ctx, pids); err != nil {
				slog.ErrorContext(ctx, "同步球员赛季统计失败", slog.Any("err", err))
			}
		}

		taskStatusRepo := repositories.NewTaskStatusRepository(database.DB)
		if err := taskStatusRepo.Upsert(ctx, appName, time.Now()); err != nil {
			slog.ErrorContext(ctx, "更新任务状态失败", slog.String("task", appName), slog.Any("err", err))
		} else {
			slog.Info("更新任务状态成功", slog.String("task", appName))
		}

	case "tx-nba-players":
		playerIDs := []uint{}
		if len(os.Args) >= 3 {
			for id := range strings.SplitSeq(os.Args[2], ",") {
				playerID, _ := strconv.Atoi(id)
				if playerID > 0 {
					playerIDs = append(playerIDs, uint(playerID))
				}
			}
		}
		if len(playerIDs) == 0 {
			return fmt.Errorf("未指定球员 ID")
		}
		txService := service.NewTxNBAService(database)
		if err := txService.SyncPlayerSeasonStats(ctx, playerIDs); err != nil {
			return fmt.Errorf("同步球员赛季统计失败: %w", err)
		}

	case "tx-sync-players":
		teamID := ""
		if len(os.Args) >= 3 {
			teamID = os.Args[2]
		}
		txService := service.NewTxNBAService(database)
		if err := txService.SyncPlayers(ctx, teamID); err != nil {
			return fmt.Errorf("同步腾讯球员数据失败: %w", err)
		}

	case "tx-player-age":
		playerIDs := []uint{}
		if len(os.Args) >= 3 {
			for id := range strings.SplitSeq(os.Args[2], ",") {
				playerID, _ := strconv.Atoi(id)
				if playerID > 0 {
					playerIDs = append(playerIDs, uint(playerID))
				}
			}
		}
		txService := service.NewTxNBAService(database)
		if err := txService.SyncPlayerAge(ctx, playerIDs); err != nil {
			return fmt.Errorf("补充球员年龄失败: %w", err)
		}

	default:
		printUsage()
		return fmt.Errorf("未知命令: %s", command)
	}
	return nil
}

func printUsage() {
	fmt.Println("Usage: o2stock-crawler-tx <command> [args]")
	fmt.Println("Commands:")
	fmt.Println("  tx-nba [date] [--no-season]  Crawl daily stats and sync player season stats")
	fmt.Println("  tx-nba-players [playerIDs]   Sync players' season stats")
	fmt.Println("  tx-sync-players [teamID]     Sync player/team data from Tencent")
	fmt.Println("  tx-player-age [txPlayerIDs]  Sync player age from Tencent (no txPlayerIDs = all tx_player_id>0)")
}
