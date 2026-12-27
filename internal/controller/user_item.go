package controller

import (
	"log/slog"
	"net/http"
	"strings"
	"time"

	"o2stock-crawler/api"
	"o2stock-crawler/internal/dto"
	"o2stock-crawler/internal/middleware"
)

// ItemIn 标记购买道具接口
func (a *API) ItemIn() http.HandlerFunc {
	return middleware.API(func(r *http.Request) (any, *middleware.APIError) {
		ctx := r.Context()
		userID, ok := GetUserIDFromContext(ctx)
		if !ok {
			return nil, &middleware.APIError{Status: http.StatusUnauthorized, Code: http.StatusUnauthorized, Msg: "unauthorized"}
		}

		var req api.ItemInReq
		if err := middleware.DecodeJSONBody(r, &req); err != nil {
			return nil, &middleware.APIError{Status: http.StatusBadRequest, Code: http.StatusBadRequest, Msg: "无效的请求体"}
		}

		if req.ItemID == 0 {
			return nil, &middleware.APIError{Status: http.StatusBadRequest, Code: http.StatusBadRequest, Msg: "missing item_id"}
		}
		if req.Num == 0 {
			return nil, &middleware.APIError{Status: http.StatusBadRequest, Code: http.StatusBadRequest, Msg: "missing num"}
		}
		if req.Cost == 0 {
			return nil, &middleware.APIError{Status: http.StatusBadRequest, Code: http.StatusBadRequest, Msg: "missing cost"}
		}

		dt, err := time.Parse("2006-01-02", req.Dt)
		if err != nil {
			return nil, &middleware.APIError{Status: http.StatusBadRequest, Code: http.StatusBadRequest, Msg: "invalid dt format, expected: 2006-01-02"}
		}

		notifyType := req.NotifyType
		if notifyType > 2 {
			notifyType = 0
		}

		if err := a.userItemService.ItemIn(ctx, userID, req.ItemID, req.Num, req.Cost, dt, notifyType); err != nil {
			slog.ErrorContext(ctx, "item in failed",
				slog.String("module", "user_item"),
				slog.Uint64("user_id", uint64(userID)),
				slog.Uint64("item_id", uint64(req.ItemID)),
				slog.Any("err", err),
			)
			return nil, &middleware.APIError{Status: http.StatusInternalServerError, Code: http.StatusInternalServerError, Msg: "操作失败，请稍后重试"}
		}
		return nil, nil
	})
}

// ItemOut 标记出售道具接口（指定持仓记录）
func (a *API) ItemOut() http.HandlerFunc {
	return middleware.API(func(r *http.Request) (any, *middleware.APIError) {
		ctx := r.Context()
		userID, ok := GetUserIDFromContext(ctx)
		if !ok {
			return nil, &middleware.APIError{Status: http.StatusUnauthorized, Code: http.StatusUnauthorized, Msg: "unauthorized"}
		}

		var req api.ItemOutReq
		if err := middleware.DecodeJSONBody(r, &req); err != nil {
			return nil, &middleware.APIError{Status: http.StatusBadRequest, Code: http.StatusBadRequest, Msg: "invalid request body: " + err.Error()}
		}

		if req.OwnID == 0 {
			return nil, &middleware.APIError{Status: http.StatusBadRequest, Code: http.StatusBadRequest, Msg: "missing own_id"}
		}
		if req.ItemID == 0 {
			return nil, &middleware.APIError{Status: http.StatusBadRequest, Code: http.StatusBadRequest, Msg: "missing item_id"}
		}
		if req.Cost == 0 {
			return nil, &middleware.APIError{Status: http.StatusBadRequest, Code: http.StatusBadRequest, Msg: "missing cost"}
		}

		dt, err := time.Parse("2006-01-02", req.Dt)
		if err != nil {
			return nil, &middleware.APIError{Status: http.StatusBadRequest, Code: http.StatusBadRequest, Msg: "invalid dt format, expected: 2006-01-02"}
		}

		if err := a.userItemService.ItemOut(ctx, userID, req.OwnID, req.ItemID, req.Cost, dt); err != nil {
			slog.WarnContext(ctx, "item out failed",
				slog.String("module", "user_item"),
				slog.Uint64("user_id", uint64(userID)),
				slog.Uint64("own_id", uint64(req.OwnID)),
				slog.Any("err", err),
			)
			if strings.Contains(err.Error(), "not found") {
				return nil, &middleware.APIError{Status: http.StatusOK, Code: -1, Msg: "未找到持有记录"}
			}
			if strings.Contains(err.Error(), "mismatch") {
				return nil, &middleware.APIError{Status: http.StatusOK, Code: -1, Msg: "数据不匹配"}
			}
			if strings.Contains(err.Error(), "not sellable") {
				return nil, &middleware.APIError{Status: http.StatusOK, Code: -1, Msg: "不可出售"}
			}
			return nil, &middleware.APIError{Status: http.StatusInternalServerError, Code: http.StatusInternalServerError, Msg: "操作失败，请稍后重试"}
		}
		return nil, nil
	})
}

