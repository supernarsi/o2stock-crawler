package service

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"strings"
	"time"

	"o2stock-crawler/api"
	"o2stock-crawler/internal/consts"
	"o2stock-crawler/internal/db"
	"o2stock-crawler/internal/db/repositories"
	"o2stock-crawler/internal/dto"
	"o2stock-crawler/internal/entity"

	jsoniter "github.com/json-iterator/go"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// PlayersService 球员服务
type PlayersService struct {
	db *db.DB
}

// NewPlayersService 创建球员服务实例
func NewPlayersService(database *db.DB) *PlayersService {
	return &PlayersService{db: database}
}

// PlayerListOptions 封装球员列表查询参数
type PlayerListOptions struct {
	Page       int
	Limit      int
	OrderBy    string
	OrderAsc   bool
	Period     uint8
	UserID     *uint
	SoldOut    bool
	PlayerName string
	MinPrice   uint
	MaxPrice   uint
	ExFree     bool
	TeamAbbr   string // TeamAbbr 为前端传入的球队英文简称（如 OKC、MIN、FA）
}

// ListPlayersWithOwned 获取球员列表，支持分页、排序，并可选地包含用户的拥有信息
func (s *PlayersService) ListPlayersWithOwned(ctx context.Context, opts PlayerListOptions) ([]api.PlayerWithOwned, error) {
	// 参数校验与默认值
	if opts.Limit <= 0 {
		opts.Limit = 100
	}
	if opts.Limit > 500 {
		opts.Limit = 500
	}
	if opts.Page <= 0 {
		opts.Page = 1
	}

	// 处理球队筛选：前端传入英文简称（如 OKC、MIN、FA）
	var teamCN string
	onlyFreeAgent := false
	if opts.TeamAbbr != "" {
		t := strings.ToUpper(strings.TrimSpace(opts.TeamAbbr))
		switch t {
		case "FA":
			// 仅筛选自由球员
			onlyFreeAgent = true
		default:
			// 通过已有的 teamNames 映射（中文 -> 英文简称）反查出中文球队名
			for cn, abbr := range teamNames {
				if abbr == t {
					teamCN = cn
					break
				}
			}
		}
		// 若未找到对应中文队名，则视为无效参数：不做任何球队筛选
	}

	filter := repositories.PlayerFilter{
		Page:          opts.Page,
		Limit:         opts.Limit,
		OrderBy:       s.mapOrderBy(opts.OrderBy),
		OrderAsc:      opts.OrderAsc,
		Period:        opts.Period,
		SoldOut:       opts.SoldOut,
		PlayerName:    opts.PlayerName,
		MinPrice:      opts.MinPrice,
		MaxPrice:      opts.MaxPrice,
		ExFree:        opts.ExFree,
		TeamAbbr:      teamCN,
		OnlyFreeAgent: onlyFreeAgent,
	}

	playerRepo := repositories.NewPlayerRepository(s.db.DB)
	players, err := playerRepo.List(ctx, filter)
	if err != nil {
		return nil, fmt.Errorf("failed to list players: %w", err)
	}

	var ownedMap map[uint][]dto.OwnInfo
	if opts.UserID != nil && len(players) > 0 {
		pids := make([]uint, len(players))
		for i, p := range players {
			pids[i] = p.PlayerID
		}
		ownRepo := repositories.NewOwnRepository(s.db.DB)
		ownRecords, err := ownRepo.GetByGoodsIDs(ctx, *opts.UserID, pids, consts.OwnGoodsPlayer)
		if err != nil {
			return nil, fmt.Errorf("failed to get owned info: %w", err)
		}
		ownedMap = ToOwnInfoDTOMap(ownRecords)
	}

	var favMap map[uint]bool
	if opts.UserID != nil && len(players) > 0 {
		pids := make([]uint, len(players))
		for i, p := range players {
			pids[i] = p.PlayerID
		}
		favRepo := repositories.NewFavRepository(s.db.DB)
		favMap, err = favRepo.GetFavMap(ctx, *opts.UserID, pids)
		if err != nil {
			return nil, fmt.Errorf("failed to get fav info: %w", err)
		}
	}

	var badgeMap map[uint]*dto.Badges
	if len(players) > 0 {
		pids := make([]uint, len(players))
		for i, p := range players {
			pids[i] = p.PlayerID
		}
		extras, err := playerRepo.GetExtraByPlayerIDs(ctx, pids)
		if err != nil {
			slog.WarnContext(ctx, "failed to get player extra info", slog.String("module", "players"), slog.Any("err", err))
		} else {
			badgeMap = make(map[uint]*dto.Badges)
			for _, e := range extras {
				badgeMap[e.PlayerID] = ToBadgesDTO(&e)
			}
		}
	}

	// 构建返回结果
	result := make([]api.PlayerWithOwned, len(players))
	for i, p := range players {
		var badges *dto.Badges
		if badgeMap != nil {
			badges = badgeMap[p.PlayerID]
		}
		result[i] = api.PlayerWithOwned{
			PlayerWithPriceChange: ToPlayerWithPriceChangeDTO(p, badges),
			Owned:                 []*dto.OwnInfo{},
			IsFav:                 false,
		}
		if ownedMap != nil {
			if owned, ok := ownedMap[p.PlayerID]; ok {
				for j := range owned {
					result[i].Owned = append(result[i].Owned, &owned[j])
				}
			}
		}
		if favMap != nil {
			if isFav, ok := favMap[p.PlayerID]; ok {
				result[i].IsFav = isFav
			}
		}
	}

	return result, nil
}

