// Package pluginio holds what a plugin binary and the engine agree on about the
// request a plugin reads on standard input and the result it writes back.
package pluginio

import (
	"fmt"
	"io"
)

// MaxOutputBytes bounds a plugin's result. Metrics datasets are the largest, at
// about 57 KiB per collected instant of an application with a dozen services: 160 MiB
// holds an 8 hour run sampled every 15 seconds, with room to spare.
const MaxOutputBytes = 160 << 20

// ReadRequest reads a plugin request of at most limit bytes. A larger request is
// an error: cutting it would surface later as broken JSON with no hint of why.
func ReadRequest(reader io.Reader, limit int64) ([]byte, error) {
	payload, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(payload)) > limit {
		return nil, fmt.Errorf("plugin request exceeds %d MiB", limit>>20)
	}
	return payload, nil
}
