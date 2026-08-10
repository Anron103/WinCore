package telegram

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

type fakeHTTP struct {
	status int
	err    error
	gotURL string
}

func (f *fakeHTTP) Do(req *http.Request) (*http.Response, error) {
	f.gotURL = req.URL.String()
	if f.err != nil {
		return nil, f.err
	}
	rec := httptest.NewRecorder()
	rec.WriteHeader(f.status)
	return rec.Result(), nil
}

func getUpdatesRequest(t *testing.T, ctx context.Context) *http.Request {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		"https://api.telegram.org/bot123456789:AAFakeTokenValue/getUpdates", nil)
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	return req
}

// The poll watcher is where HealthCheck's "reachable" half comes from: each
// getUpdates round trip either proves Telegram is answering or proves it isn't.
func TestPollWatcherTracksGetUpdates(t *testing.T) {
	cases := []struct {
		name   string
		status int
		err    error
		before bool
		want   bool
	}{
		{"a normal poll", http.StatusOK, nil, false, true},
		{"telegram down", http.StatusBadGateway, nil, true, false},
		{"token revoked", http.StatusUnauthorized, nil, true, false},
		{"bot removed", http.StatusForbidden, nil, true, false},
		{"transport failure", 0, errors.New("dial tcp: no such host"), true, false},
		// Being rate-limited means Telegram is answering us, so polling is
		// still working.
		{"rate limited", http.StatusTooManyRequests, nil, true, true},
	}
	for _, tc := range cases {
		var reachable atomic.Bool
		reachable.Store(tc.before)
		w := &pollWatcher{inner: &fakeHTTP{status: tc.status, err: tc.err}, reachable: &reachable}

		resp, err := w.Do(getUpdatesRequest(t, context.Background()))
		if resp != nil {
			resp.Body.Close()
		}
		if (err != nil) != (tc.err != nil) {
			t.Errorf("%s: err = %v, want %v", tc.name, err, tc.err)
		}
		if got := reachable.Load(); got != tc.want {
			t.Errorf("%s: reachable = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// A request aborted because the module is stopping is not evidence about
// Telegram; Stop reports the state itself.
func TestPollWatcherIgnoresCancelledPolls(t *testing.T) {
	var reachable atomic.Bool
	reachable.Store(true)
	w := &pollWatcher{inner: &fakeHTTP{err: context.Canceled}, reachable: &reachable}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := w.Do(getUpdatesRequest(t, ctx)); err == nil {
		t.Fatal("Do = nil error for a cancelled request")
	}
	if !reachable.Load() {
		t.Error("reachable = false after a cancelled poll; cancellation is Stop, not a fault")
	}
}

// A failed send says nothing about whether updates are arriving, so only
// getUpdates moves the needle.
func TestPollWatcherIgnoresOtherMethods(t *testing.T) {
	var reachable atomic.Bool
	reachable.Store(true)
	w := &pollWatcher{inner: &fakeHTTP{status: http.StatusBadRequest}, reachable: &reachable}

	req, err := http.NewRequest(http.MethodPost,
		"https://api.telegram.org/bot123456789:AAFakeTokenValue/sendMessage", nil)
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	resp, err := w.Do(req)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	resp.Body.Close()
	if !reachable.Load() {
		t.Error("reachable = false after a failed sendMessage; only polling decides that")
	}
}

func TestIsGetUpdates(t *testing.T) {
	if isGetUpdates(nil) {
		t.Error("isGetUpdates(nil) = true")
	}
	if isGetUpdates(&http.Request{}) {
		t.Error("isGetUpdates on a request with no URL = true")
	}
	if !isGetUpdates(getUpdatesRequest(t, context.Background())) {
		t.Error("isGetUpdates on a getUpdates request = false")
	}
}
