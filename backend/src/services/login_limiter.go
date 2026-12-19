package services

import (
	"math"
	"strings"
	"sync"
	"time"
)

const (
	// loginMaxFailures failed logins per key inside loginWindow block further
	// attempts on that key until the window ends.
	loginMaxFailures = 5
	// loginWindow is the fixed window that starts at a key's first failure.
	loginWindow = 15 * time.Minute
	// loginMaxKeys bounds the number of tracked keys (IP and email together).
	loginMaxKeys = 10000
	// loginSweepInterval is how often expired entries are evicted.
	loginSweepInterval = time.Minute
)

type loginEntry struct {
	failures  int
	windowEnd time.Time
}

// LoginLimiter throttles failed logins in memory on two independent keys: the
// client IP and the lowercased email. Either key reaching loginMaxFailures
// inside its window blocks the attempt.
type LoginLimiter struct {
	mu        sync.Mutex
	now       func() time.Time
	entries   map[string]loginEntry
	lastSweep time.Time
}

// NewLoginLimiter returns a limiter that uses the wall clock.
func NewLoginLimiter() *LoginLimiter {
	return newLoginLimiter(time.Now)
}

func newLoginLimiter(now func() time.Time) *LoginLimiter {
	return &LoginLimiter{
		now:       now,
		entries:   make(map[string]loginEntry),
		lastSweep: now(),
	}
}

func loginIPKey(ip string) string {
	return "ip:" + ip
}

func loginEmailKey(email string) (string, bool) {
	normalized := strings.ToLower(strings.TrimSpace(email))
	if normalized == "" {
		return "", false
	}
	return "email:" + normalized, true
}

func loginKeys(ip, email string) []string {
	keys := []string{loginIPKey(ip)}
	if key, ok := loginEmailKey(email); ok {
		keys = append(keys, key)
	}
	return keys
}

// Check reports whether an attempt from ip for email is blocked and, if so,
// how long until the longest blocking window ends.
func (l *LoginLimiter) Check(ip, email string) (time.Duration, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	l.maybeSweepLocked(now)

	var retry time.Duration
	blocked := false
	for _, key := range loginKeys(ip, email) {
		entry, ok := l.entries[key]
		if !ok || !now.Before(entry.windowEnd) || entry.failures < loginMaxFailures {
			continue
		}
		blocked = true
		if remaining := entry.windowEnd.Sub(now); remaining > retry {
			retry = remaining
		}
	}
	return retry, blocked
}

// RecordFailure counts one failed login against the IP key and the email key.
func (l *LoginLimiter) RecordFailure(ip, email string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	l.maybeSweepLocked(now)

	for _, key := range loginKeys(ip, email) {
		entry, ok := l.entries[key]
		if !ok {
			l.makeRoomLocked(now)
		}
		if !ok || !now.Before(entry.windowEnd) {
			entry = loginEntry{windowEnd: now.Add(loginWindow)}
		}
		entry.failures++
		l.entries[key] = entry
	}
}

// RecordSuccess clears the email key. The IP key is kept so one address
// cannot alternate a known account with guesses against others.
func (l *LoginLimiter) RecordSuccess(email string) {
	key, ok := loginEmailKey(email)
	if !ok {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.entries, key)
}

func (l *LoginLimiter) maybeSweepLocked(now time.Time) {
	if now.Sub(l.lastSweep) < loginSweepInterval {
		return
	}
	l.sweepLocked(now)
}

func (l *LoginLimiter) sweepLocked(now time.Time) {
	for key, entry := range l.entries {
		if !now.Before(entry.windowEnd) {
			delete(l.entries, key)
		}
	}
	l.lastSweep = now
}

// makeRoomLocked keeps the map under loginMaxKeys before a new key is added:
// expired entries go first, then the entry whose window ends soonest.
func (l *LoginLimiter) makeRoomLocked(now time.Time) {
	if len(l.entries) < loginMaxKeys {
		return
	}
	l.sweepLocked(now)
	for len(l.entries) >= loginMaxKeys {
		oldestKey := ""
		var oldestEnd time.Time
		for key, entry := range l.entries {
			if oldestKey == "" || entry.windowEnd.Before(oldestEnd) {
				oldestKey = key
				oldestEnd = entry.windowEnd
			}
		}
		delete(l.entries, oldestKey)
	}
}

// RetryAfterSeconds converts a block duration to a Retry-After value: whole
// seconds, rounded up, at least 1.
func RetryAfterSeconds(d time.Duration) int {
	seconds := int(math.Ceil(d.Seconds()))
	if seconds < 1 {
		return 1
	}
	return seconds
}
