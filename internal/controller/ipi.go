package controller

import (
	"log/slog"
	"net/http"
	"strconv"

	"o2stock-crawler/api"
	"o2stock-crawler/internal/db/repositories"
	"o2stock-crawler/internal/entity"
	"o2stock-crawler/internal/middleware"
)

// IPIRank 获取 IPI 排行：最新一批，按 ipi 降序分页，可选仅税后安全边际；列表项为 PlayerWithIPI（球员信息 + IPI）
func (a *API) IPIRank() http.HandlerFunc {
	return middleware.API(func(r *http.Request) (any, *middleware.APIError) {
		ctx := r.Context()
		page := parseIntDefault(r.URL.Query().Get("page"), 1)
		limit := parseIntDefault(r.URL.Query().Get("limit"), 20)
		taxSafeOnly := r.URL.Query().Get("tax_safe_only") == "true"
		minPriceVal := parseIntDefault(r.URL.Query().Get("min_price"), 0)
		maxPriceVal := parseIntDefault(r.URL.Query().Get("max_price"), 0)
		if minPriceVal < 0 {
			minPriceVal = 0
		}
		if maxPriceVal < 0 {
			maxPriceVal = 0
		}
		minPrice := uint(minPriceVal)
		maxPrice := uint(maxPriceVal)
		if limit <= 0 {
			limit = 20
		}
		if limit > 100 {
			limit = 100
		}

		calculatedAt, ok, err := a.ipiRepo.GetLatestCalculatedAt(ctx)
		if err != nil {
			slog.ErrorContext(ctx, "ipi rank get latest calculated_at failed", slog.String("module", "ipi"), slog.Any("err", err))
			return nil, &middleware.APIError{Status: http.StatusInternalServerError, Code: http.StatusInternalServerError, Msg: "操作失败，请稍后重试"}
		}
		if !ok {
			return api.IPIRankRes{
				List:         []api.PlayerWithIPI{},
				CalculatedAt: calculatedAt,
				Page:         page,
				Limit:        limit,
				Total:        0,
			}, nil
		}

		list, total, err := a.ipiRepo.ListLatest(ctx, repositories.ListLatestFilter{
			Page:         page,
			Limit:        limit,
			TaxSafeOnly:  taxSafeOnly,
			MinPrice:     minPrice,
			MaxPrice:     maxPrice,
			CalculatedAt: calculatedAt,
		})
		if err != nil {
			slog.ErrorContext(ctx, "ipi rank list latest failed", slog.String("module", "ipi"), slog.Any("err", err))
			return nil, &middleware.APIError{Status: http.StatusInternalServerError, Code: http.StatusInternalServerError, Msg: "操作失败，请稍后重试"}
		}

		items := make([]api.PlayerWithIPI, len(list))
		if len(list) > 0 {
			playerIDs := make([]uint, len(list))
			for i := range list {
				playerIDs[i] = list[i].PlayerID
			}
			var userID *uint
			if uid, ok := GetUserIDFromContext(ctx); ok {
				userID = &uid
			}
			playersWithOwned, err := a.playersService.GetPlayersWithOwnedByIDs(ctx, playerIDs, userID)
			if err != nil {
				slog.ErrorContext(ctx, "ipi get players with owned failed", slog.String("module", "ipi"), slog.Any("err", err))
				return nil, &middleware.APIError{Status: http.StatusInternalServerError, Code: http.StatusInternalServerError, Msg: "操作失败，请稍后重试"}
			}
			for i := range list {
				items[i] = api.PlayerWithIPI{
					IpiInfo:         ipiRowToRankItem(list[i]),
					PlayerWithOwned: playersWithOwned[i],
				}
			}
		}

		return api.IPIRankRes{
			List:         items,
			CalculatedAt: calculatedAt,
			Page:         page,
			Limit:        limit,
			Total:        total,
		}, nil
	})
}

// IPIPlayer 获取单球员最新一批 IPI，含 p_name_show
func (a *API) IPIPlayer() http.HandlerFunc {
	return middleware.API(func(r *http.Request) (any, *middleware.APIError) {
		ctx := r.Context()
		playerIDStr := r.URL.Query().Get("player_id")
		if playerIDStr == "" {
			return nil, &middleware.APIError{Status: http.StatusBadRequest, Code: http.StatusBadRequest, Msg: "missing player_id"}
		}
		playerID, err := strconv.ParseUint(playerIDStr, 10, 32)
		if err != nil {
			return nil, &middleware.APIError{Status: http.StatusBadRequest, Code: http.StatusBadRequest, Msg: "invalid player_id"}
		}
		pid := uint(playerID)

		row, err := a.ipiRepo.GetByPlayerIDLatest(ctx, pid)
		if err != nil {
			slog.ErrorContext(ctx, "ipi get by player_id latest failed",
				slog.String("module", "ipi"),
				slog.Uint64("player_id", uint64(pid)),
				slog.Any("err", err),
			)
			return nil, &middleware.APIError{Status: http.StatusInternalServerError, Code: http.StatusInternalServerError, Msg: "操作失败，请稍后重试"}
		}
		if row == nil {
			return nil, &middleware.APIError{Status: http.StatusNotFound, Code: http.StatusNotFound, Msg: "player ipi not found"}
		}

		pNameShow := ""
		if p, _ := a.playerRepo.GetByID(ctx, pid); p != nil {
			pNameShow = p.ShowName
		}
		res := api.IPIPlayerRes{
			PlayerID:           row.PlayerID,
			PNameShow:          pNameShow,
			IPI:                row.IPI,
			SPerf:              row.SPerf,
			VGap:               row.VGap,
			MGrowth:            row.MGrowth,
			RRisk:              row.RRisk,
			MeetsTaxSafeMargin: row.MeetsTaxSafeMargin,
			RankInversionIndex: row.RankInversionIndex,
			CalculatedAt:       row.CalculatedAt,
		}
		return res, nil
	})
}

func ipiRowToRankItem(row entity.PlayerIPI) api.IPIRankItem {
	return api.IPIRankItem{
		PlayerID:           row.PlayerID,
		IPI:                row.IPI,
		SPerf:              row.SPerf,
		VGap:               row.VGap,
		MGrowth:            row.MGrowth,
		RRisk:              row.RRisk,
		MeetsTaxSafeMargin: row.MeetsTaxSafeMargin,
		RankInversionIndex: row.RankInversionIndex,
	}
}
