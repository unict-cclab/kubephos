package pluginio

import (
	"strings"
	"testing"
)

func TestReadRequestRejectsRatherThanCuts(t *testing.T) {
	const limit = 2 << 20
	exact := strings.Repeat("x", limit)
	payload, err := ReadRequest(strings.NewReader(exact), limit)
	if err != nil || len(payload) != limit {
		t.Fatalf("a request at the limit must be read whole: %d bytes, %v", len(payload), err)
	}
	if _, err := ReadRequest(strings.NewReader(exact+"x"), limit); err == nil || err.Error() != "plugin request exceeds 2 MiB" {
		t.Fatalf("a request beyond the limit must be an explicit error, got %v", err)
	}
}