// GetPlayersWithOwnedByIDs 按给定 playerIDs 顺序返回 PlayerWithOwned 列表，用于 IPI 排行等需与球员信息合并的接口
func (s *PlayersService) GetPlayersWithOwnedByIDs(ctx context.Context, playerIDs []uint, userID *uint) ([]api.PlayerWithOwned, error) {
	if len(playerIDs) == 0 {
		return []api.PlayerWithOwned{}, nil
	}
	playerRepo := repositories.NewPlayerRepository(s.db.DB)
	players, err := playerRepo.BatchGetByIDs(ctx, playerIDs)
	if err != nil {
		return nil, err
	}
	playerMap := make(map[uint]entity.Player)
	for _, p := range players {
		playerMap[p.PlayerID] = p
	}

	var ownedMap map[uint][]dto.OwnInfo
	if userID != nil {
		ownRepo := repositories.NewOwnRepository(s.db.DB)
		ownRecords, err := ownRepo.GetByGoodsIDs(ctx, *userID, playerIDs, consts.OwnGoodsPlayer)
		if err != nil {
			return nil, err
		}
		ownedMap = ToOwnInfoDTOMap(ownRecords)
	}
	var favMap map[uint]bool
	if userID != nil {
		favRepo := repositories.NewFavRepository(s.db.DB)
		favMap, err = favRepo.GetFavMap(ctx, *userID, playerIDs)
		if err != nil {
			return nil, err
		}
	}

	var badgeMap map[uint]*dto.Badges
	extras, err := playerRepo.GetExtraByPlayerIDs(ctx, playerIDs)
	if err != nil {
		slog.WarnContext(ctx, "failed to get player extra info", slog.String("module", "players"), slog.Any("err", err))
	} else {
		badgeMap = make(map[uint]*dto.Badges)
		for _, e := range extras {
			badgeMap[e.PlayerID] = ToBadgesDTO(&e)
		}
	}

	result := make([]api.PlayerWithOwned, len(playerIDs))
	for i, pid := range playerIDs {
		p, ok := playerMap[pid]
		var badges *dto.Badges
		if badgeMap != nil {
			badges = badgeMap[pid]
		}
		if !ok {
			result[i] = api.PlayerWithOwned{
				PlayerWithPriceChange: dto.PlayerWithPriceChange{Players: dto.Players{PlayerID: pid, Badges: *ToBadgesDTO(nil)}},
				Owned:                 []*dto.OwnInfo{},
				IsFav:                 false,
			}
			continue
		}
		result[i] = api.PlayerWithOwned{
			PlayerWithPriceChange: ToPlayerWithPriceChangeDTO(p, badges),
			Owned:                 []*dto.OwnInfo{},
			IsFav:                 false,
		}
		if ownedMap != nil {
			if owned, ok := ownedMap[pid]; ok {
				for j := range owned {
					result[i].Owned = append(result[i].Owned, &owned[j])
				}
			}
		}
		if favMap != nil {
			result[i].IsFav = favMap[pid]
		}
	}
	return result, nil
}

// mapOrderBy maps user-facing order by names to database column names
func (s *PlayersService) mapOrderBy(orderBy string) string {
	mapping := map[string]string{
		"price_change":    "price_change_1d",
		"price_change_7d": "price_change_7d",
		"price_standard":  "price_standard",
		"power_per5":      "power_per5",
		"power_per10":     "power_per10",
		"over_all":        "over_all",
	}
	if mapped, ok := mapping[orderBy]; ok {
		return mapped
	}
	return "player_id"
}

// GetPlayerHistory 获取单个球员历史价格
func (s *PlayersService) GetPlayerHistory(ctx context.Context, playerID uint, period uint8, limit int) ([]*dto.PriceHistoryRow, error) {
	historyRepo := repositories.NewHistoryRepository(s.db.DB)
	startTime := s.calculateStartTime(period)
	rows, err := historyRepo.GetByPlayerID(ctx, playerID, startTime, limit)
	if err != nil {
		return nil, err
	}
	return s.mapToHistoryRows(rows), nil
}

func (s *PlayersService) calculateStartTime(period uint8) time.Time {
	now := time.Now()
	switch period {
	case 1: // Period1Day
		return now.AddDate(0, 0, -1)
	case 2: // Period3Days
		return now.AddDate(0, 0, -3)
	case 3: // Period1Week
		return now.AddDate(0, 0, -7)
	default:
		return now.AddDate(0, 0, -1)
	}
}

// GetPlayerHistoryRealtime 获取分时数据（当天所有成交记录）
func (s *PlayersService) GetPlayerHistoryRealtime(ctx context.Context, playerID uint32) ([]*dto.PriceHistoryRow, error) {
	repo := repositories.NewHistoryRepository(s.db.DB)
	rows, err := repo.GetRealtime(ctx, uint(playerID))
	if err != nil {
		return nil, err
	}

	// 采样逻辑：每小时只保留那个小时最早的一个点，再加上最近一个点
	if len(rows) == 0 {
		return s.mapToHistoryRows(rows), nil
	}

	var sampled []entity.PlayerPriceHistory
	seenHour := make(map[string]bool)

	// 遍历除了最后一个点之外的所有点
	for i := 0; i < len(rows)-1; i++ {
		row := rows[i]
		key := row.AtDate.Format("2006010215") + row.AtHour
		if !seenHour[key] {
			sampled = append(sampled, row)
			seenHour[key] = true
		}
	}

	// 总是添加最后一个点
	sampled = append(sampled, rows[len(rows)-1])

	return s.mapToHistoryRows(sampled), nil
}

