package crawler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"strconv"
	"time"

	"o2stock-crawler/internal/logger"

	jsoniter "github.com/json-iterator/go"
)

// Client wraps HTTP calls to the OL2 API.
type Client struct {
	cfg    *Config
	client *http.Client
}

// NewClient creates a new Client with sane defaults.
func NewClient(cfg *Config) *Client {
	transport := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   5 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		MaxIdleConns:          10,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   5 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}

	httpClient := &http.Client{
		Timeout:   10 * time.Second,
		Transport: transport,
	}

	return &Client{
		cfg:    cfg,
		client: httpClient,
	}
}

// APIResponse is the top-level response from OL2 API.
type APIResponse struct {
	Code int    `json:"code"`
	Msg  string `json:"msg"`
	Data struct {
		RosterList []RosterItem `json:"rosterList"`
		HasMore    bool         `json:"hasMore"`
	} `json:"data"`
}

// 接口返回的原始数据类型（支持 overAll 与 over_all 两种字段名，兼容 API 返回格式差异）
type RosterItem struct {
	PlayerID     string `json:"playerId" dc:"球员ID"`
	Grade        string `json:"grade" dc:"等级"`
	ShowName     string `json:"showName" dc:"展示名称"`
	PlayerEn     string `json:"PlayerEnName" dc:"球员英文名称"`
	PlayerImg    string `json:"playerImg" dc:"球员图片"`
	TeamAbbr     string `json:"teamAbbr" dc:"球队"`
	CardTypeStr  string `json:"cardType" dc:"系列: 1.现役 2.复刻 3.历史 4.自建 5.收藏"`
	VersionStr   string `json:"Version" dc:"球员年代，0 表示现役"`
	OverAll      int    `json:"overAll" dc:"球员能力值(驼峰)"`
	OverAllSnake int    `json:"over_all" dc:"球员能力值(蛇形，兼容)"`
	Price        struct {
		StandardPrice      int    `json:"standardPrice" dc:"标准价格"`
		CurrentLowestPrice string `json:"currentLowestPrice" dc:"当前出售的最低价格"`
		LowerPriceForSale  int    `json:"lowerPriceForSale" dc:"最低可售价"`
		UpperPriceForSale  int    `json:"upperPriceForSale" dc:"最高可售价"`
		Popularity         string `json:"popularity" dc:"人气"`
	} `json:"price" dc:"价格"`
}

// 类型转换后的数据类型
type RosterItemModel struct {
	PlayerID    uint   `json:"playerId" dc:"球员ID"`
	Grade       uint8  `json:"grade" dc:"等级"`
	ShowName    string `json:"showName" dc:"展示名称"`
	PlayerEn    string `json:"PlayerEnName" dc:"球员英文名称"`
	PlayerImg   string `json:"playerImg" dc:"球员图片"`
	TeamAbbr    string `json:"teamAbbr" dc:"球队"`
	CardTypeStr string `json:"cardType" dc:"系列: 1.现役 2.复刻 3.历史 4.自建 5.收藏"`
	VersionStr  string `json:"Version" dc:"球员年代，0 表示现役"`
	OverAll     int    `json:"overAll" dc:"球员能力值"`
	Price       struct {
		StandardPrice      int    `json:"standardPrice" dc:"标准价格"`
		CurrentLowestPrice string `json:"currentLowestPrice" dc:"当前出售的最低价格"`
		LowerPriceForSale  int    `json:"lowerPriceForSale" dc:"最低可售价"`
		UpperPriceForSale  int    `json:"upperPriceForSale" dc:"最高可售价"`
		Popularity         string `json:"popularity" dc:"人气"`
	} `json:"price" dc:"价格"`
}

