package modelai

import (
	"fmt"
	"regexp"
	"strconv"
)

// The AI server setup reports how far it got as log lines such as
// "Progress 42%: Downloading the model: 1050 of 2497 MB". The plugin writes them; KubePhos
// reads the latest one to draw the progress bar. People reading the logs see them too.

// ProgressPrefix starts every progress line.
const ProgressPrefix = "Progress "

var progressPattern = regexp.MustCompile(`^Progress (100|[1-9]?[0-9])%: ([[:print:]]{1,160})$`)

// ProgressMessage writes a progress line.
func ProgressMessage(percent int, detail string) string {
	return fmt.Sprintf("%s%d%%: %s", ProgressPrefix, min(max(percent, 0), 100), detail)
}

// ParseProgress reads a progress line; anything else is not one.
func ParseProgress(message string) (int, string, bool) {
	match := progressPattern.FindStringSubmatch(message)
	if match == nil {
		return 0, "", false
	}
	percent, _ := strconv.Atoi(match[1])
	return percent, match[2], true
}
