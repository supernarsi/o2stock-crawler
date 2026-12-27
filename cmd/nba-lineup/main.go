package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"o2stock-crawler/internal/config"
	"o2stock-crawler/internal/db"
	"o2stock-crawler/internal/entity"
	"o2stock-crawler/internal/logger"
	"o2stock-crawler/internal/service"
	"o2stock-crawler/internal/version"
	"o2stock-crawler/internal/wechat"
)

const appName = "nba-lineup"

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
		slog.Error("nba-lineup exited with error", slog.Any("err", err))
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
	if err := ensureNBALineupTables(database); err != nil {
		return fmt.Errorf("初始化 NBA 相关表失败: %w", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	svc := service.NewLineupRecommendService(database)

	switch os.Args[1] {
	case "import":
		if len(os.Args) < 3 {
			return fmt.Errorf("用法: nba-lineup import <dataDir>")
		}
		dataDir := os.Args[2]
		if err := svc.ImportGameData(ctx, dataDir); err != nil {
			return fmt.Errorf("导入数据失败: %w", err)
		}

	case "recommend":
		var gameDate time.Time
		if len(os.Args) >= 3 {
			gameDateStr, parseErr := parseGameDateArg(os.Args[2])
			if parseErr != nil {
				return fmt.Errorf("日期参数错误: %w", parseErr)
			}
			gameDate, err = time.Parse("2006-01-02", gameDateStr)
			if err != nil {
				return fmt.Errorf("日期解析错误: %w", err)
			}
		} else {
			gameDate = time.Now().AddDate(0, 0, 1) // 默认明天
		}
		if err := svc.GenerateRecommendation(ctx, gameDate.Format("2006-01-02")); err != nil {
			return fmt.Errorf("推荐失败: %w", err)
		}

	case "backtest":
		if len(os.Args) < 3 {
			return fmt.Errorf("用法: nba-lineup backtest <gameDate>")
		}
		gameDate, err := parseGameDateArg(os.Args[2])
		if err != nil {
			return fmt.Errorf("日期参数错误: %w", err)
		}
		if err := svc.RunBacktest(ctx, gameDate, 3); err != nil {
			return fmt.Errorf("回测失败: %w", err)
		}

	case "notify":
		wxCfg := config.LoadWechatConfigFromEnv()
		wxClient := wechat.NewClient(wxCfg)
		notifySvc := service.NewLineupNotifyService(database, wxClient)
		if err := notifySvc.RunDailyNotify(ctx); err != nil {
			return fmt.Errorf("阵容推送失败: %w", err)
		}

	default:
		printUsage()
		return fmt.Errorf("未知命令: %s", os.Args[1])
	}
	return nil
}

func printUsage() {
	fmt.Println("用法: nba-lineup <command> [args]")
	fmt.Println()
	fmt.Println("命令:")
	fmt.Println("  import <dataDir>      兼容旧 JSON 导入；会同时回填 nba_player_salary")
	fmt.Println("                        dataDir 下需要有 today_nba_total_prepare.json")
	fmt.Println("  recommend [date]      自动抓官方赛程并生成指定日期推荐阵容（默认明日）")
	fmt.Println("  backtest <date>       基于 player_game_stats 回测并输出真实最优 Top3")
	fmt.Println("  notify                对已订阅用户发送每日 NBA 阵容推荐推送")
	fmt.Println()
	fmt.Println("示例:")
	fmt.Println("  go run ./cmd/nba-lineup recommend 2026-03-04")
	fmt.Println("  go run ./cmd/nba-lineup backtest 2026-03-04")
}

func parseGameDateArg(value string) (string, error) {
	gameDate := strings.TrimSpace(value)
	if gameDate == "" {
		return "", fmt.Errorf("gameDate 不能为空")
	}
	if _, err := time.Parse("2006-01-02", gameDate); err != nil {
		return "", fmt.Errorf("gameDate 必须是 YYYY-MM-DD")
	}
	return gameDate, nil
}

func ensureNBALineupTables(database *db.DB) error {
	return database.AutoMigrate(
		&entity.NBAPlayerSalary{},
		&entity.NBAGameInjurySnapshot{},
	)
}
