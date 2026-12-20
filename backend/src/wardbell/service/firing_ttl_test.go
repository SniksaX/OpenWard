package service

import (
	"context"
	"testing"
	"time"
)

func alertEndsAt(t *testing.T, value string) time.Time {
	t.Helper()
	if value == "" {
		t.Fatal("firing or resolve payload has no endsAt")
	}
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		t.Fatalf("endsAt %q is not RFC3339: %v", value, err)
	}
	return parsed
}

func TestFiringAlertEndsAtExceedsDedupWindow(t *testing.T) {
	svc, prom, am, queries, clock := newFixtures(t)
	prom.setSignal(queries, "mirror_drop_server_to_admin", "value", "5")
	if _, err := svc.Tick(context.Background()); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	alert := am.last(t)
	endsAt := alertEndsAt(t, alert.EndsAt)
	now := clock.Now()
	if !endsAt.After(now.Add(PlaceholderDedupWindow)) {
		t.Fatalf("firing endsAt = %v, want strictly after now + dedup window (%v)", endsAt, now.Add(PlaceholderDedupWindow))
	}
	if !endsAt.Equal(now.Add(PlaceholderFiringTTL)) {
		t.Fatalf("firing endsAt = %v, want now + PlaceholderFiringTTL (%v)", endsAt, now.Add(PlaceholderFiringTTL))
	}
}

func TestResolveAlertEndsAtIsNow(t *testing.T) {
	svc, prom, am, queries, clock := newFixtures(t)
	prom.setSignal(queries, "mirror_drop_server_to_admin", "value", "5")
	if _, err := svc.Tick(context.Background()); err != nil {
		t.Fatalf("firing Tick: %v", err)
	}
	prom.setSignal(queries, "mirror_drop_server_to_admin", "value", "0")
	clock.Advance(time.Minute)
	first, err := svc.Tick(context.Background())
	if err != nil {
		t.Fatalf("first ignore Tick: %v", err)
	}
	if first.Resolved {
		t.Fatalf("first ignore tick resolved early: %+v", first)
	}
	clock.Advance(time.Minute)
	second, err := svc.Tick(context.Background())
	if err != nil {
		t.Fatalf("second ignore Tick: %v", err)
	}
	if !second.Resolved {
		t.Fatalf("second ignore tick did not resolve: %+v", second)
	}
	resolved := am.last(t)
	endsAt := alertEndsAt(t, resolved.EndsAt)
	if !endsAt.Equal(clock.Now()) {
		t.Fatalf("resolve endsAt = %v, want now (%v)", endsAt, clock.Now())
	}
}

func TestFiringTTLAppliesToSelfFailureAndHistoryFailure(t *testing.T) {
	svc, _, am, _, clock := newFixtures(t)
	now := clock.Now()
	tests := []struct {
		name  string
		build func() (map[string]string, map[string]string)
	}{
		{name: "self_failure", build: selfFailureAlert},
		{name: "history_failure", build: historyFailureAlert},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			labels, annotations := tc.build()
			var slot *activeAlert
			posted, deduplicated, postFailure := svc.postOrDedupSlot(context.Background(), now, tc.name, labels, annotations, &slot)
			if !posted || deduplicated || postFailure {
				t.Fatalf("post result posted=%v dedup=%v failure=%v", posted, deduplicated, postFailure)
			}
			alert := am.last(t)
			endsAt := alertEndsAt(t, alert.EndsAt)
			if !endsAt.Equal(now.Add(PlaceholderFiringTTL)) {
				t.Fatalf("firing endsAt = %v, want now + PlaceholderFiringTTL (%v)", endsAt, now.Add(PlaceholderFiringTTL))
			}
		})
	}
}

func TestFifteenMinuteEventProducesOnlyFiringRepostAndResolve(t *testing.T) {
	svc, prom, am, queries, clock := newFixtures(t)
	prom.setSignal(queries, "mirror_drop_server_to_admin", "value", "5")
	start := clock.Now()
	// Fifteen active ticks, one per minute, model a 15 minute event.
	for i := 0; i < 15; i++ {
		if _, err := svc.Tick(context.Background()); err != nil {
			t.Fatalf("active Tick %d: %v", i, err)
		}
		clock.Advance(time.Minute)
	}
	// The active event ended; two consecutive ignore ticks are needed by the
	// placeholder resolve rule.
	prom.setSignal(queries, "mirror_drop_server_to_admin", "value", "0")
	firstIgnore, err := svc.Tick(context.Background())
	if err != nil {
		t.Fatalf("first ignore Tick: %v", err)
	}
	clock.Advance(time.Minute)
	secondIgnore, err := svc.Tick(context.Background())
	if err != nil {
		t.Fatalf("second ignore Tick: %v", err)
	}
	if firstIgnore.Resolved || !secondIgnore.Resolved {
		t.Fatalf("ignore decisions resolved=%v/%v, want false/true", firstIgnore.Resolved, secondIgnore.Resolved)
	}

	alerts := am.all()
	if len(alerts) != 3 {
		t.Fatalf("alerts posted = %d, want firing, repost and resolve only: %+v", len(alerts), alerts)
	}
	wantEndsAt := []time.Time{
		start.Add(PlaceholderFiringTTL),
		start.Add(PlaceholderDedupWindow).Add(PlaceholderFiringTTL),
		start.Add(16 * time.Minute),
	}
	for i, alert := range alerts {
		endsAt := alertEndsAt(t, alert.EndsAt)
		if !endsAt.Equal(wantEndsAt[i]) {
			t.Fatalf("alert %d endsAt = %v, want %v (labels %v)", i, endsAt, wantEndsAt[i], alert.Labels)
		}
	}
	if !alertEndsAt(t, alerts[0].EndsAt).After(start.Add(PlaceholderDedupWindow)) {
		t.Fatalf("first firing endsAt %q is not after the dedup window", alerts[0].EndsAt)
	}
	if !alertEndsAt(t, alerts[1].EndsAt).After(start.Add(PlaceholderDedupWindow).Add(PlaceholderDedupWindow)) {
		t.Fatalf("repost endsAt %q is not a future firing lifetime", alerts[1].EndsAt)
	}
	if got := alertEndsAt(t, alerts[2].EndsAt); !got.Equal(start.Add(16 * time.Minute)) {
		t.Fatalf("resolve endsAt = %v, want the resolve tick time", got)
	}
}
