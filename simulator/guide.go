package simulator

import (
	_ "embed"
	"strings"
)

//go:embed README.md
var readme string

// Guide is the part of the README for the people who use the simulator, which the assistant
// of KubePhos answers from.
func Guide() string {
	guide, _, _ := strings.Cut(readme, "\n## The code\n")
	return guide
}
