package services

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func failN(l *LoginLimiter, n int, ip, email string) {
	for i := 0; i < n; i++ {
		l.RecordFailure(ip, email)
	}
}

func TestLoginLimiterBlocksAfterMaxFailures(t *testing.T) {
	clock := newFakeClock()
	l := newLoginLimiter(clock.Now)

	failN(l, loginMaxFailures-1, "10.200.200.5", "alice@ow.test")
	if _, blocked := l.Check("10.200.200.5", "alice@ow.test"); blocked {
		t.Fatalf("blocked after %d failures, want allowed", loginMaxFailures-1)
	}
	l.RecordFailure("10.200.200.5", "alice@ow.test")
	retry, blocked := l.Check("10.200.200.5", "alice@ow.test")
	if !blocked {
		t.Fatalf("not blocked after %d failures", loginMaxFailures)
	}
	if retry != loginWindow {
		t.Fatalf("retry = %s, want %s", retry, loginWindow)
	}
	clock.Advance(5 * time.Minute)
	if retry, _ := l.Check("10.200.200.5", "alice@ow.test"); retry != 10*time.Minute {
		t.Fatalf("retry after 5m = %s, want 10m", retry)
	}
}

func TestLoginLimiterWindowExpiry(t *testing.T) {
	clock := newFakeClock()
	l := newLoginLimiter(clock.Now)

	failN(l, loginMaxFailures, "10.200.200.5", "alice@ow.test")
	clock.Advance(loginWindow - time.Second)
	if _, blocked := l.Check("10.200.200.5", "alice@ow.test"); !blocked {
		t.Fatal("unblocked before the window ended")
	}
	clock.Advance(time.Second)
	if _, blocked := l.Check("10.200.200.5", "alice@ow.test"); blocked {
		t.Fatal("still blocked once the window ended")
	}

	// A failure after expiry starts a new window with a count of one.
	l.RecordFailure("10.200.200.5", "alice@ow.test")
	failN(l, loginMaxFailures-2, "10.200.200.5", "alice@ow.test")
	if _, blocked := l.Check("10.200.200.5", "alice@ow.test"); blocked {
		t.Fatal("old failures leaked into the new window")
	}
}

func TestLoginLimiterFailuresSpreadOverWindowsDoNotBlock(t *testing.T) {
	clock := newFakeClock()
	l := newLoginLimiter(clock.Now)
	for i := 0; i < 3*loginMaxFailures; i++ {
		l.RecordFailure("10.200.200.5", "alice@ow.test")
		clock.Advance(loginWindow / (loginMaxFailures - 1))
	}
	if _, blocked := l.Check("10.200.200.5", "alice@ow.test"); blocked {
		t.Fatal("slow failures blocked the key")
	}
}

func TestLoginLimiterIndependentKeys(t *testing.T) {
	clock := newFakeClock()
	l := newLoginLimiter(clock.Now)

	// Many emails from one IP: the IP key blocks every email.
	for i := 0; i < loginMaxFailures; i++ {
		l.RecordFailure("10.200.200.5", fmt.Sprintf("user%d@ow.test", i))
	}
	if _, blocked := l.Check("10.200.200.5", "fresh@ow.test"); !blocked {
		t.Fatal("IP key did not block a new email")
	}
	if _, blocked := l.Check("10.200.200.6", "fresh@ow.test"); blocked {
		t.Fatal("another IP was blocked by the first IP's failures")
	}

	// One email from many IPs: the email key blocks every IP.
	for i := 0; i < loginMaxFailures; i++ {
		l.RecordFailure(fmt.Sprintf("10.200.200.%d", 7+i), "target@ow.test")
	}
	if _, blocked := l.Check("10.200.200.14", "target@ow.test"); !blocked {
		t.Fatal("email key did not block a new IP")
	}
	if _, blocked := l.Check("10.200.200.14", "other@ow.test"); blocked {
		t.Fatal("another email was blocked by the first email's failures")
	}
}

func TestLoginLimiterEmailIsCaseInsensitive(t *testing.T) {
	clock := newFakeClock()
	l := newLoginLimiter(clock.Now)
	for i := 0; i < loginMaxFailures; i++ {
		l.RecordFailure(fmt.Sprintf("10.200.200.%d", 2+i), []string{"Alice@OW.test", " alice@ow.test ", "ALICE@OW.TEST"}[i%3])
	}
	if _, blocked := l.Check("10.200.200.15", "alice@ow.test"); !blocked {
		t.Fatal("email variants were not counted as one key")
	}
}

