package crawler

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"testing"
)

func TestParseRosterItemList(t *testing.T) {
	var items []RosterItem
	for _, g := range []string{"", "x", "-1", "0", "8", "257", "263", "99999999999999999999999"} {
		items = append(items, RosterItem{PlayerID: "1", Grade: g, OverAll: 90})
	}
	for _, id := range []string{"", "0", "-1", "x", "4294967296"} {
		items = append(items, RosterItem{PlayerID: id, Grade: "7", OverAll: 90})
	}
	for n := 1; n <= 7; n++ {
		items = append(items, RosterItem{PlayerID: strconv.Itoa(n), Grade: strconv.Itoa(n), OverAll: 90})
	}
	got := new(Client).ParseRosterItemList(items)
	if len(got) != 7 {
		t.Fatalf("unexpected valid rows: %d", len(got))
	}
	for i, item := range got {
		if item.Grade != uint8(i+1) || item.PlayerID != uint(i+1) {
			t.Errorf("wrong row at %d: %+v", i, item)
		}
	}
}

type offlineTransport struct{}

func (offlineTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return nil, errors.New(r.URL.String())
}

func TestOL2TransportErrorRedacted(t *testing.T) {
	c := NewClient(&Config{BaseURL: "https://example.invalid", ItemListURL: "https://example.invalid", OpenID: "private-id", AccessToken: "private-token"})
	c.client.Transport = offlineTransport{}
	_, rosterErr := c.FetchRoster(t.Context(), 1, 1)
	_, itemErr := c.FetchItemList(t.Context())
	for _, err := range []error{rosterErr, itemErr} {
		if err == nil || strings.Contains(err.Error(), "private-") || strings.Contains(err.Error(), "sign=") {
			t.Fatalf("unsafe error: %v", err)
		}
	}
}
