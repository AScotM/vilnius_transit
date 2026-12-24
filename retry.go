// SPDX-License-Identifier: GPL-3.0-or-later
package main

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type feedHTTPError struct {
	StatusCode int
	RetryAfter time.Duration
}

func (e *feedHTTPError) Error() string {
	return fmt.Sprintf("feed returned HTTP %d", e.StatusCode)
}

// parseRetryAfter accepts delta-seconds and HTTP-date. A delay longer than
// 24 hours is bounded to one day to avoid overflowing time.Duration.
func parseRetryAfter(raw string, now time.Time) time.Duration {
	const ceiling = 24 * time.Hour
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	if seconds, err := strconv.ParseUint(raw, 10, 64); err == nil {
		if seconds > uint64(ceiling/time.Second) {
			return ceiling
		}
		return time.Duration(seconds) * time.Second
	}
	when, err := http.ParseTime(raw)
	if err != nil || !when.After(now) {
		return 0
	}
	delay := when.Sub(now)
	if delay > ceiling {
		return ceiling
	}
	return delay
}

// Client errors generally require operator intervention. Request timeout and
// rate limiting are retryable, along with server and transport failures.
func permanentHTTPError(err error) bool {
	var response *feedHTTPError
	return errors.As(err, &response) &&
		response.StatusCode >= 400 && response.StatusCode < 500 &&
		response.StatusCode != http.StatusRequestTimeout &&
		response.StatusCode != http.StatusTooManyRequests
}

func retryDelay(base time.Duration, failures int, err error) time.Duration {
	ceiling := 5 * time.Minute
	if base > ceiling {
		ceiling = base
	}
	delay := base
	// Saturation prevents duration overflow, even after very many failures.
	for attempt := 1; attempt < failures && delay < ceiling; attempt++ {
		if delay > ceiling/2 {
			delay = ceiling
		} else {
			delay *= 2
		}
	}
	var response *feedHTTPError
	if errors.As(err, &response) && response.RetryAfter > delay {
		delay = response.RetryAfter
	}
	return delay
}