// GetPlayerHistory5Days 获取五日数据
func (s *PlayersService) GetPlayerHistory5Days(ctx context.Context, playerID uint32) ([]*dto.PriceHistoryRow, error) {
	repo := repositories.NewHistoryRepository(s.db.DB)
	rows, err := repo.Get5Days(ctx, uint(playerID))
	if err != nil {
		return nil, err
	}

	// 采样逻辑：每天最多返回 4 个数据点，再加上最近一个数据点
	if len(rows) == 0 {
		return s.mapToHistoryRows(rows), nil
	}

	// 按天通过 map 分组
	dayMap := make(map[string][]entity.PlayerPriceHistory)
	var days []string // 保持顺序

	for i := 0; i < len(rows)-1; i++ {
		row := rows[i]
		dayKey := row.AtDate.Format("2006-01-02")
		if _, exists := dayMap[dayKey]; !exists {
			days = append(days, dayKey)
		}
		dayMap[dayKey] = append(dayMap[dayKey], row)
	}

	var sampled []entity.PlayerPriceHistory

	for _, day := range days {
		dayRows := dayMap[day]
		count := len(dayRows)
		if count <= 4 {
			sampled = append(sampled, dayRows...)
		} else {
			// 取 0, 1/3, 2/3, last 索引位置
			// 比如 count=10: 0, 3, 6, 9
			// count=5: 0, 1, 3, 4
			step := float64(count-1) / 3.0
			for k := 0; k < 4; k++ {
				idx := int(math.Round(float64(k) * step))
				if idx >= count {
					idx = count - 1
				}
				sampled = append(sampled, dayRows[idx])
			}
		}
	}

	// 总是添加最后一个点
	sampled = append(sampled, rows[len(rows)-1])

	return s.mapToHistoryRows(sampled), nil
}

// GetPlayerHistoryDailyK 获取日K线数据
func (s *PlayersService) GetPlayerHistoryDailyK(ctx context.Context, playerID uint32) ([]*dto.PriceHistoryRow, error) {
	repo := repositories.NewHistoryRepository(s.db.DB)
	rows, err := repo.GetDailyK(ctx, uint(playerID))
	if err != nil {
		return nil, err
	}
	return s.mapToHistoryRows(rows), nil
}

// GetPlayerHistoryDays 获取指定天数的历史数据
func (s *PlayersService) GetPlayerHistoryDays(ctx context.Context, playerID uint32, days int) ([]*dto.PriceHistoryRow, error) {
	repo := repositories.NewHistoryRepository(s.db.DB)
	rows, err := repo.GetDays(ctx, uint(playerID), days)
	if err != nil {
		return nil, err
	}
	return s.mapToHistoryRows(rows), nil
}

// GetMultiPlayersHistory 批量获取球员历史价格
func (s *PlayersService) GetMultiPlayersHistory(ctx context.Context, playerIDs []uint32, limit int) ([]api.PlayerHistoryItem, error) {
	if len(playerIDs) == 0 {
		return []api.PlayerHistoryItem{}, nil
	}

	uIDs := make([]uint, len(playerIDs))
	for i, id := range playerIDs {
		uIDs[i] = uint(id)
	}

	repo := repositories.NewHistoryRepository(s.db.DB)
	historyMap, err := repo.GetMultiPlayersHistory(ctx, uIDs, limit)
	if err != nil {
		return nil, err
	}

	result := make([]api.PlayerHistoryItem, 0, len(playerIDs))
	for _, pid := range playerIDs {
		rows := historyMap[uint(pid)]
		result = append(result, api.PlayerHistoryItem{
			PlayerID: pid,
			History:  s.mapToHistoryRows(rows),
		})
	}
	return result, nil
}

func (s *PlayersService) mapToHistoryRows(rows []entity.PlayerPriceHistory) []*dto.PriceHistoryRow {
	res := make([]*dto.PriceHistoryRow, len(rows))
	for i, r := range rows {
		res[i] = &dto.PriceHistoryRow{
			PlayerId:         r.PlayerID,
			AtDate:           r.AtDate,
			AtDateHourStr:    r.AtDateHour,
			AtYear:           parseUint16(r.AtYear),
			AtMonth:          parseUint8(r.AtMonth),
			AtDay:            parseUint8(r.AtDay),
			AtHour:           parseUint8(r.AtHour),
			PriceStandard:    uint32(r.PriceStandard),
			PriceCurrentSale: int32(r.PriceCurrentSale),
			PriceLower:       uint32(r.PriceLower),
			PriceUpper:       uint32(r.PriceUpper),
		}
	}
	return res
}

