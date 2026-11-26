package entitlement

import (
	"testing"
	"time"
)

func TestDecide(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	future := now.Add(time.Hour)
	past := now.Add(-time.Hour)
	cases := []struct {
		name         string
		premium      bool
		tier, status string
		expires      *time.Time
		want         bool
		reason       string
	}{
		{"free catalog track", false, "free", "active", nil, true, "available"},
		{"premium track needs plan", true, "free", "active", nil, false, "premium_subscription_required"},
		{"active premium", true, "premium", "active", &future, true, "premium_subscription_active"},
		{"expired premium", true, "premium", "active", &past, false, "subscription_expired"},
		{"canceled premium", true, "premium", "canceled", nil, false, "premium_subscription_required"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Decide(tc.premium, tc.tier, tc.status, tc.expires, now)
			if got.Allowed != tc.want || got.Reason != tc.reason {
				t.Fatalf("got %+v", got)
			}
		})
	}
}
