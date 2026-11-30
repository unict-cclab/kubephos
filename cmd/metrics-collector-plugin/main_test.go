package main

import (
	"testing"

	"kubephos.dev/kubephos/internal/pluginio"
)

// Verify receives the collected dataset back: its request must fit the largest output.
func TestVerifyRequestFitsTheLargestDataset(t *testing.T) {
	if requestLimit <= pluginio.MaxOutputBytes {
		t.Fatalf("request limit %d MiB does not fit a %d MiB dataset", requestLimit>>20, pluginio.MaxOutputBytes>>20)
	}
}