// GetPlayerInfo 获取单个球员信息；needBbr 为 true 时查询并返回真实牛熊率，否则 bbr 固定为 0.5
func (s *PlayersService) GetPlayerInfo(ctx context.Context, playerID uint, userID *uint, needBbr bool) (*api.PlayerWithOwned, error) {
	playerRepo := repositories.NewPlayerRepository(s.db.DB)
	pp, err := playerRepo.GetByID(ctx, playerID)
	if err != nil {
		return nil, fmt.Errorf("failed to get player info: %w", err)
	}

	isFav := false
	owned := []*dto.OwnInfo{}
	if userID != nil {
		ownRepo := repositories.NewOwnRepository(s.db.DB)
		ownRecords, err := ownRepo.GetByGoodsIDs(ctx, *userID, []uint{playerID}, consts.OwnGoodsPlayer)
		if err != nil {
			return nil, fmt.Errorf("failed to get owned info: %w", err)
		}
		ownedMap := ToOwnInfoDTOMap(ownRecords)
		if ownedR, ok := ownedMap[playerID]; ok {
			for i := range ownedR {
				owned = append(owned, &ownedR[i])
			}
		}

		favRepo := repositories.NewFavRepository(s.db.DB)
		favMap, err := favRepo.GetFavMap(ctx, *userID, []uint{playerID})
		if err != nil {
			return nil, fmt.Errorf("failed to get fav info: %w", err)
		}
		if isFavR, ok := favMap[playerID]; ok {
			isFav = isFavR
		}
	}

	bbr := 0.5
	if needBbr {
		if statsMap, err := s.GetPlayerInvestmentStats(ctx, []uint{playerID}); err == nil {
			if st, ok := statsMap[playerID]; ok {
				bbr = st.BullBearRate
			}
		}
	}

	var badges *dto.Badges
	extras, err := playerRepo.GetExtraByPlayerIDs(ctx, []uint{playerID})
	if err == nil && len(extras) > 0 {
		badges = ToBadgesDTO(&extras[0])
	}

	return &api.PlayerWithOwned{
		PlayerWithPriceChange: ToPlayerWithPriceChangeDTO(*pp, badges),
		Owned:                 owned,
		IsFav:                 isFav,
		Bbr:                   bbr,
	}, nil
}

// GetPlayerGameData 获取球员比赛数据和赛季平均数据
func (s *PlayersService) GetPlayerGameData(ctx context.Context, txPlayerID uint) (*api.GameDataStandard, []*api.GameDataNbaToday, error) {
	statsRepo := repositories.NewStatsRepository(s.db.DB)

	// 1. 查询赛季平均数据
	seasonStats, err := statsRepo.GetSeasonStats(ctx, txPlayerID)
	if err != nil {
		slog.WarnContext(ctx, "GetPlayerSeasonStats failed", slog.String("module", "players"), slog.Any("err", err))
	}

	standard := &api.GameDataStandard{}
	if seasonStats != nil {
		timePerGame := 0.0
		if seasonStats.GamesPlayed > 0 {
			timePerGame = math.Round(seasonStats.Minutes / float64(seasonStats.GamesPlayed))
		}
		standard = &api.GameDataStandard{
			Time:                 timePerGame,
			Points:               seasonStats.Points,
			Rebound:              seasonStats.Rebounds,
			ReboundOffense:       seasonStats.ReboundsOffensive,
			ReboundDefense:       seasonStats.ReboundsDefensive,
			Assists:              seasonStats.Assists,
			Blocks:               seasonStats.Blocks,
			Steals:               seasonStats.Steals,
			Turnovers:            seasonStats.Turnovers,
			Fouls:                seasonStats.Fouls,
			PercentOfThrees:      seasonStats.ThreePointPercentage * 100,
			PercentOfTwoPointers: seasonStats.FieldGoalPercentage * 100,
			PercentOfFreeThrows:  seasonStats.FreeThrowPercentage * 100,
		}
	}

	// 2. 查询最近 5 场比赛
	gameStats, err := statsRepo.GetRecentGameStats(ctx, txPlayerID, 5)
	if err != nil {
		slog.WarnContext(ctx, "GetRecentPlayerGameStats failed", slog.String("module", "players"), slog.Any("err", err))
	}

	nbaToday := []*api.GameDataNbaToday{}
	for _, gs := range gameStats {
		nbaToday = append(nbaToday, &api.GameDataNbaToday{
			Date:      gs.GameDate.Format("2006-01-02"),
			VsHome:    gs.PlayerTeamName,
			VsAway:    gs.VsTeamName,
			IsHome:    gs.IsHome,
			Points:    uint(gs.Points),
			Rebound:   uint(gs.Rebounds),
			Assists:   uint(gs.Assists),
			Blocks:    uint(gs.Blocks),
			Steals:    uint(gs.Steals),
			Turnovers: uint(gs.Turnovers),
			Minutes:   uint(gs.Minutes),
		})
	}

	return standard, nbaToday, nil
}

const BadgeIconBaseURL = "https://game.gtimg.cn/images/nba2kx/nba2k2app_assets/FORMALarts/icon/badges/"

