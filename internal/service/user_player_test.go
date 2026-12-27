package service

import (
	"context"
	"testing"

	"o2stock-crawler/internal/db/repositories"
)

type mockPlayerFavorites struct {
	repositories.FavRepositoryInterface
	ids map[uint]bool
}

func (m *mockPlayerFavorites) Count(_ context.Context, _, id uint) (int64, error) {
	if m.ids[id] {
		return 1, nil
	}
	return 0, nil
}

func (m *mockPlayerFavorites) CountUserTotal(context.Context, uint) (int64, error) {
	return int64(len(m.ids)), nil
}

func (m *mockPlayerFavorites) Add(_ context.Context, _, id uint) error {
	m.ids[id] = true
	return nil
}

func TestUserFavLimit(t *testing.T) {
	ctx := t.Context()
	repo := &mockPlayerFavorites{ids: make(map[uint]bool)}
	userSvc := &UserPlayerService{favRepo: repo}
	userID := uint(1)

	// 1. Insert 50 favs
	for i := 0; i < 50; i++ {
		pid := uint(20000 + i)
		err := userSvc.FavPlayer(ctx, userID, pid)
		if err != nil {
			t.Fatalf("failed to insert fav %d: %v", i, err)
		}
	}

	// 2. Try to insert 51st fav
	err := userSvc.FavPlayer(ctx, userID, 30000)
	if len(repo.ids) != 50 {
		t.Fatalf("got %d favorites", len(repo.ids))
	}
	if err == nil {
		t.Fatal("expected error when exceeding fav limit, got nil")
	}
	if err.Error() != "fav limit exceeded (max 50)" {
		t.Fatalf("expected 'fav limit exceeded (max 50)', got '%v'", err)
	}
}