// FetchRoster fetches current roster data from OL2 API by team.
// teamId 指定球队；page 为页码；lowPrice 固定为 0。
func (c *Client) FetchRoster(ctx context.Context, teamId int, page int) (*APIResponse, error) {
	ts := time.Now().UnixMilli()

	req, err := http.NewRequestWithContext(
		ctx,
		http.MethodGet,
		c.cfg.BaseURL,
		nil,
	)
	if err != nil {
		return nil, logger.HTTPError(err)
	}

	nonceStr := c.generateNonceStr(5)

	q := req.URL.Query()
	q.Set("openid", c.cfg.OpenID)            // 用户 openid
	q.Set("access_token", c.cfg.AccessToken) // 用户 access_token
	q.Set("teamId", strconv.Itoa(teamId))    // 指定球队
	q.Set("page", strconv.Itoa(page))        // 页码
	q.Set("orderBy", "price")                // 排序方式: price 价格，grade 等级，popularity 人气
	q.Set("orientation", "desc")             // 排序方向: desc 降序，asc 升序
	q.Set("cardType", "1")                   // 筛选系列: 1.现役 2.复刻 3.历史 4.自建 5.收藏
	q.Set("badges", "-1")                    // 筛选徽章
	q.Set("grade", "7")                      // 筛选突破等级
	q.Set("lowPrice", "0")                   // 固定为 0
	q.Set("highPrice", "0")                  // 筛选最高价格，0 表示不限制
	q.Set("collapseAll", "false")
	q.Set("versionLabel", "")
	q.Set("source", "trade")
	q.Set("timeStamp", fmt.Sprintf("%d", ts))
	q.Set("nonseStr", nonceStr)
	q.Set("sign", c.generateSign(nonceStr, ts))
	req.URL.RawQuery = q.Encode()

	slog.DebugContext(ctx, "requesting player roster",
		slog.String("module", "crawler"),
		slog.Int("team_id", teamId),
		slog.Int("page", page),
	)
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, logger.HTTPError(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("请求球员数据接口失败，状态码: %d", resp.StatusCode)
	}

	var out APIResponse
	// 使用 jsoniter 解析
	if err := jsoniter.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("解析球员数据失败: %T", err)
	}

	if out.Code != 0 {
		return nil, fmt.Errorf("请求球员数据接口失败，错误码: %d", out.Code)
	}
	slog.DebugContext(ctx, "fetched player roster",
		slog.String("module", "crawler"),
		slog.Int("team_id", teamId),
		slog.Int("page", page),
		slog.Int("count", len(out.Data.RosterList)),
	)

	return &out, nil
}

func (c *Client) generateNonceStr(length int) string {
	const nonceChars = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"

	b := make([]byte, length)
	for i := range b {
		b[i] = nonceChars[rand.IntN(len(nonceChars))]
	}
	return string(b)
}

func (c *Client) generateSign(nonceStr string, timestamp int64) string {
	data := nonceStr + strconv.FormatInt(timestamp, 10)

	hash := sha256.Sum256([]byte(data))
	return hex.EncodeToString(hash[:])
}

// Valid 检查快照和通知共同依赖的球员标识和突破等级。
func (item RosterItemModel) Valid() bool {
	return item.PlayerID > 0 && item.PlayerID <= 1<<32-1 && item.Grade >= 1 && item.Grade <= 7
}

func (c *Client) parseRosterItem(item RosterItem) RosterItemModel {
	playerID, idErr := strconv.ParseUint(item.PlayerID, 10, 32)
	grade, gradeErr := strconv.ParseUint(item.Grade, 10, 8)
	if idErr != nil || gradeErr != nil {
		return RosterItemModel{}
	}
	// 兼容 overAll / over_all 两种字段名，优先取非零值
	overAll := item.OverAll
	if overAll == 0 && item.OverAllSnake != 0 {
		overAll = item.OverAllSnake
	}
	if overAll == 0 {
		slog.Warn("parsed overAll=0 from roster API",
			slog.String("module", "crawler"),
			slog.String("player_id", item.PlayerID),
			slog.String("show_name", item.ShowName),
		)
	}
	return RosterItemModel{
		PlayerID:    uint(playerID),
		Grade:       uint8(grade),
		ShowName:    item.ShowName,
		PlayerEn:    item.PlayerEn,
		PlayerImg:   item.PlayerImg,
		TeamAbbr:    item.TeamAbbr,
		CardTypeStr: item.CardTypeStr,
		VersionStr:  item.VersionStr,
		Price:       item.Price,
		OverAll:     overAll,
	}
}

