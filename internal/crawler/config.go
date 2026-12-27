package crawler

import (
	"errors"
	"os"
)

// Config holds API-related configuration.
type Config struct {
	OpenID      string
	AccessToken string
	NonseStr    string
	Sign        string
	BaseURL     string
	ItemListURL string // 道具列表接口 URL，可选环境变量 OL2_ITEM_LIST_URL
}

// LoadConfigFromEnv loads crawler config from environment variables.
//
// Required:
//   - OL2_OPENID
//   - OL2_ACCESS_TOKEN
//
// Optional:
//   - OL2_SIGN (client 每次请求会动态计算签名，此处仅保留兼容)
//   - OL2_NONSE_STR
//   - OL2_BASE_URL
//   - OL2_ITEM_LIST_URL
func LoadConfigFromEnv() (*Config, error) {
	openID := os.Getenv("OL2_OPENID")
	accessToken := os.Getenv("OL2_ACCESS_TOKEN")
	sign := os.Getenv("OL2_SIGN")

	if openID == "" || accessToken == "" {
		return nil, errors.New("missing OL2_OPENID or OL2_ACCESS_TOKEN")
	}

	nonseStr := os.Getenv("OL2_NONSE_STR")
	baseURL := os.Getenv("OL2_BASE_URL")
	itemListURL := os.Getenv("OL2_ITEM_LIST_URL")
	return &Config{
		OpenID:      openID,
		AccessToken: accessToken,
		NonseStr:    nonseStr,
		Sign:        sign,
		BaseURL:     baseURL,
		ItemListURL: itemListURL,
	}, nil
}
