package cache

import (
	"context"
	"time"
)

// RateLimitStore performs an atomic rate-limit decision in a durable cache.
// The identity argument must be a pseudonymous digest, never a raw IP.
type RateLimitStore interface {
	AllowRateLimit(ctx context.Context, classKey, globalKey string, now time.Time, classWindow, globalWindow time.Duration, classLimit, globalLimit int) (allowed bool, classCount, globalCount int, classReset, globalReset time.Time, err error)
}

// RateLimitStatusStore reads a bucket without consuming an attempt.
type RateLimitStatusStore interface {
	CheckRateLimit(ctx context.Context, classKey, globalKey string, now time.Time, window time.Duration, limit int) (count int, reset time.Time, err error)
}

// ReportRateLimitStore atomically consumes both report windows, including
// rejected attempts, so minute and burst limits cannot drift apart.
type ReportRateLimitStore interface {
	AllowReportRateLimit(ctx context.Context, minuteKey, burstKey, globalKey string, now time.Time, minuteWindow, burstWindow, globalWindow time.Duration, minuteLimit, burstLimit, globalLimit int) (allowed bool, minuteCount, burstCount, globalCount int, minuteReset, burstReset, globalReset time.Time, err error)
}
