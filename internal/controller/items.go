package controller

import (
	"log/slog"
	"net/http"
	"strconv"

	"o2stock-crawler/api"
	"o2stock-crawler/internal/middleware"
	"o2stock-crawler/internal/service"
)

// Items 获取道具列表 GET /items（不分页，一次性返回全部，最多 100 条）
func (a *API) Items() http.HandlerFunc {
	return middleware.API(func(r *http.Request) (any, *middleware.APIError) {
		ctx := r.Context()
		orderBy := r.URL.Query().Get("order_by")
		orderAsc := r.URL.Query().Get("order_asc") == "true"
		itemName := r.URL.Query().Get("item_name")
		soldOut := r.URL.Query().Get("sold_out") == "true"

		// 解析可选的 user_id (从 Token 获取)
		var userID *uint
		if uid, ok := GetUserIDFromContext(ctx); ok {
			userID = &uid
		}

		opts := service.ItemListOptions{
			Limit:    100, // 固定最多 100 条，不分页
			OrderBy:  orderBy,
			OrderAsc: orderAsc,
			ItemName: itemName,
			SoldOut:  soldOut,
		}

		items, err := a.itemsService.ListItemsWithOwned(ctx, opts, userID)
		if err != nil {
			slog.ErrorContext(ctx, "list items failed",
				slog.String("module", "items"),
				slog.Any("err", err),
			)
			return nil, &middleware.APIError{Status: http.StatusInternalServerError, Code: http.StatusInternalServerError, Msg: "查询道具列表失败，请稍后重试"}
		}

		return api.ItemsRes{Items: items}, nil
	})
}

// ItemHistory 获取单个道具价格历史 GET /item-history?item_id=xxx&mode=realtime|5d|10d|30d|dailyk
func (a *API) ItemHistory() http.HandlerFunc {
	return middleware.API(func(r *http.Request) (any, *middleware.APIError) {
		ctx := r.Context()
		itemIDStr := r.URL.Query().Get("item_id")
		if itemIDStr == "" {
			return nil, &middleware.APIError{Status: http.StatusBadRequest, Code: http.StatusBadRequest, Msg: "missing item_id"}
		}
		itemID, err := strconv.ParseUint(itemIDStr, 10, 32)
		if err != nil {
			return nil, &middleware.APIError{Status: http.StatusBadRequest, Code: http.StatusBadRequest, Msg: "invalid item_id"}
		}

		var userID *uint
		if uid, ok := GetUserIDFromContext(ctx); ok {
			userID = &uid
		}

		mode := r.URL.Query().Get("mode")
		if mode == "" {
			mode = "realtime"
		}
		switch mode {
		case "realtime", "5d", "10d", "30d", "dailyk":
			// valid
		default:
			return nil, &middleware.APIError{Status: http.StatusBadRequest, Code: http.StatusBadRequest, Msg: "invalid mode, must be one of: realtime, 5d, 10d, 30d, dailyk"}
		}

		limit := parseIntDefault(r.URL.Query().Get("limit"), 500)

		itemInfo, history, err := a.itemsService.GetItemHistoryWithOwned(ctx, uint(itemID), mode, limit, userID)
		if err != nil {
			slog.ErrorContext(ctx, "get item history failed",
				slog.String("module", "items"),
				slog.Uint64("item_id", itemID),
				slog.String("mode", mode),
				slog.Any("err", err),
			)
			return nil, &middleware.APIError{Status: http.StatusInternalServerError, Code: http.StatusInternalServerError, Msg: "查询道具历史价格失败，请稍后重试"}
		}

		return api.ItemHistoryRes{ItemInfo: *itemInfo, History: history}, nil
	})
}