func TestLoginLimiterSuccessClearsEmailKeyOnly(t *testing.T) {
	clock := newFakeClock()
	l := newLoginLimiter(clock.Now)

	failN(l, loginMaxFailures-1, "10.200.200.5", "alice@ow.test")
	l.RecordSuccess("ALICE@ow.test")
	if _, ok := l.entries["email:alice@ow.test"]; ok {
		t.Fatal("success did not clear the email key")
	}
	if entry := l.entries["ip:10.200.200.5"]; entry.failures != loginMaxFailures-1 {
		t.Fatalf("success changed the IP key: %+v", entry)
	}

	// The email key starts again, the IP key keeps counting and blocks.
	l.RecordFailure("10.200.200.5", "alice@ow.test")
	if _, blocked := l.Check("10.200.200.6", "alice@ow.test"); blocked {
		t.Fatal("email key was not reset by success")
	}
	if _, blocked := l.Check("10.200.200.5", "bob@ow.test"); !blocked {
		t.Fatal("IP key should block after its fifth failure")
	}
}

func TestLoginLimiterEmptyEmailUsesIPOnly(t *testing.T) {
	clock := newFakeClock()
	l := newLoginLimiter(clock.Now)
	failN(l, loginMaxFailures, "10.200.200.5", "  ")
	if len(l.entries) != 1 {
		t.Fatalf("entries = %d, want only the IP key", len(l.entries))
	}
	if _, blocked := l.Check("10.200.200.5", ""); !blocked {
		t.Fatal("IP key did not block")
	}
}

func TestLoginLimiterPeriodicSweep(t *testing.T) {
	clock := newFakeClock()
	l := newLoginLimiter(clock.Now)
	for i := 0; i < 50; i++ {
		l.RecordFailure(fmt.Sprintf("192.0.2.%d", i), "")
	}
	if len(l.entries) != 50 {
		t.Fatalf("entries = %d, want 50", len(l.entries))
	}
	clock.Advance(loginWindow)
	if _, blocked := l.Check("198.51.100.1", ""); blocked {
		t.Fatal("unexpected block")
	}
	if len(l.entries) != 0 {
		t.Fatalf("entries after sweep = %d, want 0", len(l.entries))
	}
}

func TestLoginLimiterKeyBound(t *testing.T) {
	clock := newFakeClock()
	l := newLoginLimiter(clock.Now)

	l.RecordFailure("oldest", "")
	clock.Advance(time.Second)
	for i := 1; i < loginMaxKeys; i++ {
		l.RecordFailure(fmt.Sprintf("ip-%d", i), "")
	}
	if len(l.entries) != loginMaxKeys {
		t.Fatalf("entries = %d, want %d", len(l.entries), loginMaxKeys)
	}

	// At capacity with nothing expired: the entry whose window ends first goes.
	l.RecordFailure("newcomer", "")
	if len(l.entries) != loginMaxKeys {
		t.Fatalf("entries after overflow = %d, want %d", len(l.entries), loginMaxKeys)
	}
	if _, ok := l.entries["ip:oldest"]; ok {
		t.Fatal("oldest entry was not evicted")
	}
	if _, ok := l.entries["ip:newcomer"]; !ok {
		t.Fatal("new entry was not stored")
	}

	// Existing keys never trigger eviction.
	l.RecordFailure("ip-1", "")
	if len(l.entries) != loginMaxKeys {
		t.Fatalf("entries after existing-key failure = %d", len(l.entries))
	}

	// Expired entries are evicted before any live one.
	clock.Advance(loginWindow)
	l.RecordFailure("after-expiry", "")
	if len(l.entries) > 3 {
		t.Fatalf("entries after expiry = %d, want only the live keys", len(l.entries))
	}
	if _, ok := l.entries["ip:after-expiry"]; !ok {
		t.Fatal("new entry missing after expiry eviction")
	}
}

func TestLoginLimiterConcurrentUse(t *testing.T) {
	l := NewLoginLimiter()
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				ip := fmt.Sprintf("10.0.%d.%d", g, i)
				l.RecordFailure(ip, "shared@ow.test")
				l.Check(ip, "shared@ow.test")
				l.RecordSuccess("shared@ow.test")
			}
		}(g)
	}
	wg.Wait()
}

func TestRetryAfterSeconds(t *testing.T) {
	for _, tc := range []struct {
		in   time.Duration
		want int
	}{
		{0, 1},
		{-time.Second, 1},
		{time.Millisecond, 1},
		{time.Second, 1},
		{1500 * time.Millisecond, 2},
		{loginWindow, 900},
	} {
		if got := RetryAfterSeconds(tc.in); got != tc.want {
			t.Fatalf("RetryAfterSeconds(%s) = %d, want %d", tc.in, got, tc.want)
		}
	}
}
