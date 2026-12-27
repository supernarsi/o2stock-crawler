package controller

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"o2stock-crawler/api"
	"o2stock-crawler/internal/db"
	"o2stock-crawler/internal/entity"

	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestSubscribeLineup(t *testing.T) {
	g, err := gorm.Open(mysql.New(mysql.Config{DSN: "stub@tcp(localhost:3306)/stub", SkipInitializeWithVersion: true}), &gorm.Config{DryRun: true, DisableAutomaticPing: true, SkipDefaultTransaction: true, Logger: logger.Discard})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := g.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var stored int
	var fail bool
	if err := g.Callback().Create().After("gorm:create").Register("test:subscription", func(tx *gorm.DB) {
		if fail {
			tx.AddError(errors.New("private database error"))
			return
		}
		stored = int(tx.Statement.Dest.(*entity.LineupSubscribe).Status)
		if !strings.Contains(tx.Statement.SQL.String(), "ON DUPLICATE KEY UPDATE") {
			t.Error("missing upsert")
		}
	}); err != nil {
		t.Fatal(err)
	}
	h := NewAPI(&db.DB{DB: g}, &db.Config{}).SubscribeLineup()
	for _, tc := range []struct {
		body         string
		status, want int
	}{
		{"", 400, -1}, {"{}", 400, -1}, {`{"subscribe":null}`, 400, -1}, {"{", 400, -1},
		{`{"subscribe":false}`, 200, 0}, {`{"subscribe":true}`, 200, 1}, {`{"subscribe":false}`, 200, 0},
		{`{"subscribe":true}`, 401, -1}, {`{"subscribe":true}`, 500, -1},
	} {
		stored = -1
		fail = tc.status == 500
		r := httptest.NewRequest(http.MethodPost, "/nba/lineup/subscribe", strings.NewReader(tc.body))
		if tc.status != 401 {
			r = r.WithContext(context.WithValue(r.Context(), userIDContextKey{}, uint(42)))
		}
		w := httptest.NewRecorder()
		h(w, r)
		var result api.Response
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if stored != tc.want || w.Code != tc.status || (tc.status != 200 && result.Code != tc.status) || strings.Contains(w.Body.String(), "private") || !strings.HasPrefix(w.Result().Header.Get("Content-Type"), "application/json") {
			t.Errorf("%+v: stored=%d response=%d %s", tc, stored, w.Code, w.Body.String())
		}
		if tc.status == 200 && (result.Code != 0 || result.Data.(map[string]any)["subscribed"] != (stored == 1)) {
			t.Error(w.Body.String())
		}
	}
}
