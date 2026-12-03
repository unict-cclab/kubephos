package pluginssh

import (
	"reflect"
	"strings"
	"testing"
)

func TestLinesAreHandedOnAsSoonAsTheyAreComplete(t *testing.T) {
	lines := []string{}
	writer := &lineWriter{line: func(line string) { lines = append(lines, line) }}
	for _, piece := range []string{"Progress 1", "0%: start\r\nnext", " line\n", strings.Repeat("x", maxPartialLine+1), "\nlast\n"} {
		_, _ = writer.Write([]byte(piece))
	}
	// The over-long line is dropped from the callback; what follows it is still read.
	if !reflect.DeepEqual(lines, []string{"Progress 10%: start", "next line", "last"}) {
		t.Fatalf("lines: %q", lines)
	}
	if !strings.HasPrefix(string(writer.bytes()), "Progress 10%: start\r\nnext line\n") || !strings.HasSuffix(string(writer.bytes()), "\nlast\n") {
		t.Fatal("the whole output was not kept")
	}
}