// GetPlayerExt 获取球员扩展信息、评分及徽章
func (s *PlayersService) GetPlayerExt(ctx context.Context, playerID uint) (*api.PlayerExt, error) {
	var extra entity.PlayerExtra
	if err := s.db.WithContext(ctx).Where("player_id = ?", playerID).First(&extra).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, nil
		}
		return nil, err
	}

	// 查询徽章列表
	type badgeResult struct {
		BadgeID   uint   `gorm:"column:badge_id"`
		BadgeName string `gorm:"column:badge_name"`
		Lv        uint8  `gorm:"column:lv"`
		Desc      string `gorm:"column:desc"`
		IconName  string `gorm:"column:icon_name"`
	}
	var results []badgeResult
	err := s.db.WithContext(ctx).Table("player_badge").
		Select("player_badge.badge_id, player_badge.lv, badges.badge_name, badges.desc, badges.icon_name").
		Joins("LEFT JOIN badges ON player_badge.badge_id = badges.badge_id").
		Where("player_badge.player_id = ?", playerID).
		Order("player_badge.lv DESC, player_badge.badge_id ASC").
		Scan(&results).Error
	if err != nil {
		return nil, err
	}

	ext := &api.PlayerExt{
		PlayerID:       uint32(playerID),
		Height:         extra.Height,
		Wingspan:       extra.Wingspan,
		Weight:         extra.Weight,
		Birthday:       extra.Birthday,
		Pos:            extra.Pos,
		Overall:        extra.Overall,
		OverallTrained: extra.OverallTrained,
		Radar: api.Radar{
			Ath: extra.ScoreAth,
			Brk: extra.ScoreBrk,
			Ins: extra.ScoreIns,
			Bak: extra.ScoreBak,
			Mds: extra.ScoreMds,
			Tps: extra.ScoreTps,
			Plm: extra.ScorePlm,
			Dfi: extra.ScoreDfi,
			Dfo: extra.ScoreDfo,
			Stl: extra.ScoreStl,
			Reb: extra.ScoreReb,
		},
		BadgesSummary: api.BadgesSummary{
			Hof:     extra.BadgesHof,
			Gold:    extra.BadgesGold,
			Silver:  extra.BadgesSilver,
			Bronze:  extra.BadgesBronze,
			Trained: extra.BadgesTrained,
		},
		Badges: make([]api.BadgeItem, 0, len(results)),
	}

	for _, b := range results {
		suffix := ""
		switch b.Lv {
		case 1:
			suffix = "_bronze"
		case 2:
			suffix = "_silver"
		case 3:
			suffix = "_gold"
		case 4:
			suffix = "_hof"
		}
		iconURL := fmt.Sprintf("%s%s%s.png", BadgeIconBaseURL, b.IconName, suffix)

		ext.Badges = append(ext.Badges, api.BadgeItem{
			BadgeID:   b.BadgeID,
			BadgeName: b.BadgeName,
			Lv:        b.Lv,
			Desc:      b.Desc,
			Icon:      iconURL,
		})
	}

	return ext, nil
}

// CalculateAndSyncPower 计算并同步所有球员的战力值
func (s *PlayersService) CalculateAndSyncPower(ctx context.Context) error {
	slog.InfoContext(ctx, "开始执行球员战力值计算任务", slog.String("module", "players"))
	startTime := time.Now()

	playerRepo := repositories.NewPlayerRepository(s.db.DB)
	statsRepo := repositories.NewStatsRepository(s.db.DB)

	txPlayers, err := playerRepo.GetAllTxPlayers(ctx)
	if err != nil {
		return fmt.Errorf("failed to get target players: %w", err)
	}

	totalPlayers := len(txPlayers)
	successCount := 0
	skippedCount := 0
	slog.InfoContext(ctx, "找到符合战力计算条件的球员", slog.String("module", "players"), slog.Int("total", totalPlayers))

	for _, p := range txPlayers {
		recentGames, err := statsRepo.GetRecentGameStats(ctx, p.TxPlayerID, 10)
		if err != nil {
			slog.WarnContext(ctx, "获取球员比赛记录失败", slog.String("module", "players"), slog.Uint64("player_id", uint64(p.PlayerID)), slog.Any("err", err))
			continue
		}

		if len(recentGames) == 0 {
			skippedCount++
			continue
		}

		powers := make([]float64, len(recentGames))
		for i, gs := range recentGames {
			powers[i] = calcPower(float64(gs.Points), float64(gs.Rebounds), float64(gs.Assists), float64(gs.Steals), float64(gs.Blocks), float64(gs.Turnovers))
		}

		num5 := min(len(powers), 5)
		sum5 := 0.0
		for i := range num5 {
			sum5 += powers[i]
		}
		avg5 := round(sum5/float64(num5), 1)

		num10 := len(powers)
		sum10 := 0.0
		for i := range num10 {
			sum10 += powers[i]
		}
		avg10 := round(sum10/float64(num10), 1)

		if avg5 == p.PowerPer5 && avg10 == p.PowerPer10 {
			skippedCount++
			continue
		}

		if err := playerRepo.UpdatePower(ctx, p.PlayerID, avg5, avg10); err != nil {
			slog.ErrorContext(ctx, "更新球员战力值失败", slog.String("module", "players"), slog.Uint64("player_id", uint64(p.PlayerID)), slog.Any("err", err))
		} else {
			successCount++
		}
	}

	endTime := time.Now()
	slog.InfoContext(ctx, "球员战力值计算任务完成",
		slog.String("module", "players"),
		slog.Duration("elapsed", endTime.Sub(startTime)),
		slog.Int("total", totalPlayers),
		slog.Int("updated", successCount),
		slog.Int("skipped", skippedCount),
	)

	return nil
}

