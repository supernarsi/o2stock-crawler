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
	"o2stock-crawler/internal/logger"
	"o2stock-crawler/internal/service"
	"o2stock-crawler/internal/version"
)

const appName = "o2stock-player-extra"

func main() {
	if len(os.Args) > 1 && (os.Args[1] == "--version" || os.Args[1] == "-v") {
		fmt.Printf("%s %s\n", appName, version.String())
		return
	}
	os.Exit(run())
}

func run() int {
	args := os.Args[1:]
	if len(args) > 0 && (args[0] == "-h" || args[0] == "--help" || args[0] == "help") {
		printUsage()
		return 0
	}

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

	if err := runTask(args); err != nil {
		slog.Error("player-extra exited with error", slog.Any("err", err))
		return 1
	}
	return 0
}

func runTask(args []string) error {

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

	playersService := service.NewPlayersService(database)

	if len(args) > 0 && args[0] == "import-detail-json" {
		dataDir := "docs/data/player_detail_json/team_data"
		if len(args) >= 2 && strings.TrimSpace(args[1]) != "" {
			dataDir = strings.TrimSpace(args[1])
		}

		start := time.Now()
		slog.Info("开始导入球员 detail_json", slog.String("data_dir", dataDir))
		stats, err := playersService.ImportPlayerDetailJSONFromDir(ctx, dataDir)
		if err != nil {
			return fmt.Errorf("导入 detail_json 失败: %w", err)
		}
		slog.Info("detail_json 导入完成",
			slog.Int("updated", stats.Updated),
			slog.Int("not_found", stats.NotFound),
			slog.Int("invalid", stats.Invalid),
			slog.Duration("elapsed", time.Since(start)),
		)
		return nil
	}

	// 默认执行同步；兼容两种输入：
	// 1) o2stock-player-extra sync [id1,id2 ...]
	// 2) o2stock-player-extra [id1,id2 ...]
	var playerIDArgs []string
	if len(args) > 0 && args[0] == "sync" {
		playerIDArgs = args[1:]
	} else {
		playerIDArgs = args
	}

	playerIDs, err := parsePlayerIDs(playerIDArgs)
	if err != nil {
		printUsage()
		return fmt.Errorf("参数解析失败: %w", err)
	}

	slog.Info("开始执行球员扩展信息及徽章同步任务", slog.Int("target_count", len(playerIDs)))
	start := time.Now()

	if err := playersService.SyncPlayerExtraAndBadges(ctx, playerIDs); err != nil {
		return fmt.Errorf("同步失败: %w", err)
	}

	slog.Info("球员扩展信息及徽章同步完成", slog.Duration("elapsed", time.Since(start)))
	return nil
}

func parsePlayerIDs(args []string) ([]uint, error) {
	playerIDs := make([]uint, 0)
	for _, arg := range args {
		for idStr := range strings.SplitSeq(arg, ",") {
			idStr = strings.TrimSpace(idStr)
			if idStr == "" {
				continue
			}
			id, err := strconv.Atoi(idStr)
			if err != nil || id <= 0 {
				return nil, fmt.Errorf("非法球员 ID: %q", idStr)
			}
			playerIDs = append(playerIDs, uint(id))
		}
	}
	return playerIDs, nil
}

func printUsage() {
	fmt.Println("用法: o2stock-player-extra [command] [args]")
	fmt.Println()
	fmt.Println("命令:")
	fmt.Println("  import-detail-json [dataDir]   导入 dataDir 中的 detail_json 到 players.detail_json（默认 docs/data/player_detail_json/team_data）")
	fmt.Println("  sync [playerIDs...]            同步球员扩展信息与徽章（支持逗号分隔或空格分隔）")
	fmt.Println()
	fmt.Println("兼容写法:")
	fmt.Println("  o2stock-player-extra 1001,1002 1003")
}
