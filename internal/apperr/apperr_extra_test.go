package apperr

import (
	"context"
	"errors"
	"testing"
)

func TestWrapAndUnwrap(t *testing.T) {
	t.Run("non-nil cause", func(t *testing.T) {
		cause := errors.New("underlying io failure")
		err := Wrap(KindNetwork, cause, "request %s failed", "GET")
		if err.Kind != KindNetwork {
			t.Errorf("Kind = %v, want KindNetwork", err.Kind)
		}
		if err.Error() != "request GET failed" {
			t.Errorf("Error() = %q, want %q", err.Error(), "request GET failed")
		}
		if err.Unwrap() != cause {
			t.Errorf("Unwrap() = %v, want %v", err.Unwrap(), cause)
		}
		if !errors.Is(err, cause) {
			t.Errorf("errors.Is(err, cause) = false, want true")
		}
		if got := ExitCode(err); got != ExitNetwork {
			t.Errorf("ExitCode(err) = %d, want %d", got, ExitNetwork)
		}
	})

	t.Run("wraps context.Canceled", func(t *testing.T) {
		err := Wrap(KindInternal, context.Canceled, "aborted")
		if err.Unwrap() != context.Canceled {
			t.Errorf("Unwrap() = %v, want context.Canceled", err.Unwrap())
		}
		if got := ExitCode(err); got != ExitInterrupted {
			t.Errorf("ExitCode(err) = %d, want %d", got, ExitInterrupted)
		}
	})

	t.Run("nil cause", func(t *testing.T) {
		err := Wrap(KindValidation, nil, "bad input: %d", 42)
		if err.Kind != KindValidation {
			t.Errorf("Kind = %v, want KindValidation", err.Kind)
		}
		if err.Error() != "bad input: 42" {
			t.Errorf("Error() = %q, want %q", err.Error(), "bad input: 42")
		}
		if err.Unwrap() != nil {
			t.Errorf("Unwrap() = %v, want nil", err.Unwrap())
		}
		if got := ExitCode(err); got != ExitUsage {
			t.Errorf("ExitCode(err) = %d, want %d", got, ExitUsage)
		}
	})
}