// SyncAllPlayersPriceChanges 计算并同步指定球员的日涨跌幅。仅同步本次更新了数据的球员时传入 playerIDs；为空则跳过。
func (s *PlayersService) SyncAllPlayersPriceChanges(ctx context.Context, playerIDs []uint) error {
	if len(playerIDs) == 0 {
		return nil
	}
	slog.InfoContext(ctx, "开始同步球员价格涨跌幅", slog.String("module", "players"), slog.Int("player_count", len(playerIDs)))
	startTime := time.Now()

	playerRepo := repositories.NewPlayerRepository(s.db.DB)
	historyRepo := repositories.NewHistoryRepository(s.db.DB)

	players, err := playerRepo.BatchGetByIDs(ctx, playerIDs)
	if err != nil {
		return fmt.Errorf("failed to list players: %w", err)
	}

	now := time.Now()
	oneDayAgo := now.AddDate(0, 0, -1)
	sevenDaysAgo := now.AddDate(0, 0, -7)

	map1d, err := historyRepo.GetPriceHistoryMap(ctx, oneDayAgo)
	if err != nil {
		slog.WarnContext(ctx, "获取 1d 历史价格快照失败", slog.String("module", "players"), slog.Any("err", err))
	}
	map7d, err := historyRepo.GetPriceHistoryMap(ctx, sevenDaysAgo)
	if err != nil {
		slog.WarnContext(ctx, "获取 7d 历史价格快照失败", slog.String("module", "players"), slog.Any("err", err))
	}

	total := len(players)
	successCount := 0
	slog.DebugContext(ctx, "待同步涨跌幅球员数", slog.String("module", "players"), slog.Int("total", total))

	for _, p := range players {
		pc1d := 0.0
		pc7d := 0.0

		if h1d, ok := map1d[p.PlayerID]; ok && h1d.PriceStandard > 0 {
			pc1d = float64(int(p.PriceStandard)-int(h1d.PriceStandard)) / float64(h1d.PriceStandard)
		}

		if h7d, ok := map7d[p.PlayerID]; ok && h7d.PriceStandard > 0 {
			pc7d = float64(int(p.PriceStandard)-int(h7d.PriceStandard)) / float64(h7d.PriceStandard)
		}

		pc1d = round(pc1d*100, 2)
		pc7d = round(pc7d*100, 2)

		if err := playerRepo.UpdatePriceChanges(ctx, p.PlayerID, pc1d, pc7d); err != nil {
			slog.ErrorContext(ctx, "更新球员涨跌幅失败", slog.String("module", "players"), slog.Uint64("player_id", uint64(p.PlayerID)), slog.Any("err", err))
		} else {
			successCount++
		}
	}

	slog.InfoContext(ctx, "同步球员价格涨跌幅完成",
		slog.String("module", "players"),
		slog.Duration("elapsed", time.Since(startTime)),
		slog.Int("total", total),
		slog.Int("success", successCount),
	)
	return nil
}

// Helper methods

// GetPlayerInvestmentStats 按球员聚合全平台 u_p_own + players 计算投资盈亏与牛熊率
// playerIDs 为空时统计所有有持仓记录的球员；返回 map[playerID]Stats
func (s *PlayersService) GetPlayerInvestmentStats(ctx context.Context, playerIDs []uint) (map[uint]dto.PlayerInvestmentStats, error) {
	ownRepo := repositories.NewOwnRepository(s.db.DB)
	playerRepo := repositories.NewPlayerRepository(s.db.DB)

	owns, err := ownRepo.GetOwnRecordsForInvestmentStats(ctx, playerIDs, consts.OwnGoodsPlayer)
	if err != nil {
		return nil, fmt.Errorf("get own records: %w", err)
	}
	if len(owns) == 0 {
		return map[uint]dto.PlayerInvestmentStats{}, nil
	}

	pids := make([]uint, 0, len(owns))
	pidSet := make(map[uint]struct{})
	for _, o := range owns {
		if _, ok := pidSet[o.PID]; !ok {
			pidSet[o.PID] = struct{}{}
			pids = append(pids, o.PID)
		}
	}
	players, err := playerRepo.BatchGetByIDs(ctx, pids)
	if err != nil {
		return nil, fmt.Errorf("batch get players: %w", err)
	}
	currentPriceByPid := make(map[uint]uint)
	for _, p := range players {
		currentPriceByPid[p.PlayerID] = p.PriceStandard
	}

	// 按 pid 聚合：总成本、已实现盈亏、未实现盈亏、总盈利金额、总亏损金额、笔数、盈利笔数
	type agg struct {
		totalCost          uint64
		totalRealizedPnl   int64
		totalUnrealizedPnl int64
		totalProfitAmount  float64
		totalLossAmount    float64
		positionCount      int
		profitCount        int
	}
	byPid := make(map[uint]*agg)
	for _, o := range owns {
		if byPid[o.PID] == nil {
			byPid[o.PID] = &agg{}
		}
		a := byPid[o.PID]
		cost := uint64(o.BuyPrice)
		a.totalCost += cost
		a.positionCount++

		var pnl int64
		if o.Sta == int(consts.OwnStaPurchased) {
			currentPrice := uint(0)
			if p, ok := currentPriceByPid[o.PID]; ok {
				currentPrice = p
			}
			marketValue := uint64(o.BuyCount) * uint64(currentPrice)
			unrealized := int64(marketValue) - int64(cost)
			a.totalUnrealizedPnl += unrealized
			pnl = unrealized
		} else {
			realized := int64(o.SellPrice) - int64(cost)
			a.totalRealizedPnl += realized
			pnl = realized
		}
		if pnl > 0 {
			a.totalProfitAmount += float64(pnl)
			a.profitCount++
		} else if pnl < 0 {
			a.totalLossAmount += float64(-pnl)
		}
	}

	out := make(map[uint]dto.PlayerInvestmentStats, len(byPid))
	for pid, a := range byPid {
		totalPnl := a.totalRealizedPnl + a.totalUnrealizedPnl
		bullBear := 0.5
		sum := a.totalProfitAmount + a.totalLossAmount
		if sum > 0 {
			bullBear = a.totalProfitAmount / sum
		}
		out[pid] = dto.PlayerInvestmentStats{
			PlayerID:           pid,
			TotalCost:          a.totalCost,
			TotalRealizedPnl:   a.totalRealizedPnl,
			TotalUnrealizedPnl: a.totalUnrealizedPnl,
			TotalPnl:           totalPnl,
			PositionCount:      a.positionCount,
			ProfitCount:        a.profitCount,
			BullBearRate:       round(bullBear, 4),
		}
	}
	return out, nil
}

