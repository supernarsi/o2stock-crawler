package service

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"o2stock-crawler/internal/db"
	"o2stock-crawler/internal/db/repositories"
	"o2stock-crawler/internal/entity"
	"o2stock-crawler/internal/wechat"
)

const lineupNotifyWorkers = 5

// LineupNotifyService 阵容推荐推送服务
type LineupNotifyService struct {
	db            *db.DB
	wechat        *wechat.Client
	subscribeRepo *repositories.LineupSubscribeRepository
	recommendRepo *repositories.LineupRecommendationRepository
	userRepo      *repositories.UserRepository
}

func NewLineupNotifyService(database *db.DB, wc *wechat.Client) *LineupNotifyService {
	return &LineupNotifyService{
		db:            database,
		wechat:        wc,
		subscribeRepo: repositories.NewLineupSubscribeRepository(database.DB),
		recommendRepo: repositories.NewLineupRecommendationRepository(database.DB),
		userRepo:      repositories.NewUserRepository(database.DB),
	}
}

// RunDailyNotify 执行每日阵容推荐推送
func (s *LineupNotifyService) RunDailyNotify(ctx context.Context) error {
	slog.InfoContext(ctx, "start daily lineup notify", slog.String("module", "lineup_notify"))

	// 1. 获取当日 Rank=1 的 AI 推荐阵容
	todayStr := time.Now().Format("2006-01-02")
	recs, err := s.recommendRepo.GetByDatesAndType(ctx, []string{todayStr}, entity.LineupRecommendationTypeAIRecommended)
	if err != nil {
		return fmt.Errorf("get today's recommendation: %w", err)
	}

	var targetRec *entity.LineupRecommendation
	for i := range recs {
		if recs[i].Rank == 1 {
			targetRec = &recs[i]
			break
		}
	}

	if targetRec == nil {
		slog.InfoContext(ctx, "no rank-1 AI recommendation today, skip notify",
			slog.String("module", "lineup_notify"),
			slog.String("date", todayStr),
		)
		return nil
	}

	// 2. 获取所有活跃订阅用户
	subs, err := s.subscribeRepo.GetActiveSubscribers(ctx)
	if err != nil {
		return fmt.Errorf("get active subscribers: %w", err)
	}
	if len(subs) == 0 {
		slog.InfoContext(ctx, "no active lineup subscribers, skip notify", slog.String("module", "lineup_notify"))
		return nil
	}

	uids := make([]uint, 0, len(subs))
	for _, sub := range subs {
		uids = append(uids, sub.UserID)
	}

	// 3. 获取用户 OpenID
	userMap, err := s.userRepo.GetByIDs(ctx, uids)
	if err != nil {
		return fmt.Errorf("get users: %w", err)
	}

	// 4. 并发推送
	cfg := s.wechat.GetConfig()
	templateID := cfg.LineupSubscribeTemplateID
	page := cfg.LineupSubscribePage

	var successCount atomic.Int32
	sem := make(chan struct{}, lineupNotifyWorkers)
	var wg sync.WaitGroup

	for _, sub := range subs {
		user, ok := userMap[sub.UserID]
		if !ok || user.WxOpenID == "" {
			continue
		}

		wg.Add(1)
		go func(openid string, uid uint) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-sem }()

			if err := s.wechat.SendLineupNotifyWithContext(ctx, openid, templateID, page, targetRec.TotalPredictedPower); err != nil {
				slog.ErrorContext(ctx, "send lineup notify failed",
					slog.String("module", "lineup_notify"),
					slog.Uint64("user_id", uint64(uid)),
					slog.Any("err", err),
				)
				return
			}

			// 推送成功，更新统计信息
			if err := s.subscribeRepo.UpdatePushStats(ctx, uid); err != nil {
				slog.ErrorContext(ctx, "update lineup push stats failed",
					slog.String("module", "lineup_notify"),
					slog.Uint64("user_id", uint64(uid)),
					slog.Any("err", err),
				)
			} else {
				successCount.Add(1)
			}
		}(user.WxOpenID, sub.UserID)
	}

	wg.Wait()
	if err := ctx.Err(); err != nil {
		return err
	}
	slog.InfoContext(ctx, "daily lineup notify completed",
		slog.String("module", "lineup_notify"),
		slog.Int("success", int(successCount.Load())),
		slog.Int("total", len(subs)),
	)

	return nil
}
