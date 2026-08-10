package discord

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/bwmarrin/discordgo"
)

// sender is the one piece of DiscordGo the outbound path needs. Narrowing it
// to an interface keeps the retry logic testable without a Discord session or
// any network at all — *discordgo.Session satisfies it as-is.
type sender interface {
	ChannelMessageSendComplex(channelID string, data *discordgo.MessageSend, options ...discordgo.RequestOption) (*discordgo.Message, error)
}

// Rate-limit retry bounds. Discord's own 429 response tells us how long to
// wait (Retry-After), so these only cap how many times we are willing to be
// told, and how long a single wait may be before we give up instead.
const (
	maxSendAttempts    = 4
	maxRetryAfterWait  = 30 * time.Second
	minRetryAfterFloor = 50 * time.Millisecond
)

// sendWithBackoff posts one message, honouring Discord's 429 Retry-After.
//
// DiscordGo can retry 429s itself (Session.ShouldRetryOnRateLimit), but it
// does so with a bare time.Sleep on the calling goroutine, which Stop cannot
// interrupt. This module turns that off and retries here instead, so a wait
// is bounded, counted, and cancelled by ctx — which is what makes Stop able
// to return promptly while a send is being rate-limited.
//
// Only 429s are retried. Any other error is returned to the caller on the
// first attempt: a bad channel id or a revoked token will not get better by
// being repeated.
func sendWithBackoff(ctx context.Context, s sender, req sendRequest) (*discordgo.Message, error) {
	var lastErr error
	for attempt := 1; attempt <= maxSendAttempts; attempt++ {
		msg, err := s.ChannelMessageSendComplex(req.ChannelID, req.messageSend())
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

// retryAfter reports whether err is a Discord 429 and, if so, how long
// Discord asked us to wait. DiscordGo surfaces this as *discordgo.RateLimitError
// (only when ShouldRetryOnRateLimit is false, which is why this module sets
// it false) carrying the parsed Retry-After.
//
// A zero or negative Retry-After is floored rather than treated as "retry
// immediately", which would just spend the next attempt on another 429.
func retryAfter(err error) (time.Duration, bool) {
	var rl *discordgo.RateLimitError
	if !errors.As(err, &rl) || rl.RateLimit == nil || rl.TooManyRequests == nil {
		return 0, false
	}
	wait := rl.RetryAfter
	if wait < minRetryAfterFloor {
		wait = minRetryAfterFloor
	}
	return wait, true
}