func (c *Client) ParseRosterItemList(items []RosterItem) []RosterItemModel {
	rosterList := make([]RosterItemModel, 0, len(items))
	for _, raw := range items {
		if item := c.parseRosterItem(raw); item.Valid() {
			rosterList = append(rosterList, item)
		}
	}
	if dropped := len(items) - len(rosterList); dropped > 0 {
		slog.Warn("skipping invalid player IDs or grades", slog.String("module", "crawler"), slog.Int("dropped", dropped))
	}
	return rosterList
}

// --- 道具列表接口 ---

// ItemListResponse 道具列表接口响应
type ItemListResponse struct {
	Code int    `json:"code"`
	Msg  string `json:"msg"`
	Data struct {
		ItemList []ItemListItem `json:"itemList"`
	} `json:"data"`
}

// ItemListItem 接口返回的道具原始条目
type ItemListItem struct {
	ItemId         int    `json:"itemId"`
	Name           string `json:"name"`
	Desc           string `json:"desc"`
	Icon           string `json:"icon"`
	CommodityCount int    `json:"commodityCount"`
	Price          struct {
		StandardPrice      int    `json:"standardPrice"`
		CurrentLowestPrice string `json:"currentLowestPrice"`
		LowerPriceForSale  int    `json:"lowerPriceForSale"`
		UpperPriceForSale  int    `json:"upperPriceForSale"`
		Popularity         string `json:"popularity"`
		SalePrice          int    `json:"salePrice"`
	} `json:"price"`
}

// ItemModel 转换后的道具模型，与落库字段一致
type ItemModel struct {
	ItemID             uint
	Name               string
	Desc               string
	Icon               string
	PriceStandard      int
	PriceCurrentLowest uint
}

// FetchItemList 请求道具列表接口，无需翻页
func (c *Client) FetchItemList(ctx context.Context) (*ItemListResponse, error) {
	ts := time.Now().UnixMilli()
	nonceStr := c.generateNonceStr(5)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.cfg.ItemListURL, nil)
	if err != nil {
		return nil, logger.HTTPError(err)
	}
	q := req.URL.Query()
	q.Set("openid", c.cfg.OpenID)            // 用户 openid
	q.Set("access_token", c.cfg.AccessToken) // 用户 access_token
	q.Set("timeStamp", fmt.Sprintf("%d", ts))
	q.Set("nonseStr", nonceStr)
	q.Set("sign", c.generateSign(nonceStr, ts))
	req.URL.RawQuery = q.Encode()

	slog.DebugContext(ctx, "requesting item list", slog.String("module", "crawler"))
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, logger.HTTPError(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("请求道具列表接口失败，状态码: %d", resp.StatusCode)
	}

	var out ItemListResponse
	if err := jsoniter.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("解析道具列表失败: %T", err)
	}
	if out.Code != 0 {
		return nil, fmt.Errorf("请求道具列表接口失败，错误码: %d", out.Code)
	}
	slog.DebugContext(ctx, "fetched item list",
		slog.String("module", "crawler"),
		slog.Int("count", len(out.Data.ItemList)),
	)
	return &out, nil
}

// ParseItemList 将接口原始条目转为 ItemModel，price_standard 使用 standardPrice，currentLowestPrice 解析为 uint
func (c *Client) ParseItemList(items []ItemListItem) []ItemModel {
	list := make([]ItemModel, len(items))
	for i := range items {
		item := &items[i]
		priceStandard := item.Price.StandardPrice
		if priceStandard == 0 && item.Price.SalePrice > 0 {
			priceStandard = item.Price.SalePrice
		}
		currentLowest := uint(0)
		if item.Price.CurrentLowestPrice != "" && item.Price.CurrentLowestPrice != "0" {
			if v, err := strconv.Atoi(item.Price.CurrentLowestPrice); err == nil && v > 0 {
				currentLowest = uint(v)
			}
		}
		list[i] = ItemModel{
			ItemID:             uint(item.ItemId),
			Name:               item.Name,
			Desc:               item.Desc,
			Icon:               item.Icon,
			PriceStandard:      priceStandard,
			PriceCurrentLowest: currentLowest,
		}
	}
	return list
}