func round(val float64, precision int) float64 {
	p := math.Pow10(precision)
	return math.Round(val*p) / p
}

func parseUint8(s string) uint8 {
	v, _ := strconv.ParseUint(s, 10, 8)
	return uint8(v)
}

func parseUint16(s string) uint16 {
	v, _ := strconv.ParseUint(s, 10, 16)
	return uint16(v)
}

// txPlayerDetailBadge 内部解析结构
type txPlayerDetailBadge struct {
	BadgeId      string `json:"badgeId"`
	BadgeName    string `json:"badgeName"`
	BadgeLevelId int    `json:"badgeLevelId"`
	BadgeLevel   string `json:"badgeLevel"`
	BadgeImg     string `json:"badgeImg"`
	QualityDesc  string `json:"qualityDesc"`
}

// txPlayerDetailData 内部解析结构
type txPlayerDetailData struct {
	Height              string                `json:"Height"`
	Wingspan            string                `json:"Wingspan"`
	Weight              string                `json:"Weight"`
	BirthDay            string                `json:"BirthDay"`
	Pos                 string                `json:"Pos"`
	JerseyNumber        string                `json:"JerseyNumber"`
	OverAll             int                   `json:"OverAll"`
	TrainedOverall      int                   `json:"TrainedOverall"`
	ActiveBadges        []txPlayerDetailBadge `json:"ActiveBadges"`
	TrainedActiveBadges []txPlayerDetailBadge `json:"TrainedActiveBadges"`
	BadgesCount         jsoniter.RawMessage   `json:"badgesCount"`
	TrainedRadar        []struct {
		ShowName string `json:"showName"`
		Score    int    `json:"score"`
	} `json:"TrainedRadar"`
	TeamAbbr     string `json:"teamAbbr"`
	PlayerCnName string `json:"PlayerCnName"`
}

// txBadgesCount 内部结构
type txBadgesCount struct {
	Bronze  uint `json:"bronze"`
	Silver  uint `json:"silver"`
	Gold    uint `json:"gold"`
	Hof     uint `json:"hof"`
	Trained uint `json:"trained"`
}

// txPlayerDetailResp 内部解析结构
type txPlayerDetailResp struct {
	Code int                  `json:"code"`
	Msg  string               `json:"msg"`
	Data []txPlayerDetailData `json:"data"`
}

