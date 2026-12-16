package plugins

import (
	"context"
	"errors"
	"testing"
)

func TestRetryTransientAPI(t *testing.T) {
	transientRetryDelay = 0
	timeout := errors.New(`unable to build kubernetes object for post-install hook: unable to recognize "": Get "https://192.168.175.184:6443/api?timeout=32s": context deadline exceeded`)
	for _, tc := range []struct {
		name     string
		failures []error
		calls    int
		wantErr  bool
	}{
		{"recovers after an API timeout", []error{timeout}, 2, false},
		{"stops after three attempts", []error{timeout, timeout, timeout, timeout}, 3, true},
		{"does not repeat a wait timeout", []error{errors.New("release failed: context deadline exceeded")}, 1, true},
		{"does not repeat a chart error", []error{errors.New(`template: invalid value`)}, 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls, warnings := 0, 0
			err := RetryTransientAPI(context.Background(), func(level, _ string) error {
				if level == "warning" {
					warnings++
				}
				return nil
			}, "install", func() error {
				calls++
				if calls <= len(tc.failures) {
					return tc.failures[calls-1]
				}
				return nil
			})
			if calls != tc.calls || (err != nil) != tc.wantErr || warnings != calls-1 {
				t.Fatalf("calls=%d warnings=%d err=%v", calls, warnings, err)
			}
		})
	}
}
