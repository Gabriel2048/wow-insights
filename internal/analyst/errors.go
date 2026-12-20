package analyst

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/anthropics/anthropic-sdk-go/v2"
)

// The ways a look can end without an answer. Flat, like the client's and the
// coach's: errors.Is walks a wrap chain and not a type tree. Each is one
// sentence on the page (#123), saying what happened and what to do.
//
// A failure of Warcraft Logs is not among them: it comes back as the client's
// own error, wrapped, and internal/web already has a row for each of those.
var (
	// ErrNoKey is a coach with no ANTHROPIC_API_KEY. Nothing is read or sent.
	ErrNoKey = errors.New("analyst: no key for Claude is set")
	// ErrBadKey is a key the API refuses: wrong, revoked, or without access.
	// It will not fix itself.
	ErrBadKey = errors.New("analyst: Claude refused this server's key")
	// ErrNoCredit is an account with no money left on it. It is not a bad key
	// and not an outage: the remedy is different from both.
	ErrNoCredit = errors.New("analyst: the account behind this server's key has no credit")
	// ErrBusy is Claude overloaded, rate limited, or not reached after a few
	// tries. Worth trying again later.
	ErrBusy = errors.New("analyst: Claude is too busy or could not be reached")
	// ErrDeclined is Claude refusing to go on. Nothing a look sends is worth
	// refusing, so it means something went wrong with what was sent.
	ErrDeclined = errors.New("analyst: Claude declined to answer")
	// ErrGaveUp is a look that ended without an answer: it ran out of
	// requests or time, stopped without handing one in again and again, or
	// the conversation could not go on.
	ErrGaveUp = errors.New("analyst: the coach gave up without an answer")
	// ErrWouldLeak is something about to be sent that holds a raider's name.
	// Nothing is sent. It is a defect in this package, and loud on purpose.
	ErrWouldLeak = errors.New("analyst: refusing to send something that names a raider")
)

// wireError maps what the SDK returned onto the sentinel a caller acts on, as
// internal/coach does: an Anthropic failure must never read as Warcraft Logs
// failing, which is where classify's bottom row points.
func wireError(err error) error {
	if errors.Is(err, context.Canceled) {
		return err
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("%w: it ran out of time: %w", ErrGaveUp, err)
	}
	var api *anthropic.Error
	if errors.As(err, &api) {
		switch {
		case api.StatusCode == http.StatusBadRequest && strings.Contains(api.RawJSON(), "credit balance"):
			// An empty account answers 400, the shape of a malformed request,
			// so the body is what tells them apart. When the API's sentence
			// changes this falls through to ErrGaveUp: wrong, but safe.
			return fmt.Errorf("%w: %w", ErrNoCredit, err)
		case api.StatusCode == http.StatusUnauthorized, api.StatusCode == http.StatusForbidden:
			return fmt.Errorf("%w: %w", ErrBadKey, err)
		case api.StatusCode == http.StatusTooManyRequests, api.StatusCode >= 500:
			return fmt.Errorf("%w: %w", ErrBusy, err)
		case api.StatusCode >= 400:
			// A request the API will not take is one this conversation
			// cannot go on from.
			return fmt.Errorf("%w: the API would not take the request: %w", ErrGaveUp, err)
		}
	}
	return fmt.Errorf("%w: %w", ErrBusy, err)
}

// retryable is a failure worth sending the same request again for: the
// connection broke, or the API is busy for a moment.
func retryable(err error) bool {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var api *anthropic.Error
	if errors.As(err, &api) {
		return api.StatusCode == http.StatusTooManyRequests || api.StatusCode >= 500
	}
	return true
}
