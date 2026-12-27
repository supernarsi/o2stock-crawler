package wechat

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"o2stock-crawler/internal/config"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestClientRedaction(t *testing.T) {
	for _, offline := range []bool{false, true} {
		c := NewClient(config.WechatConfig{AppID: "test", AppSecret: "PRIVATE_SECRET"})
		c.httpc.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if offline {
				return nil, errors.New(r.URL.String())
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"errcode":1,"errmsg":"PRIVATE_MESSAGE"}`))}, nil
		})
		_, loginErr := c.Code2Session(t.Context(), "PRIVATE_CODE")
		_, tokenErr := c.getToken(t.Context())
		c.token = "PRIVATE_TOKEN"
		c.expiresAt = time.Now().Add(time.Hour)
		sendErr := c.SendSubscribeWithContext(t.Context(), "user", "id", "page", nil)
		for _, err := range []error{loginErr, tokenErr, sendErr} {
			if err == nil || strings.Contains(err.Error(), "PRIVATE_") {
				t.Fatalf("unsafe error: %v", err)
			}
		}
	}
}

func TestNotificationCancellation(t *testing.T) {
	c := NewClient(config.WechatConfig{})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	c.httpc.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		cancel()
		if r.Context().Err() == nil {
			t.Error("request lost cancellation")
		}
		return nil, context.Canceled
	})
	if err := c.SendLineupNotifyWithContext(ctx, "user", "template", "page", 1); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
