package controller

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"o2stock-crawler/api"
	"o2stock-crawler/internal/db"
	"o2stock-crawler/internal/middleware"
	"o2stock-crawler/internal/service"

	"github.com/golang-jwt/jwt/v5"
)

type userIDContextKey struct{}

type AuthController struct {
	authService *service.AuthService
}

func NewAuthController(database *db.DB, cfg *db.Config) *AuthController {
	return &AuthController{
		authService: service.NewAuthService(database, cfg),
	}
}

// Login 登录接口（新用户注册时记录 reg_os、reg_ip）
func (c *AuthController) Login() http.HandlerFunc {
	return middleware.API(func(r *http.Request) (any, *middleware.APIError) {
		var req struct {
			Code   string `json:"code"`
			Nick   string `json:"nickname"`
			Avatar string `json:"avatar"`
		}
		if err := middleware.DecodeJSONBody(r, &req); err != nil {
			return nil, &middleware.APIError{Status: http.StatusBadRequest, Code: http.StatusBadRequest, Msg: "invalid request body"}
		}

		if req.Code == "" {
			return nil, &middleware.APIError{Status: http.StatusBadRequest, Code: http.StatusBadRequest, Msg: "missing code"}
		}

		client := middleware.MustGetClient(r.Context())
		var regOS int
		var regIP []byte
		if client != nil {
			regOS = client.OS
			regIP = client.IP
		}
		user, token, err := c.authService.LoginWithWechat(r.Context(), service.WechatLoginUserInfo{
			Code:   req.Code,
			Nick:   req.Nick,
			Avatar: "",
			RegOS:  regOS,
			RegIP:  regIP,
		})
		if err != nil {
			slog.ErrorContext(r.Context(), "wechat login failed",
				slog.String("module", "auth"),
				slog.Any("err", err),
			)
			return nil, &middleware.APIError{Status: http.StatusInternalServerError, Code: http.StatusInternalServerError, Msg: "登录失败，请稍后重试"}
		}

		return map[string]any{
			"user":  service.ToUserDTO(user),
			"token": token,
		}, nil
	})
}

// Middleware 鉴权中间件（强制登录）
func (c *AuthController) Middleware(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		authHeader := r.Header.Get("Authorization")
		if authHeader == "" {
			writeUnauthorized(w, "missing authorization header")
			return
		}

		parts := strings.SplitN(authHeader, " ", 2)
		if len(parts) != 2 || parts[0] != "Bearer" || strings.TrimSpace(parts[1]) == "" {
			writeUnauthorized(w, "invalid authorization format")
			return
		}

		token := parts[1]
		userID, err := c.authService.VerifyToken(token)
		if err != nil {
			// 处理过期但仍在宽限期内的情况
			if errors.Is(err, jwt.ErrTokenExpired) {
				newToken, newUserID, refreshErr := c.authService.RefreshToken(token)
				if refreshErr == nil {
					w.Header().Set("X-New-Token", newToken)
					w.Header().Set("Access-Control-Expose-Headers", "X-New-Token,X-Request-Id")
					middleware.SetClientUserID(r.Context(), newUserID)
					ctx := context.WithValue(r.Context(), userIDContextKey{}, newUserID)
					next(w, r.WithContext(ctx))
					return
				}
				slog.WarnContext(r.Context(), "refresh expired token failed",
					slog.String("module", "auth"),
					slog.Any("err", refreshErr),
				)
			}
			writeUnauthorized(w, "invalid or expired token")
			return
		}

		// 主动刷新：如果 Token 没过期但快过期了，也下发一个新 Token
		if c.authService.IsTokenNearExpiry(token) {
			if newToken, _, refreshErr := c.authService.RefreshToken(token); refreshErr == nil {
				w.Header().Set("X-New-Token", newToken)
				w.Header().Set("Access-Control-Expose-Headers", "X-New-Token,X-Request-Id")
			}
		}

		middleware.SetClientUserID(r.Context(), userID)
		ctx := context.WithValue(r.Context(), userIDContextKey{}, userID)
		next(w, r.WithContext(ctx))
	}
}

// OptionalMiddleware 可选鉴权中间件
// 如果 Header 中包含 Token 且验证通过，则注入 UserID；否则视为匿名用户放行。
func (c *AuthController) OptionalMiddleware(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		authHeader := r.Header.Get("Authorization")
		if authHeader != "" {
			parts := strings.SplitN(authHeader, " ", 2)
			if len(parts) == 2 && parts[0] == "Bearer" && strings.TrimSpace(parts[1]) != "" {
				token := parts[1]
				userID, err := c.authService.VerifyToken(token)
				if err == nil {
					if c.authService.IsTokenNearExpiry(token) {
						if newToken, _, refreshErr := c.authService.RefreshToken(token); refreshErr == nil {
							w.Header().Set("X-New-Token", newToken)
							w.Header().Set("Access-Control-Expose-Headers", "X-New-Token,X-Request-Id")
						}
					}
					middleware.SetClientUserID(r.Context(), userID)
					ctx := context.WithValue(r.Context(), userIDContextKey{}, userID)
					next(w, r.WithContext(ctx))
					return
				} else if errors.Is(err, jwt.ErrTokenExpired) {
					if newToken, newUserID, refreshErr := c.authService.RefreshToken(token); refreshErr == nil {
						w.Header().Set("X-New-Token", newToken)
						w.Header().Set("Access-Control-Expose-Headers", "X-New-Token,X-Request-Id")
						middleware.SetClientUserID(r.Context(), newUserID)
						ctx := context.WithValue(r.Context(), userIDContextKey{}, newUserID)
						next(w, r.WithContext(ctx))
						return
					}
				}
			}
		}
		next(w, r)
	}
}

func writeUnauthorized(w http.ResponseWriter, msg string) {
	middleware.WriteJSONStatus(w, http.StatusUnauthorized, api.Error(http.StatusUnauthorized, msg))
}

// GetUserIDFromContext 从 Context 获取 UserID
func GetUserIDFromContext(ctx context.Context) (uint, bool) {
	id, ok := ctx.Value(userIDContextKey{}).(uint)
	return id, ok
}
