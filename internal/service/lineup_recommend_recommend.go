package service

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"

	"o2stock-crawler/internal/crawler"
	"o2stock-crawler/internal/db/repositories"
	"o2stock-crawler/internal/entity"
)

// GenerateRecommendation 生成指定日期的推荐阵容。
func (s *LineupRecommendService) GenerateRecommendation(ctx context.Context, gameDate string) error {
	slog.InfoContext(ctx, "开始生成推荐阵容", slog.String("module", "lineup_recommend"), slog.String("game_date", gameDate))

	if err := s.ensureGamePlayersForDate(ctx, gameDate); err != nil {
		return err
	}

	// 1. 查询候选球员
	gamePlayerRepo := repositories.NewNBAGamePlayerRepository(s.db.DB)
	allPlayers, err := gamePlayerRepo.GetByGameDate(ctx, gameDate)
	if err != nil {
		return fmt.Errorf("查询候选球员失败: %w", err)
	}
	if len(allPlayers) == 0 {
		slog.InfoContext(ctx, "该日期无比赛数据", slog.String("module", "lineup_recommend"), slog.String("game_date", gameDate))
		return nil
	}
	slog.InfoContext(ctx, "候选球员池加载完成", slog.String("module", "lineup_recommend"), slog.Int("count", len(allPlayers)))
	historicalMode := isHistoricalGameDate(gameDate)
	if historicalMode {
		slog.InfoContext(ctx, "启用历史日期推荐模式（禁用实时伤病）", slog.String("module", "lineup_recommend"), slog.String("game_date", gameDate))
	}

	// 2. 获取伤病报告
	injuryMap := map[uint]crawler.InjuryReport{}
	if !historicalMode {
		var (
			snapshotRows []entity.NBAGameInjurySnapshot
			err          error
		)
		injuryMap, snapshotRows, err = s.fetchInjuryMap(ctx, allPlayers)
		if err != nil {
			if snapshotMap, ok := s.loadInjurySnapshotMap(ctx, gameDate); ok {
				injuryMap = snapshotMap
				slog.WarnContext(ctx, "获取伤病报告失败，沿用已有伤病快照",
					slog.String("module", "lineup_recommend"),
					slog.Int("count", len(injuryMap)),
					slog.String("snapshot_date", normalizeInjurySnapshotGameDate(gameDate)),
					slog.Any("err", err),
				)
			} else {
				injuryMap, snapshotRows = buildFullAvailabilityInjuryFallback(allPlayers)
				if persistErr := s.persistInjurySnapshots(ctx, gameDate, snapshotRows); persistErr != nil {
					slog.WarnContext(ctx, "获取伤病报告失败且回退快照保存失败",
						slog.String("module", "lineup_recommend"),
						slog.Any("err", err),
						slog.Any("persist_err", persistErr),
					)
				} else {
					slog.WarnContext(ctx, "获取伤病报告失败，已按全员可用回退并保存快照",
						slog.String("module", "lineup_recommend"),
						slog.Int("count", len(snapshotRows)),
						slog.String("snapshot_date", normalizeInjurySnapshotGameDate(gameDate)),
						slog.Any("err", err),
					)
				}
			}
		} else {
			if err := s.persistInjurySnapshots(ctx, gameDate, snapshotRows); err != nil {
				slog.ErrorContext(ctx, "保存伤病快照失败", slog.String("module", "lineup_recommend"), slog.Any("err", err))
			} else {
				slog.InfoContext(ctx, "伤病快照已保存",
					slog.String("module", "lineup_recommend"),
					slog.Int("count", len(snapshotRows)),
					slog.String("snapshot_date", normalizeInjurySnapshotGameDate(gameDate)),
				)
			}
		}
	} else {
		if snapshotMap, ok := s.loadInjurySnapshotMap(ctx, gameDate); ok {
			injuryMap = snapshotMap
			slog.InfoContext(ctx, "历史伤病快照命中", slog.String("module", "lineup_recommend"), slog.Int("count", len(injuryMap)))
		} else {
			slog.WarnContext(ctx, "历史伤病快照缺失，跳过伤病因素", slog.String("module", "lineup_recommend"), slog.String("game_date", gameDate))
		}
	}
	slog.InfoContext(ctx, "伤病报告匹配完成", slog.String("module", "lineup_recommend"), slog.Int("matched", len(injuryMap)))

	// 3. 获取 DB 球员数据（用于增强预测）
	rawDBPlayerMap := s.loadDBPlayerMap(ctx, allPlayers)
	dbPlayerMap := rawDBPlayerMap
	if historicalMode {
		dbPlayerMap = stripPredictAnchors(rawDBPlayerMap)
	}
	slog.InfoContext(ctx, "DB 球员匹配完成", slog.String("module", "lineup_recommend"), slog.Int("matched", len(dbPlayerMap)), slog.Int("total", len(allPlayers)))
	salaryTxMap := s.loadSalaryTxPlayerIDMap(ctx, allPlayers)
	txPlayerIDMap, txMapSummary := s.buildRecommendTxPlayerIDMap(ctx, allPlayers, salaryTxMap)
	slog.InfoContext(ctx, "TX 球员映射完成",
		slog.String("module", "lineup_recommend"),
		slog.Int("mapped", len(txPlayerIDMap)),
		slog.Int("total", len(allPlayers)),
		slog.Int("salary", txMapSummary.SalaryCount),
		slog.Int("manual", txMapSummary.ManualCount),
		slog.Int("lineup", txMapSummary.LineupFallbackCount),
	)

	// 4. 加载历史战绩数据
	statsRepo := repositories.NewStatsRepository(s.db.DB)
	gameStatsMap := s.loadGameStatsMap(ctx, statsRepo, txPlayerIDMap, gameDate, historicalMode)
	slog.InfoContext(ctx, "加载历史战绩数据", slog.String("module", "lineup_recommend"), slog.Int("players", len(gameStatsMap)))
	seasonStatsMap := s.loadSeasonStatsMap(ctx, statsRepo, txPlayerIDMap, gameDate, historicalMode)
	slog.InfoContext(ctx, "加载赛季场均数据", slog.String("module", "lineup_recommend"), slog.Int("players", len(seasonStatsMap)))
	teamMatchupMap := s.loadTeamMatchupMetrics(ctx, statsRepo, gameDate, historicalMode)
	slog.InfoContext(ctx, "加载对手 DefRating/Pace 数据", slog.String("module", "lineup_recommend"), slog.Int("teams", len(teamMatchupMap)))
	dvpFactorMap := s.buildDVPFactorMap(allPlayers, txPlayerIDMap, gameStatsMap)
	slog.InfoContext(ctx, "加载对手 DvP 数据", slog.String("module", "lineup_recommend"), slog.Int("teams", len(dvpFactorMap)))

	// 5. 对每位球员预测战力
	pctx := PredictionContext{
		AllPlayers:     allPlayers,
		InjuryMap:      injuryMap,
		DBPlayerMap:    dbPlayerMap,
		TxPlayerIDMap:  txPlayerIDMap,
		GameStatsMap:   gameStatsMap,
		SeasonStatsMap: seasonStatsMap,
		TeamMatchupMap: teamMatchupMap,
		DVPFactorMap:   dvpFactorMap,
	}
	var candidates []PlayerCandidate
	effectiveCount := 0
	for i := range allPlayers {
		pred := s.predictPower(allPlayers[i], pctx)

		// 始终覆盖预测值，避免旧值残留
		writePower := pred.PredictedPower
		if writePower < 0 {
			writePower = 0
		}
		allPlayers[i].PredictedPower = &writePower

		if pred.PredictedPower > 0 {
			effectiveCount++
		}

		candidates = append(candidates, PlayerCandidate{
			Player:     allPlayers[i],
			Prediction: pred,
		})
	}

	if err := gamePlayerRepo.BatchUpdatePredictedPower(ctx, allPlayers); err != nil {
		slog.ErrorContext(ctx, "批量更新 predicted_power 失败", slog.String("module", "lineup_recommend"), slog.Any("err", err))
	}
	slog.InfoContext(ctx, "球员战力预测完成", slog.String("module", "lineup_recommend"), slog.Int("effective_players", effectiveCount))

	candidates = applyTeamExposurePenalty(candidates)

	// 6. DP 求解最优阵容
	topLineups := s.solveOptimalLineup(candidates, defaultSalaryCap, defaultPickCount, defaultTopN)
	topLineups = s.ensureFullAvailabilityLineup(topLineups, candidates, defaultSalaryCap, defaultPickCount, defaultTopN)
	if len(topLineups) == 0 {
		slog.WarnContext(ctx, "未找到可行阵容", slog.String("module", "lineup_recommend"), slog.String("game_date", gameDate))
		return nil
	}

	type recommendationSet struct {
		recType  uint8
		title    string
		lookback int
		lineups  [][]PlayerCandidate
	}

	recommendationSets := []recommendationSet{
		{
			recType:  entity.LineupRecommendationTypeAIRecommended,
			title:    "AI 推荐阵容",
			lookback: 0,
			lineups:  topLineups,
		},
	}

	for _, spec := range []struct {
		recType  uint8
		title    string
		lookback int
	}{
		{recType: entity.LineupRecommendationTypeAvg3Baseline, title: "近 3 场均值推荐", lookback: 3},
		{recType: entity.LineupRecommendationTypeAvg5Baseline, title: "近 5 场均值推荐", lookback: 5},
	} {
		benchmarkCandidates, summary, err := s.buildAverageRecommendationCandidates(
			ctx,
			gameDate,
			allPlayers,
			spec.lookback,
			injuryMap,
		)
		if err != nil {
			slog.WarnContext(ctx, "构建均值推荐候选失败", slog.String("module", "lineup_recommend"), slog.String("title", spec.title), slog.Any("err", err))
			continue
		}
		slog.InfoContext(ctx, "构建均值推荐候选完成",
			slog.String("module", "lineup_recommend"),
			slog.String("title", spec.title),
			slog.Int("lookback", summary.LookbackGames),
			slog.Int("candidates", summary.CandidateCount),
			slog.Int("mapped_nba", summary.MappedNBACount),
			slog.Int("manual_map", summary.ManualMapApplied),
			slog.Int("history_hit", summary.HistoryHitCount),
			slog.Int("insufficient_history", summary.InsufficientHistory),
			slog.Int("injury_filtered", summary.InjuryFilteredCount),
		)

		lineups := s.solveOptimalLineup(benchmarkCandidates, defaultSalaryCap, defaultPickCount, defaultTopN)
		lineups = s.ensureFullAvailabilityLineup(
			lineups,
			benchmarkCandidates,
			defaultSalaryCap,
			defaultPickCount,
			defaultTopN,
		)
		if len(lineups) == 0 {
			slog.WarnContext(ctx, "均值推荐未找到可行阵容", slog.String("module", "lineup_recommend"), slog.String("title", spec.title), slog.String("game_date", gameDate))
			continue
		}
		recommendationSets = append(recommendationSets, recommendationSet{
			recType:  spec.recType,
			title:    spec.title,
			lookback: spec.lookback,
			lineups:  lineups,
		})
	}

	// 7. 按总预测战力降序、总工资升序排列后保存推荐结果
	lineupRepo := repositories.NewLineupRecommendationRepository(s.db.DB)
	var recs []entity.LineupRecommendation
	for _, set := range recommendationSets {
		if set.recType == entity.LineupRecommendationTypeAIRecommended {
			sortLineupsByRecommendationPriority(set.lineups)
		} else {
			sortLineupsByPowerDesc(set.lineups)
		}
		for rank, lineup := range set.lineups {
			rec := s.buildRecommendation(gameDate, uint(rank+1), set.recType, set.lookback, lineup, dbPlayerMap)
			recs = append(recs, rec)
		}
	}

	if err := lineupRepo.BatchSave(ctx, recs); err != nil {
		return fmt.Errorf("保存推荐阵容失败: %w", err)
	}

	// 8. 输出推荐结果
	for _, set := range recommendationSets {
		s.printRecommendations(gameDate, set.title, set.lineups)
	}

	slog.InfoContext(ctx, "推荐完成，结果已保存到 lineup_recommendation 表", slog.String("module", "lineup_recommend"), slog.String("game_date", gameDate), slog.Int("saved_rows", len(recs)))
	return nil
}

