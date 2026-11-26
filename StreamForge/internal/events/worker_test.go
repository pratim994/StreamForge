package events

import "testing"

func TestRetryPolicy(t *testing.T) {
	cases := []struct {
		attempt int
		delay   float64
		status  string
	}{{1, 2, "pending"}, {4, 16, "pending"}, {9, 300, "pending"}, {10, 300, "failed"}, {20, 300, "failed"}}
	for _, tc := range cases {
		if got := retryDelay(tc.attempt); got != tc.delay {
			t.Errorf("retryDelay(%d)=%v want %v", tc.attempt, got, tc.delay)
		}
		if got := deliveryStatus(tc.attempt); got != tc.status {
			t.Errorf("deliveryStatus(%d)=%q want %q", tc.attempt, got, tc.status)
		}
	}
}
