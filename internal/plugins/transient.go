package plugins

import (
	"context"
	"fmt"
	"regexp"
	"time"
)

// A request to the Kubernetes API that never got an answer: a slow or restarting control
// plane, not a wrong manifest. Helm's own --wait timeout does not match, so a release that
// never becomes ready is not installed again.
var transientAPIError = regexp.MustCompile(`(Get|Post|Put|Patch|Delete) "https?://[^"]+": (context deadline exceeded|dial tcp|net/http: TLS handshake timeout|(unexpected )?EOF|read: connection reset)|etcdserver: request timed out|http2: client connection lost`)

var transientRetryDelay = 30 * time.Second

// RetryTransientAPI runs an idempotent cluster change, such as an atomic Helm install that
// removes a failed release, up to three times while it fails on transient API errors.
func RetryTransientAPI(ctx context.Context, log Logger, what string, run func() error) error {
	for attempt := 1; ; attempt++ {
		err := run()
		if err == nil || attempt == 3 || !transientAPIError.MatchString(err.Error()) {
			return err
		}
		if logErr := log("warning", fmt.Sprintf("%s failed because the Kubernetes API did not answer; trying again (attempt %d of 3)", what, attempt+1)); logErr != nil {
			return logErr
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(time.Duration(attempt) * transientRetryDelay):
		}
	}
}