func (s *LineupRecommendService) ensureFullAvailabilityLineup(
	lineups [][]PlayerCandidate,
	candidates []PlayerCandidate,
	salaryCap int,
	pickCount int,
	topN int,
) [][]PlayerCandidate {
	if len(lineups) == 0 {
		return lineups
	}
	for _, lineup := range lineups {
		if lineupHasFullAvailability(lineup) {
			return lineups
		}
	}

	fullAvailabilityCandidates := make([]PlayerCandidate, 0, len(candidates))
	for _, candidate := range candidates {
		if candidate.Player.Salary == 0 || candidate.Prediction.PredictedPower <= 0 {
			continue
		}
		if !candidateHasFullAvailability(candidate) {
			continue
		}
		fullAvailabilityCandidates = append(fullAvailabilityCandidates, candidate)
	}
	if len(fullAvailabilityCandidates) < pickCount {
		slog.Warn("全员可用阵容保底失败: 可用候选不足", slog.String("module", "lineup_recommend"), slog.Int("pick_count", pickCount))
		return lineups
	}

	healthyLineups := s.solveOptimalLineup(fullAvailabilityCandidates, salaryCap, pickCount, 1)
	if len(healthyLineups) == 0 {
		slog.Warn("全员可用阵容保底失败: 未找到满足工资帽的健康阵容", slog.String("module", "lineup_recommend"))
		return lineups
	}

	healthyLineup := healthyLineups[0]
	if containsSameLineup(lineups, healthyLineup) {
		return lineups
	}

	updated := append([][]PlayerCandidate{}, lineups...)
	if len(updated) >= topN {
		updated[len(updated)-1] = healthyLineup
	} else {
		updated = append(updated, healthyLineup)
	}
	return updated
}