// UserItems 获取用户拥有道具列表
func (a *API) UserItems() http.HandlerFunc {
	return middleware.API(func(r *http.Request) (any, *middleware.APIError) {
		ctx := r.Context()
		userID, ok := GetUserIDFromContext(ctx)
		if !ok {
			return nil, &middleware.APIError{Status: http.StatusUnauthorized, Code: http.StatusUnauthorized, Msg: "unauthorized"}
		}

		rosters, err := a.userItemService.GetUserItems(ctx, userID)
		if err != nil {
			slog.ErrorContext(ctx, "get user items failed",
				slog.String("module", "user_item"),
				slog.Uint64("user_id", uint64(userID)),
				slog.Any("err", err),
			)
			return nil, &middleware.APIError{Status: http.StatusInternalServerError, Code: http.StatusInternalServerError, Msg: "查询持有道具失败，请稍后重试"}
		}
		return api.UserItemsRes{Rosters: rosters}, nil
	})
}

// ItemPriceNotify 修改道具价格订阅
func (a *API) ItemPriceNotify() http.HandlerFunc {
	return middleware.API(func(r *http.Request) (any, *middleware.APIError) {
		ctx := r.Context()
		userID, ok := GetUserIDFromContext(ctx)
		if !ok {
			return nil, &middleware.APIError{Status: http.StatusUnauthorized, Code: http.StatusUnauthorized, Msg: "unauthorized"}
		}

		var req api.ItemPriceNotifyReq
		if err := middleware.DecodeJSONBody(r, &req); err != nil {
			return nil, &middleware.APIError{Status: http.StatusBadRequest, Code: http.StatusBadRequest, Msg: "invalid request body: " + err.Error()}
		}
		if req.ItemID == 0 {
			return nil, &middleware.APIError{Status: http.StatusBadRequest, Code: http.StatusBadRequest, Msg: "missing item_id"}
		}
		if req.NotifyType > 2 {
			return nil, &middleware.APIError{Status: http.StatusBadRequest, Code: http.StatusBadRequest, Msg: "invalid notify_type"}
		}

		err := a.userItemService.SetItemNotify(ctx, userID, req.ItemID, req.NotifyType)
		if err != nil {
			slog.WarnContext(ctx, "set item notify failed",
				slog.String("module", "user_item"),
				slog.Uint64("user_id", uint64(userID)),
				slog.Uint64("item_id", uint64(req.ItemID)),
				slog.Any("err", err),
			)
			if strings.Contains(err.Error(), "未找到可修改的持仓记录") {
				return nil, &middleware.APIError{Status: http.StatusOK, Code: -1, Msg: "未找到可修改的持仓记录"}
			}
			return nil, &middleware.APIError{Status: http.StatusInternalServerError, Code: http.StatusInternalServerError, Msg: "操作失败，请稍后重试"}
		}
		return nil, nil
	})
}