// SyncPlayerExtraAndBadges 解析并同步球员徽章及扩展信息
func (s *PlayersService) SyncPlayerExtraAndBadges(ctx context.Context, playerIDs []uint) error {
	slog.InfoContext(ctx, "开始解析并同步球员徽章及扩展信息", slog.String("module", "players"))
	startTime := time.Now()

	var players []entity.Player
	query := s.db.WithContext(ctx).Where("detail_json IS NOT NULL AND detail_json != ''")
	if len(playerIDs) > 0 {
		query = query.Where("player_id IN ?", playerIDs)
	}

	if err := query.Find(&players).Error; err != nil {
		return fmt.Errorf("failed to fetch players: %w", err)
	}

	total := len(players)
	successCount := 0
	slog.InfoContext(ctx, "找到待处理扩展信息球员", slog.String("module", "players"), slog.Int("total", total))

	for _, p := range players {
		var resp txPlayerDetailResp
		if err := jsoniter.Unmarshal([]byte(p.DetailJSON), &resp); err != nil {
			slog.WarnContext(ctx, "解析球员 detail_json 失败", slog.String("module", "players"), slog.Uint64("player_id", uint64(p.PlayerID)), slog.Any("err", err))
			continue
		}

		if len(resp.Data) == 0 {
			continue
		}

		data := resp.Data[0]

		// 解析 BadgesCount (处理 [] 或 {})
		var count txBadgesCount
		if len(data.BadgesCount) > 0 && data.BadgesCount[0] == '{' {
			_ = jsoniter.Unmarshal(data.BadgesCount, &count)
		}

		// 解析基础信息
		extra := entity.PlayerExtra{
			PlayerID:       p.PlayerID,
			PNameCn:        data.PlayerCnName,
			Height:         s.parseUnitValue(data.Height),
			Wingspan:       s.parseUnitValue(data.Wingspan),
			Weight:         s.parseFloatUnitValue(data.Weight),
			Birthday:       s.formatDate(data.BirthDay),
			Pos:            data.Pos,
			JerseyNumber:   s.parseUint(data.JerseyNumber),
			Overall:        uint(data.OverAll),
			OverallTrained: uint(data.TrainedOverall),
			BadgesBronze:   count.Bronze,
			BadgesSilver:   count.Silver,
			BadgesGold:     count.Gold,
			BadgesHof:      count.Hof,
			BadgesTrained:  count.Trained,
			Team:           convertTeamName(data.TeamAbbr), // 使用 tx_nba_service 中的映射
		}

		// 解析雷达图评分
		for _, r := range data.TrainedRadar {
			score := uint(r.Score)
			switch r.ShowName {
			case "运动":
				extra.ScoreAth = score
			case "突破":
				extra.ScoreBrk = score
			case "篮下":
				extra.ScoreIns = score
			case "背身":
				extra.ScoreBak = score
			case "中投":
				extra.ScoreMds = score
			case "三分":
				extra.ScoreTps = score
			case "组织":
				extra.ScorePlm = score
			case "内防":
				extra.ScoreDfi = score
			case "外防":
				extra.ScoreDfo = score
			case "抢断":
				extra.ScoreStl = score
			case "篮板":
				extra.ScoreReb = score
			}
		}

		// 收集徽章数据
		badges := []entity.Badge{}
		playerBadges := []entity.PlayerBadge{}

		// 处理 ActiveBadges
		for _, b := range data.ActiveBadges {
			bid := s.parseUint(b.BadgeId)
			if bid == 0 {
				continue
			}
			badges = append(badges, entity.Badge{
				BadgeID:   bid,
				BadgeName: b.BadgeName,
				Desc:      b.QualityDesc,
				IconName:  s.extractIconName(b.BadgeImg),
			})
			playerBadges = append(playerBadges, entity.PlayerBadge{
				PlayerID:  p.PlayerID,
				BadgeID:   bid,
				Lv:        uint8(b.BadgeLevelId),
				IsTrained: false,
			})
		}

		// 处理 TrainedActiveBadges (个性徽章)
		for _, b := range data.TrainedActiveBadges {
			bid := s.parseUint(b.BadgeId)
			if bid == 0 {
				continue
			}
			badges = append(badges, entity.Badge{
				BadgeID:   bid,
				BadgeName: b.BadgeName,
				Desc:      b.QualityDesc,
				IconName:  s.extractIconName(b.BadgeImg),
			})
			playerBadges = append(playerBadges, entity.PlayerBadge{
				PlayerID:  p.PlayerID,
				BadgeID:   bid,
				Lv:        0, // 个性徽章等级为 0
				IsTrained: true,
			})
		}

		// 执行数据库事务
		err := s.db.Transaction(func(tx *gorm.DB) error {
			// 1. 同步 player_extra
			if err := tx.Clauses(clause.OnConflict{
				Columns:   []clause.Column{{Name: "player_id"}},
				UpdateAll: true,
			}).Create(&extra).Error; err != nil {
				return err
			}

			// 2. 同步 badges (如果不存在)
			if len(badges) > 0 {
				if err := tx.Clauses(clause.OnConflict{
					Columns:   []clause.Column{{Name: "badge_id"}},
					DoNothing: true, // 仅在不存在时插入
				}).Create(&badges).Error; err != nil {
					return err
				}
			}

			// 3. 同步 player_badge (先删后增)
			if err := tx.Where("player_id = ?", p.PlayerID).Delete(&entity.PlayerBadge{}).Error; err != nil {
				return err
			}
			if len(playerBadges) > 0 {
				if err := tx.Create(&playerBadges).Error; err != nil {
					return err
				}
			}

			return nil
		})

		if err != nil {
			slog.ErrorContext(ctx, "同步球员徽章及扩展信息失败", slog.String("module", "players"), slog.Uint64("player_id", uint64(p.PlayerID)), slog.Any("err", err))
		} else {
			successCount++
		}
	}

	slog.InfoContext(ctx, "徽章及扩展信息同步完成",
		slog.String("module", "players"),
		slog.Duration("elapsed", time.Since(startTime)),
		slog.Int("total", total),
		slog.Int("success", successCount),
	)
	return nil
}

func (s *PlayersService) parseUnitValue(sVal string) uint {
	val := s.parseFloatUnitValue(sVal)
	return uint(val)
}

func (s *PlayersService) parseFloatUnitValue(sVal string) float64 {
	sVal = strings.TrimSpace(sVal)
	if sVal == "" {
		return 0
	}
	// 去掉 cm, kg 等单位
	for _, unit := range []string{"cm", "kg"} {
		sVal = strings.TrimSuffix(sVal, unit)
	}
	val, _ := strconv.ParseFloat(sVal, 64)
	return val
}

func (s *PlayersService) parseUint(sVal string) uint {
	val, _ := strconv.Atoi(sVal)
	return uint(val)
}

func (s *PlayersService) formatDate(sVal string) string {
	if sVal == "" {
		return ""
	}
	parts := strings.Split(sVal, "-")
	if len(parts) == 3 {
		year := parts[0]
		month, _ := strconv.Atoi(parts[1])
		day, _ := strconv.Atoi(parts[2])
		return fmt.Sprintf("%s%02d%02d", year, month, day)
	}
	return strings.ReplaceAll(sVal, "-", "")
}

func (s *PlayersService) extractIconName(url string) string {
	if url == "" {
		return ""
	}
	parts := strings.Split(url, "/")
	if len(parts) == 0 {
		return ""
	}
	name := parts[len(parts)-1]
	return strings.TrimSuffix(name, ".png")
}