// --- 球员战力预测（11 维评分） ---

// buildRecommendation 构造推荐阵容数据库记录。
func (s *LineupRecommendService) buildRecommendation(
	gameDate string,
	rank uint,
	recommendationType uint8,
	lookbackGames int,
	lineup []PlayerCandidate,
	dbPlayerMap map[uint]*entity.Player,
) entity.LineupRecommendation {
	var totalPower float64
	var totalSalary uint
	var playerIDs [5]uint
	var detailPlayers []DetailPlayer

	for i, c := range lineup {
		totalPower += c.Prediction.PredictedPower
		totalSalary += c.Player.Salary
		if i < 5 {
			playerIDs[i] = c.Player.NBAPlayerID
		}

		dp := DetailPlayer{
			NBAPlayerID:    c.Player.NBAPlayerID,
			Name:           c.Player.PlayerName,
			Team:           c.Player.TeamName,
			Salary:         c.Player.Salary,
			CombatPower:    c.Player.CombatPower,
			PredictedPower: c.Prediction.PredictedPower,
			OptimizedPower: c.Prediction.OptimizedPower,
			Factors:        c.Prediction.toDetailFactors(),
		}
		if dbP, ok := dbPlayerMap[c.Player.NBAPlayerID]; ok {
			dp.Factors.DbPowerPer5 = dbP.PowerPer5
			dp.Factors.DbPowerPer10 = dbP.PowerPer10
		}

		detailPlayers = append(detailPlayers, dp)
	}

	detail := DetailJSON{
		RecommendationType: recommendationTypeName(recommendationType),
		LookbackGames:      lookbackGames,
		Players:            detailPlayers,
	}
	detailBytes, _ := json.Marshal(detail)

	return entity.LineupRecommendation{
		GameDate:            gameDate,
		RecommendationType:  recommendationType,
		Rank:                rank,
		TotalPredictedPower: roundTo(totalPower, 1),
		TotalSalary:         totalSalary,
		Player1ID:           playerIDs[0],
		Player2ID:           playerIDs[1],
		Player3ID:           playerIDs[2],
		Player4ID:           playerIDs[3],
		Player5ID:           playerIDs[4],
		DetailJSON:          string(detailBytes),
	}
}

// printRecommendations 和 recommendationTypeName 已迁移到 lineup_recommend_format.go
// applyTeamExposurePenalty 和 estimateTeamPressureFactor 已迁移到 lineup_recommend_solver.go