// FavItem 收藏道具接口
func (a *API) FavItem() http.HandlerFunc {
	return middleware.API(func(r *http.Request) (any, *middleware.APIError) {
		ctx := r.Context()
		userID, ok := GetUserIDFromContext(ctx)
		if !ok {
			return nil, &middleware.APIError{Status: http.StatusUnauthorized, Code: http.StatusUnauthorized, Msg: "unauthorized"}
		}

		var req struct {
			ItemID uint `json:"item_id"`
		}
		if err := middleware.DecodeJSONBody(r, &req); err != nil {
			return nil, &middleware.APIError{Status: http.StatusBadRequest, Code: http.StatusBadRequest, Msg: "invalid request body: " + err.Error()}
		}

		if req.ItemID == 0 {
			return nil, &middleware.APIError{Status: http.StatusBadRequest, Code: http.StatusBadRequest, Msg: "missing item_id"}
		}

		if err := a.userItemService.FavItem(ctx, userID, req.ItemID); err != nil {
			slog.WarnContext(ctx, "fav item failed",
				slog.String("module", "user_item"),
				slog.Uint64("user_id", uint64(userID)),
				slog.Uint64("item_id", uint64(req.ItemID)),
				slog.Any("err", err),
			)
			if strings.Contains(err.Error(), "already fav this item") {
				return nil, &middleware.APIError{Status: http.StatusOK, Code: -1, Msg: "已收藏该道具"}
			}
			if strings.Contains(err.Error(), "fav limit exceeded") {
				return nil, &middleware.APIError{Status: http.StatusOK, Code: -1, Msg: "收藏上限已达"}
			}
			return nil, &middleware.APIError{Status: http.StatusInternalServerError, Code: http.StatusInternalServerError, Msg: "操作失败，请稍后重试"}
		}
		return nil, nil
	})
}

// UnFavItem 取消收藏道具接口
func (a *API) UnFavItem() http.HandlerFunc {
	return middleware.API(func(r *http.Request) (any, *middleware.APIError) {
		ctx := r.Context()
		userID, ok := GetUserIDFromContext(ctx)
		if !ok {
			return nil, &middleware.APIError{Status: http.StatusUnauthorized, Code: http.StatusUnauthorized, Msg: "unauthorized"}
		}

		var req struct {
			ItemID uint `json:"item_id"`
		}
		if err := middleware.DecodeJSONBody(r, &req); err != nil {
			return nil, &middleware.APIError{Status: http.StatusBadRequest, Code: http.StatusBadRequest, Msg: "invalid request body: " + err.Error()}
		}

		if req.ItemID == 0 {
			return nil, &middleware.APIError{Status: http.StatusBadRequest, Code: http.StatusBadRequest, Msg: "missing item_id"}
		}

		if err := a.userItemService.UnFavItem(ctx, userID, req.ItemID); err != nil {
			slog.WarnContext(ctx, "unfav item failed",
				slog.String("module", "user_item"),
				slog.Uint64("user_id", uint64(userID)),
				slog.Uint64("item_id", uint64(req.ItemID)),
				slog.Any("err", err),
			)
			if strings.Contains(err.Error(), "not found") {
				return nil, &middleware.APIError{Status: http.StatusOK, Code: -1, Msg: "未找到收藏记录"}
			}
			return nil, &middleware.APIError{Status: http.StatusInternalServerError, Code: http.StatusInternalServerError, Msg: "操作失败，请稍后重试"}
		}
		return nil, nil
	})
}

// UserFavItems 获取收藏道具列表接口
func (a *API) UserFavItems() http.HandlerFunc {
	return middleware.API(func(r *http.Request) (any, *middleware.APIError) {
		ctx := r.Context()
		userID, ok := GetUserIDFromContext(ctx)
		if !ok {
			return nil, &middleware.APIError{Status: http.StatusUnauthorized, Code: http.StatusUnauthorized, Msg: "unauthorized"}
		}

		items, err := a.userItemService.GetUserFavItems(ctx, userID)
		if err != nil {
			slog.ErrorContext(ctx, "get user fav items failed",
				slog.String("module", "user_item"),
				slog.Uint64("user_id", uint64(userID)),
				slog.Any("err", err),
			)
			if strings.Contains(err.Error(), "not found") {
				return nil, &middleware.APIError{Status: http.StatusOK, Code: -1, Msg: "未找到记录"}
			}
			return nil, &middleware.APIError{Status: http.StatusInternalServerError, Code: http.StatusInternalServerError, Msg: "查询收藏道具失败，请稍后重试"}
		}
		return struct {
			Items []dto.Item `json:"items"`
		}{Items: items}, nil
	})
}
