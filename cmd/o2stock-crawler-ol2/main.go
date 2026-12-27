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
	"o2stock-crawler/internal/consts"
	"o2stock-crawler/internal/crawler"
	"o2stock-crawler/internal/db"
	"o2stock-crawler/internal/db/repositories"
	"o2stock-crawler/internal/logger"
	"o2stock-crawler/internal/service"
	"o2stock-crawler/internal/utils"
	"o2stock-crawler/internal/version"
	"o2stock-crawler/internal/wechat"
)

const appName = "o2stock-crawler-ol2"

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
		slog.Error("crawler exited with error", slog.Any("err", err))
		return 1
	}
	return 0
}

func runTask() error {

	cfg, err := crawler.LoadConfigFromEnv()
	if err != nil {
		return fmt.Errorf("加载配置失败: %w", err)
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

	client := crawler.NewClient(cfg)

	if len(os.Args) < 2 {
		if err := runOnce(ctx, client, database); err != nil {
			return fmt.Errorf("一次性抓取失败: %w", err)
		}
		return nil
	}

	command := os.Args[1]
	switch command {
	case "item":
		itemIDs, err := runItemOnce(ctx, client, database)
		if err != nil {
			return fmt.Errorf("抓取道具失败: %w", err)
		}
		wxConfig := config.LoadWechatConfigFromEnv()
		if len(itemIDs) > 0 && wxConfig.AppID != "" && wxConfig.AppSecret != "" {
			wc := wechat.NewClient(wxConfig)
			notifySvc := service.NewPriceNotifyService(database, wc)
			if err := notifySvc.RunForItemIDs(ctx, itemIDs); err != nil {
				slog.ErrorContext(ctx, "道具价格订阅通知执行失败", slog.Any("err", err))
			}
		}

	case "run-once":
		if err := runOnce(ctx, client, database); err != nil {
			return fmt.Errorf("一次性抓取失败: %w", err)
		}

	case "loop":
		interval := time.Hour
		if len(os.Args) >= 3 {
			if d, err := time.ParseDuration(os.Args[2]); err == nil {
				interval = d
			}
		}
		runLoop(ctx, client, database, interval)

	default:
		return fmt.Errorf("未知命令: %s", command)
	}
	return nil
}

func runLoop(ctx context.Context, client *crawler.Client, database *db.DB, interval time.Duration) {
	slog.Info("开始循环抓取", slog.Duration("interval", interval))
	for {
		now := time.Now()
		if utils.IsOl2CrawlerSleepTime(now) {
			nextRun := getNextRunTime(now)
			slog.Info("当前在禁止抓取时段，等待下次抓取", slog.String("next_run", nextRun.Format("15:04:05")))
			select {
			case <-ctx.Done():
				slog.Info("循环抓取因收到终止信号而退出")
				return
			case <-time.After(time.Until(nextRun)):
			}
			continue
		}

		if err := runOnce(ctx, client, database); err != nil {
			slog.ErrorContext(ctx, "循环抓取失败", slog.Any("err", err))
		}

		select {
		case <-ctx.Done():
			slog.Info("循环抓取因收到终止信号而退出")
			return
		case <-time.After(interval):
		}
	}
}

func runOnce(ctx context.Context, client *crawler.Client, database *db.DB) error {
	if utils.IsOl2CrawlerSleepTime(time.Now()) {
		slog.Info("当前时间在禁止抓取时段，跳过数据抓取")
		return nil
	}

	slog.Info("开始按球队抓取球员数据", slog.Int("team_count", len(consts.AllCrawlTeamIDs)))
	snapshotService := service.NewSnapshotService(database)
	crawledPlayerIDs := make(map[uint]struct{})

	for i, teamId := range consts.AllCrawlTeamIDs {
		teamName := consts.TeamIDToName[teamId]
		if teamName == "" {
			teamName = "未知"
		}

		maxPages := 1
		if teamId != consts.TeamIDFreeAgent {
			maxPages = 2
		}

		ids, err := fetchTeamRoster(ctx, client, snapshotService, teamId, teamName, maxPages)
		if err != nil {
			slog.ErrorContext(ctx, "抓取球队失败",
				slog.String("team", teamName),
				slog.Int("team_id", teamId),
				slog.Any("err", err),
			)
			return err
		}
		for _, id := range ids {
			crawledPlayerIDs[id] = struct{}{}
		}

		if i < len(consts.AllCrawlTeamIDs)-1 {
			slog.Debug("等待下一支球队抓取", slog.Int("wait_seconds", 10))
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(10 * time.Second):
			}
		}
	}

	slog.Info("按球队抓取球员数据完成", slog.Int("player_count", len(crawledPlayerIDs)))

	flatIDs := make([]uint, 0, len(crawledPlayerIDs))
	for id := range crawledPlayerIDs {
		flatIDs = append(flatIDs, id)
	}

	playersService := service.NewPlayersService(database)

	if err := playersService.SyncAllPlayersPriceChanges(ctx, flatIDs); err != nil {
		slog.ErrorContext(ctx, "同步球员涨跌幅失败", slog.Any("err", err))
	}

	if isPowerCalculationWindow(time.Now()) {
		if err := playersService.CalculateAndSyncPower(ctx); err != nil {
			slog.ErrorContext(ctx, "同步球员战力值失败", slog.Any("err", err))
		}
	}

	wxConfig := config.LoadWechatConfigFromEnv()
	var notifySvc *service.PriceNotifyService
	if wxConfig.AppID != "" && wxConfig.AppSecret != "" {
		wc := wechat.NewClient(wxConfig)
		notifySvc = service.NewPriceNotifyService(database, wc)
		if err := notifySvc.RunForPlayerIDs(ctx, flatIDs); err != nil {
			slog.ErrorContext(ctx, "球员价格订阅通知执行失败", slog.Any("err", err))
		}
	}

	itemIDs, err := runItemOnce(ctx, client, database)
	if err != nil {
		slog.ErrorContext(ctx, "抓取道具失败", slog.Any("err", err))
		return err
	}
	if notifySvc != nil && len(itemIDs) > 0 {
		if err := notifySvc.RunForItemIDs(ctx, itemIDs); err != nil {
			slog.ErrorContext(ctx, "道具价格订阅通知执行失败", slog.Any("err", err))
		}
	}

	taskStatusRepo := repositories.NewTaskStatusRepository(database.DB)
	if err := taskStatusRepo.Upsert(ctx, appName, time.Now()); err != nil {
		slog.ErrorContext(ctx, "更新任务状态失败", slog.String("task", appName), slog.Any("err", err))
	} else {
		slog.Info("更新任务状态成功", slog.String("task", appName))
	}

	return nil
}

