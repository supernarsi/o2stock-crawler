package service

import (
	"context"
	"fmt"
	"log/slog"

	"o2stock-crawler/internal/config"
	"o2stock-crawler/internal/db"
	"o2stock-crawler/internal/db/repositories"
	"o2stock-crawler/internal/entity"
	"o2stock-crawler/internal/wechat"
)

type FeedbackService struct {
	db       *db.DB
	dbConfig *db.Config
	repo     repositories.FeedbackRepositoryInterface
	userRepo repositories.UserRepositoryInterface
	wxClient *wechat.Client
}

func NewFeedbackService(db *db.DB, dbConfig *db.Config, repo repositories.FeedbackRepositoryInterface, userRepo repositories.UserRepositoryInterface) *FeedbackService {
	var wxClient *wechat.Client
	if dbConfig != nil {
		wxClient = wechat.NewClient(config.WechatConfig{
			AppID:     dbConfig.WxAppID,
			AppSecret: dbConfig.WxAppSecret,
		})
	}
	return &FeedbackService{
		db:       db,
		dbConfig: dbConfig,
		repo:     repo,
		userRepo: userRepo,
		wxClient: wxClient,
	}
}

func (s *FeedbackService) SubmitFeedback(ctx context.Context, uid uint, code, content, appVersion string, ip []byte, os uint8) error {
	if content == "" {
		return fmt.Errorf("feedback content cannot be empty")
	}

	var wxOpenID string

	if uid > 0 {
		user, err := s.userRepo.GetByID(ctx, uid)
		if err == nil && user != nil {
			wxOpenID = user.WxOpenID
		} else {
			slog.WarnContext(ctx, "submit feedback: failed to get user by id",
				slog.String("module", "feedback"),
				slog.Uint64("user_id", uint64(uid)),
				slog.Any("err", err),
			)
		}
	} else if code != "" && s.wxClient != nil {
		wxResp, err := s.wxClient.Code2Session(ctx, code)
		if err == nil && wxResp != nil {
			wxOpenID = wxResp.OpenID
		} else {
			slog.WarnContext(ctx, "submit feedback: failed to get openid from code",
				slog.String("module", "feedback"),
				slog.Any("err", err),
			)
		}
	}

	feedback := &entity.Feedback{
		UID:        uid,
		WxOpenID:   wxOpenID,
		Content:    content,
		AppVersion: appVersion,
		IP:         ip,
		OS:         os,
	}

	if err := s.repo.Create(ctx, feedback); err != nil {
		return fmt.Errorf("service submit feedback: %w", err)
	}

	return nil
}
