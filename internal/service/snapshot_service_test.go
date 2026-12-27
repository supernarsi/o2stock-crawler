package service

import "testing"

func TestSnapshotService_GradeFactor(t *testing.T) {
	svc := &SnapshotService{}
	cases := []struct {
		grade uint8
		want  int
	}{
		{0, 1},
		{1, 1},
		{2, 2},
		{5, 16},
		{7, 64},
	}
	for _, tc := range cases {
		if got := svc.gradeFactor(tc.grade); got != tc.want {
			t.Errorf("gradeFactor(%d) = %d, want %d", tc.grade, got, tc.want)
		}
	}
}
