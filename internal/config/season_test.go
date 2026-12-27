package config

import "testing"

func TestNBASeason(t *testing.T) {
	for _, tc := range []struct{ nba, ipi, write, read string }{
		{"", "", DefaultNBASeason, DefaultNBASeason},
		{" 2026-27 ", " ", "2026-27", "2026-27"},
		{"", "2026-27", "2026-27", "2026-27"},
		{"2026-27", " 2025-26 ", "2026-27", "2025-26"},
	} {
		t.Setenv("NBA_SEASON", tc.nba)
		t.Setenv("IPI_SEASON", tc.ipi)
		if w, r := NBASeason(), LoadIPIConfigFromEnv().Season; w != tc.write || r != tc.read {
			t.Errorf("%+v: got write=%s read=%s", tc, w, r)
		}
	}
}