func runItemOnce(ctx context.Context, client *crawler.Client, database *db.DB) ([]uint, error) {
	slog.Info("开始抓取道具数据")
	resp, err := client.FetchItemList(ctx)
	if err != nil {
		return nil, err
	}
	list := client.ParseItemList(resp.Data.ItemList)
	if len(list) == 0 {
		slog.Info("抓取道具完成", slog.Int("count", 0))
		return nil, nil
	}

	now := time.Now()
	itemSvc := service.NewItemSnapshotService(database)
	if err := itemSvc.SaveItemSnapshot(ctx, list, now); err != nil {
		return nil, err
	}
	if err := itemSvc.SyncAllItemsPriceChanges(ctx, now.Format("200601021504")); err != nil {
		slog.ErrorContext(ctx, "同步道具涨跌幅失败", slog.Any("err", err))
	}
	itemIDs := make([]uint, 0, len(list))
	for i := range list {
		itemIDs = append(itemIDs, list[i].ItemID)
	}
	slog.Info("抓取道具完成", slog.Int("count", len(list)))
	return itemIDs, nil
}

func fetchTeamRoster(ctx context.Context, client *crawler.Client, snapshotService *service.SnapshotService, teamId int, teamName string, maxPages int) ([]uint, error) {
	slog.Info("开始抓取球队球员数据",
		slog.String("team", teamName),
		slog.Int("team_id", teamId),
		slog.Int("max_pages", maxPages),
	)

	var playerIDs []uint
	for page := 1; page <= maxPages; page++ {
		resp, err := client.FetchRoster(ctx, teamId, page)
		if err != nil {
			return nil, err
		}

		rosterList := client.ParseRosterItemList(resp.Data.RosterList)
		if len(resp.Data.RosterList) > 0 && len(rosterList) == 0 {
			return nil, fmt.Errorf("球队 %d 第 %d 页无有效球员 ID 或等级", teamId, page)
		}
		hasMore := resp.Data.HasMore

		slog.Info("抓取球队分页成功",
			slog.String("team", teamName),
			slog.Int("page", page),
			slog.Int("count", len(rosterList)),
			slog.Bool("has_more", hasMore),
		)

		now := time.Now()
		if err := snapshotService.SaveSnapshot(ctx, rosterList, now); err != nil {
			slog.ErrorContext(ctx, "保存球队分页数据失败",
				slog.String("team", teamName),
				slog.Int("page", page),
				slog.Any("err", err),
			)
			return nil, err
		}
		for i := range rosterList {
			playerIDs = append(playerIDs, rosterList[i].PlayerID)
		}
		slog.Debug("保存球队分页数据成功",
			slog.String("team", teamName),
			slog.Int("page", page),
			slog.Int("count", len(rosterList)),
			slog.String("snapshot_time", now.Format(time.RFC3339)),
		)

		if !hasMore || page >= maxPages {
			break
		}
	}
	return playerIDs, nil
}

func isPowerCalculationWindow(t time.Time) bool {
	return t.Hour() == 15
}

func getNextRunTime(now time.Time) time.Time {
	if utils.IsOl2CrawlerSleepTime(now) {
		cst := time.FixedZone("CST", 8*3600)
		nowCST := now.In(cst)
		return time.Date(nowCST.Year(), nowCST.Month(), nowCST.Day(), 8, 0, 0, 0, cst)
	}
	return now
}
