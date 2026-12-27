package service

import (
	"testing"
	"time"

	"o2stock-crawler/internal/crawler"
)

func TestSnapshotService_GradeFactor(t *testing.T) {
	svc := &SnapshotService{}
	cases := []struct {
		grade uint8
		want  int
	}{
		{0, 1},
		{1, 1},
		{2, 2}, {3, 4}, {4, 8}, {6, 32},
		{5, 16},
		{7, 64},
	}
	for _, tc := range cases {
		if got := svc.gradeFactor(tc.grade); got != tc.want {
			t.Errorf("gradeFactor(%d) = %d, want %d", tc.grade, got, tc.want)
		}
	}
}

func TestSaveSnapshotSkipsInvalidRowsBeforeDB(t *testing.T) {
	rows := []crawler.RosterItemModel{
		{PlayerID: 1, Grade: 0}, {PlayerID: 1, Grade: 8}, {PlayerID: 1, Grade: 255}, {PlayerID: 0, Grade: 7},
	}
	for i := range rows {
		rows[i].Price.StandardPrice = 640000
	}
	if err := NewSnapshotService(nil).SaveSnapshot(t.Context(), rows, time.Now()); err != nil {
		t.Fatal(err)
	}
}
