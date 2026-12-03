package angelo

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// Angelo describes the sidebar of the web interface, so it has to follow the sidebar.
func TestThePromptNamesEveryPageOfTheSidebar(t *testing.T) {
	navigation, err := os.ReadFile("../../frontend/src/navigation.ts")
	if err != nil {
		t.Fatal(err)
	}
	labels := regexp.MustCompile(`\{view: '[a-z-]+', label: '([^']+)'`).FindAllStringSubmatch(string(navigation), -1)
	if len(labels) < 10 {
		t.Fatalf("the sidebar was not found: %d pages", len(labels))
	}
	for _, label := range labels {
		if !strings.Contains(Prompt, "\n- "+label[1]+" ") && !strings.Contains(Prompt, "\n- "+label[1]+":") {
			t.Errorf("the prompt does not describe the %q page", label[1])
		}
	}
}
