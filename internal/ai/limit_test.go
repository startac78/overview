package ai

import (
	"errors"
	"fmt"
	"testing"
)

func TestIsLimitError(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"429", &StatusError{Status: 429, Body: "slow down"}, true},
		{"402", &StatusError{Status: 402, Body: "pay"}, true},
		{"403 quota", &StatusError{Status: 403, Body: `{"error":"Daily Quota exceeded"}`}, true},
		{"400 neurons", &StatusError{Status: 400, Body: "account is out of neurons"}, true},
		{"wrapped", fmt.Errorf("x: %w", &StatusError{Status: 429}), true},
		{"401 bad key", &StatusError{Status: 401, Body: "invalid api key"}, false},
		{"400 other", &StatusError{Status: 400, Body: "messages must not be empty"}, false},
		{"500", &StatusError{Status: 500, Body: "boom"}, false},
		{"plain", errors.New("connection refused"), false},
		{"nil", nil, false},
	}
	for _, tc := range cases {
		if got := IsLimitError(tc.err); got != tc.want {
			t.Errorf("%s: IsLimitError = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestStatusErrorKeepsTheOldMessage(t *testing.T) {
	got := (&StatusError{Status: 429, Body: "too many"}).Error()
	if got != "ai provider returned 429: too many" {
		t.Fatalf("message changed: %q", got)
	}
}
