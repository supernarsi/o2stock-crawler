package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"o2stock-crawler/internal/config"
	"o2stock-crawler/internal/db"
	"o2stock-crawler/internal/db/repositories"
	"o2stock-crawler/internal/entity"
	"o2stock-crawler/internal/wechat"

	"github.com/golang-jwt/jwt/v5"
	"gorm.io/gorm"
)

const (
	TokenExpiration       = 7 * 24 * time.Hour  // Token 有效期
	TokenRefreshThreshold = 2 * 24 * time.Hour  // 剩余多少时间触发刷新
	TokenGracePeriod      = 40 * 24 * time.Hour // 过期后多久内仍允许刷新（宽限期）
)

type AuthService struct {
	db       *db.DB
	dbConfig *db.Config
	userRepo *repositories.UserRepository
	wxClient *wechat.Client
}

// WechatLoginUserInfo 微信登录用户信息
type WechatLoginUserInfo struct {
	Code   string `json:"code"`
	Nick   string `json:"nick"`
	Avatar string `json:"avatar"`
	RegOS  int    `json:"reg_os"` // 注册时的系统：1.iOS；2.安卓；3.鸿蒙；0.未知
	RegIP  []byte `json:"-"`      // 注册时的 IP（由服务端从请求解析，varbinary(16)）
}

// WechatLoginResponse 微信登录接口响应
type WechatLoginResponse = wechat.Code2SessionResp

// UserClaims 自定义 JWT Claims
type UserClaims struct {
	UserID uint `json:"user_id"`
	jwt.RegisteredClaims
}

func NewAuthService(database *db.DB, dbConfig *db.Config) *AuthService {
	var userRepo *repositories.UserRepository
	if database != nil {
		userRepo = repositories.NewUserRepository(database.DB)
	}
	var wxClient *wechat.Client
	if dbConfig != nil {
		wxClient = wechat.NewClient(config.WechatConfig{
			AppID:     dbConfig.WxAppID,
			AppSecret: dbConfig.WxAppSecret,
		})
	}
	return &AuthService{
		db:       database,
		dbConfig: dbConfig,
		userRepo: userRepo,
		wxClient: wxClient,
	}
}

// LoginWithWechat 使用微信 Code 登录
func (s *AuthService) LoginWithWechat(ctx context.Context, info WechatLoginUserInfo) (*entity.User, string, error) {
	wxResp, err := s.code2Session(ctx, info.Code)
	if err != nil {
		return nil, "", fmt.Errorf("wechat login failed: %w", err)
	}

	user, err := s.userRepo.GetByOpenID(ctx, wxResp.OpenID)
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, "", err
	}

	if user == nil {
		now := time.Now()
		user = &entity.User{
			WxOpenID:     wxResp.OpenID,
			WxUnionID:    wxResp.UnionID,
			WxSessionKey: wxResp.SessionKey,
			Nick:         info.Nick,
			Avatar:       info.Avatar,
			Sta:          1,
			CTime:        now,
			RegOS:        info.RegOS,
			RegIP:        info.RegIP,
			LoginTime:    &now,
		}
		if err := s.userRepo.Create(ctx, user); err != nil {
			return nil, "", fmt.Errorf("create user failed: %w", err)
		}
	} else if user.Sta == 2 {
		return nil, "", fmt.Errorf("user is banned")
	} else {
		now := time.Now()
		user.LoginTime = &now
		if err := s.userRepo.UpdateLoginTime(ctx, user.ID, now); err != nil {
			slog.WarnContext(ctx, "update user login time failed",
				slog.String("module", "auth"),
				slog.Uint64("user_id", uint64(user.ID)),
				slog.Any("err", err),
			)
		}
	}

	token, err := s.GenerateToken(user.ID)
	if err != nil {
		return nil, "", fmt.Errorf("generate token failed: %w", err)
	}
	return user, token, nil
}

// GenerateToken 生成 JWT Token
func (s *AuthService) GenerateToken(userID uint) (string, error) {
	now := time.Now()
	claims := UserClaims{
		UserID: userID,
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(now.Add(TokenExpiration)),
			IssuedAt:  jwt.NewNumericDate(now),
			NotBefore: jwt.NewNumericDate(now),
			Issuer:    "o2stock-api",
		},
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return token.SignedString([]byte(s.dbConfig.JWTSecret))
}

func (s *AuthService) keyFunc(token *jwt.Token) (any, error) {
	if _, ok := token.Method.(*jwt.SigningMethodHMAC); !ok {
		return nil, fmt.Errorf("unexpected signing method: %v", token.Header["alg"])
	}
	return []byte(s.dbConfig.JWTSecret), nil
}

// VerifyToken 验证 JWT Token 并返回 UserID
func (s *AuthService) VerifyToken(tokenString string) (uint, error) {
	token, err := jwt.ParseWithClaims(tokenString, &UserClaims{}, s.keyFunc)
	if err != nil {
		return 0, err
	}
	if claims, ok := token.Claims.(*UserClaims); ok && token.Valid {
		return claims.UserID, nil
	}
	return 0, fmt.Errorf("invalid token claims")
}

// RefreshToken 尝试刷新 Token；即使 Token 已过期，只要签名与算法合法且仍在宽限期内，就允许刷新。
func (s *AuthService) RefreshToken(tokenString string) (string, uint, error) {
	// 单次解析：严格校验 HMAC 签名算法与签名本身，仅跳过 exp 校验以便在宽限期内刷新
	token, err := jwt.ParseWithClaims(
		tokenString,
		&UserClaims{},
		s.keyFunc,
		jwt.WithoutClaimsValidation(),
	)
	if err != nil {
		return "", 0, err
	}
	claims, ok := token.Claims.(*UserClaims)
	if !ok || !token.Valid || claims.UserID == 0 {
		return "", 0, fmt.Errorf("invalid token claims")
	}
	if claims.ExpiresAt == nil {
		return "", 0, fmt.Errorf("token missing expiration claim")
	}
	if time.Now().After(claims.ExpiresAt.Time.Add(TokenGracePeriod)) {
		return "", 0, fmt.Errorf("token expired and beyond grace period")
	}
	newToken, err := s.GenerateToken(claims.UserID)
	if err != nil {
		return "", 0, err
	}
	return newToken, claims.UserID, nil
}

// IsTokenNearExpiry 检查 Token 是否接近过期
func (s *AuthService) IsTokenNearExpiry(tokenString string) bool {
	token, _, err := new(jwt.Parser).ParseUnverified(tokenString, &UserClaims{})
	if err != nil {
		return false
	}
	if claims, ok := token.Claims.(*UserClaims); ok && claims.ExpiresAt != nil {
		return time.Until(claims.ExpiresAt.Time) < TokenRefreshThreshold
	}
	return false
}

func (s *AuthService) code2Session(ctx context.Context, code string) (*WechatLoginResponse, error) {
	client := s.wxClient
	if client == nil && s.dbConfig != nil {
		client = wechat.NewClient(config.WechatConfig{
			AppID:     s.dbConfig.WxAppID,
			AppSecret: s.dbConfig.WxAppSecret,
		})
	}
	if client == nil {
		return nil, fmt.Errorf("missing wechat config")
	}
	return client.Code2Session(ctx, code)
}
