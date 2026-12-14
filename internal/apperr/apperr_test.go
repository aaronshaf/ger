package apperr

import (
	"context"
	"errors"
	"testing"
)

func TestExitCodesAndWrapPreserve(t *testing.T) {
	if got := ExitCode(nil); got != ExitOK {
		t.Errorf("ExitCode(nil) = %d, want %d", got, ExitOK)
	}
	if got := ExitCode(context.Canceled); got != ExitInterrupted {
		t.Errorf("ExitCode(context.Canceled) = %d, want %d", got, ExitInterrupted)
	}
	if got := ExitCode(errors.New("plain")); got != ExitError {
		t.Errorf("ExitCode(plain) = %d, want %d", got, ExitError)
	}

	cases := []struct {
		kind Kind
		want int
	}{
		{KindConfig, ExitConfig},
		{KindAuth, ExitAuth},
		{KindNetwork, ExitNetwork},
		{KindNotFound, ExitNotFound},
		{KindUsage, ExitUsage},
		{KindValidation, ExitUsage},
		{KindGit, ExitError},
		{KindInternal, ExitInternal},
	}
	for _, tc := range cases {
		e := New(tc.kind, "boom")
		if got := ExitCode(e); got != tc.want {
			t.Errorf("ExitCode(Kind %d) = %d, want %d", tc.kind, got, tc.want)
		}
	}

	inner := &Error{Kind: KindAuth, Message: "denied", StatusCode: 403, URL: "https://g.test/a/x"}
	wrapped := WrapPreserve(KindNetwork, inner, "outer: %v", inner)
	if wrapped.Kind != KindAuth || wrapped.StatusCode != 403 || wrapped.URL != inner.URL {
		t.Errorf("WrapPreserve did not preserve inner fields: %+v", wrapped)
	}
	if ExitCode(wrapped) != ExitAuth {
		t.Errorf("ExitCode(wrapped) = %d, want %d", ExitCode(wrapped), ExitAuth)
	}

	plainWrapped := WrapPreserve(KindNetwork, errors.New("io"), "outer")
	if plainWrapped.Kind != KindNetwork {
		t.Errorf("WrapPreserve default kind = %d, want KindNetwork", plainWrapped.Kind)
	}

	override := ExitWith(2, "timeout", true)
	if ExitCode(override) != 2 || !override.Silent {
		t.Errorf("ExitWith mismatch: %+v", override)
	}
}
