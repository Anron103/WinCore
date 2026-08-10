package telegram

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
)

// sender is the one piece of the bot library the outbound path needs.
// Narrowing it to an interface keeps the retry logic testable without a bot
// instance or any network at all — *bot.Bot satisfies it as-is.
type sender interface {
	SendMessage(ctx context.Context, params *bot.SendMessageParams) (*models.Message, error)
}

// Rate-limit retry bounds. Telegram's own 429 response tells us how long to
// wait (retry_after), so these only cap how many times we are willing to be
// told, and how long a single wait may be before we give up instead.
const (
	maxSendAttempts    = 4
	maxRetryAfterWait  = 30 * time.Second
	minRetryAfterFloor = 50 * time.Millisecond
)

// sendWithBackoff sends one message, honouring Telegram's 429 retry_after.
//
// A wait here is bounded, counted, and cancelled by ctx — which is what makes
// Stop able to return promptly while a send is being rate-limited. The
// throttle in throttle.go is the first line of defence; this is what happens
// when Telegram says no anyway.
//
// Only 429s are retried. Any other error is returned to the caller on the
// first attempt: a bad chat id or a revoked token will not get better by being
// repeated.
func sendWithBackoff(ctx context.Context, s sender, req sendRequest) (*models.Message, error) {
	var lastErr error
	for attempt := 1; attempt <= maxSendAttempts; attempt++ {
		msg, err := s.SendMessage(ctx, req.sendParams())
		if err == nil {
			return msg, nil
		}
		wait, ok := retryAfter(err)
		if !ok {
			return nil, err
		}
		lastErr = err
		if wait > maxRetryAfterWait {
			return nil, fmt.Errorf("rate limited for %s, longer than the %s this module will wait: %w",
				wait, maxRetryAfterWait, err)
		}
		if attempt == maxSendAttempts {
			break
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(wait):
		}
	}
	return nil, fmt.Errorf("rate limited on all %d attempts: %w", maxSendAttempts, lastErr)
}

// retryAfter reports whether err is a Telegram 429 and, if so, how long
// Telegram asked us to wait. The bot library surfaces this as
// *bot.TooManyRequestsError carrying retry_after in whole seconds.
//
// A zero or negative retry_after is floored rather than treated as "retry
// immediately", which would just spend the next attempt on another 429.
func retryAfter(err error) (time.Duration, bool) {
	var tmr *bot.TooManyRequestsError
	if !errors.As(err, &tmr) {
		return 0, false
	}
	wait := time.Duration(tmr.RetryAfter) * time.Second
	if wait < minRetryAfterFloor {
		wait = minRetryAfterFloor
	}
	return wait, true
}
