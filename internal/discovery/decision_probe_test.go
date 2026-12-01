package discovery

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestBeforeDecisionProbeChargesAndPaces(t *testing.T) {
	now := time.Unix(100, 0)
	var waits []time.Duration
	ctx := WithTestClock(context.Background(), func() time.Time { return now }, func(_ context.Context, delay time.Duration) error {
		waits = append(waits, delay)
		now = now.Add(delay)
		return nil
	})
	session, err := New(ctx, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	for range 2 {
		if err := session.BeforeDecisionProbe(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if session.Requests() != 2 || len(waits) != 1 || waits[0] != 500*time.Millisecond {
		t.Fatalf("requests = %d, waits = %v", session.Requests(), waits)
	}
	if err := session.BeforeDecisionProbe(ctx); !errors.Is(err, ErrLimit) || session.Requests() != 2 {
		t.Fatalf("budget error = %v, requests = %d", err, session.Requests())
	}
}
