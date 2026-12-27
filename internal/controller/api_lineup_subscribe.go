package controller

import (
	"log/slog"
	"net/http"

	"o2stock-crawler/internal/middleware"
)

// SubscribeLineup 订阅或取消订阅今日阵容推荐
func (a *API) SubscribeLineup() http.HandlerFunc {
	return middleware.API(func(r *http.Request) (any, *middleware.APIError) {
		var req struct {
			Subscribe *bool `json:"subscribe"`
		}
		if err := middleware.DecodeJSONBody(r, &req); err != nil {
			return nil, &middleware.APIError{
				Status: http.StatusBadRequest,
				Code:   http.StatusBadRequest,
				Msg:    "invalid request body",
			}
		}

		ctx := r.Context()
		userID, ok := GetUserIDFromContext(ctx)
		if !ok {
			return nil, &middleware.APIError{
				Status: http.StatusUnauthorized,
				Code:   http.StatusUnauthorized,
				Msg:    "need login",
			}
		}

		if req.Subscribe == nil {
			return nil, &middleware.APIError{Status: http.StatusBadRequest, Code: http.StatusBadRequest, Msg: "missing subscribe"}
		}
		var status uint8
		if *req.Subscribe {
			status = 1
		}

		if err := a.lineupService.UpdateSubscription(ctx, userID, status); err != nil {
			slog.ErrorContext(ctx, "update lineup subscription failed",
				slog.String("module", "lineup"),
				slog.Uint64("user_id", uint64(userID)),
				slog.Any("err", err),
			)
			return nil, &middleware.APIError{
				Status: http.StatusInternalServerError,
				Code:   http.StatusInternalServerError,
				Msg:    "failed to update subscription",
			}
		}

		return map[string]any{"subscribed": status == 1}, nil
	})
}
