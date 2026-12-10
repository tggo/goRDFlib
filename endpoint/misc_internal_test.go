package endpoint

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"
)

func expiredContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := withTimeout(context.Background(), time.Nanosecond)
	t.Cleanup(cancel)
	<-ctx.Done()
	return ctx
}

func status(err error) int {
	var he *HTTPError
	if errors.As(err, &he) {
		return he.Status
	}
	return 0
}

// An expired deadline turned a success or a 404 into a 503.
func TestEvalErrorKeepsClientStatusesAfterTimeout(t *testing.T) {
	ctx := expiredContext(t)
	if err := evalError(ctx, nil); err != nil {
		t.Fatalf("evalError(expired, nil) = %v, want nil", err)
	}
	if got := status(evalError(ctx, httpErrf(http.StatusNotFound, "graph does not exist"))); got != http.StatusNotFound {
		t.Fatalf("evalError(expired, 404) status = %d, want 404", got)
	}
	// What the deadline did cause stays a 503.
	if got := status(evalError(ctx, ctx.Err())); got != http.StatusServiceUnavailable {
		t.Fatalf("evalError(expired, deadline error) status = %d, want 503", got)
	}
	if got := status(evalError(ctx, httpErrf(http.StatusInternalServerError, "store: %w", ctx.Err()))); got != http.StatusServiceUnavailable {
		t.Fatalf("evalError(expired, 500 from the deadline) status = %d, want 503", got)
	}
}
