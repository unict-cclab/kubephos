package mcp

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestGuidesAreCutAtTheirHeadingsButNotAtShellComments(t *testing.T) {
	passages := splitGuide("# Guide\n\nIntro.\n\n## Install\n\n```sh\n# not a heading\n./install.sh\n```\n\n### Proxmox\n\nToken.\n\n## Update\n\nRun update.sh.\n")
	titles := []string{}
	for _, item := range passages {
		titles = append(titles, item.Title)
	}
	if strings.Join(titles, " | ") != "Guide | Guide › Install | Guide › Install › Proxmox | Guide › Update" {
		t.Fatalf("titles: %q", titles)
	}
	if !strings.Contains(passages[1].Text, "# not a heading") {
		t.Fatalf("code block lost: %q", passages[1].Text)
	}
}

func TestLongSectionsAreCutBetweenParagraphs(t *testing.T) {
	paragraph := strings.Repeat("word ", 200)
	parts := paragraphsUpTo(paragraph+"\n\n"+paragraph+"\n\n"+strings.Repeat("x", 2000), passageLength)
	if len(parts) != 3 || len(parts[0]) != len(strings.TrimSpace(paragraph)) || len(parts[2]) > passageLength {
		t.Fatalf("parts: %d %d %d", len(parts), len(parts[0]), len(parts[2]))
	}
}

func TestTheEmbeddedGuideAnswersQuestionsAboutKubePhos(t *testing.T) {
	if len(guide) < 20 {
		t.Fatalf("the guides were not embedded: %d passages", len(guide))
	}
	found := searchGuide(guide, "rest between runs pilot")
	if len(found) == 0 || !strings.Contains(found[0].Text, "Pilot run") {
		t.Fatalf("search: %+v", found)
	}
	if found := searchGuide(guide, "zzz qqq"); len(found) != 0 {
		t.Fatalf("matched nonsense: %+v", found)
	}
}

// The question Angelo suggests comes with the steps in the interface, in English or Italian.
func TestAQuestionComesWithTheGuidePassagesThatAnswerIt(t *testing.T) {
	for _, question := range []string{"How do I compare two autoscalers?", "Come confronto due autoscaler?"} {
		if passages := WithGuide(question, false, false); !strings.HasSuffix(passages, "\n\n"+question) || !strings.Contains(passages, "Compare autoscalers") || !strings.Contains(passages, "Add autoscaler") {
			t.Fatalf("%s: %s", question, passages)
		}
	}
	if passages := WithGuide("zzz qqq", true, false); passages != "zzz qqq" {
		t.Fatalf("matched nonsense: %s", passages)
	}
}

// Installing and running KubePhos is for administrators: nobody else reads about it.
func TestOnlyAdministratorsReadTheGuidesForAdministrators(t *testing.T) {
	const question = "How do I install and update KubePhos with install.sh?"
	if passages := WithGuide(question, true, false); !strings.Contains(passages, "Installation and operations") {
		t.Fatalf("administrator: %s", passages)
	}
	if passages := WithGuide(question, false, false); strings.Contains(passages, "Installation and operations") || strings.Contains(passages, "credentials.json") {
		t.Fatalf("user: %s", passages)
	}
	user := call(t, &fakeData{}, "search_guide", `{"query":"install.sh credentials.json"}`)
	if encoded, _ := json.Marshal(user); strings.Contains(string(encoded), "credentials.json") {
		t.Fatalf("search by a user: %s", encoded)
	}
	admin := call(t, &fakeData{administrator: true}, "search_guide", `{"query":"install.sh credentials.json"}`)
	if encoded, _ := json.Marshal(admin); !strings.Contains(string(encoded), "credentials.json") {
		t.Fatalf("search by an administrator: %s", encoded)
	}
}

func TestQuestionsAboutOpenResultsDragNoGuideAlong(t *testing.T) {
	for _, question := range []string{"Summarise this run", "Quanti riavvii ci sono stati?", "Quanti pod al minimo e al massimo?", "Cosa è successo tra 1:00:00 e 1:10:00?", "Come ha scalato cartservice?"} {
		if text := WithGuide(question, true, true); text != question {
			t.Errorf("%s: %s", question, text)
		}
	}
	if text := WithGuide("Come creo una configurazione con un autoscaler?", false, true); !strings.Contains(text, "Add autoscaler") {
		t.Errorf("no steps: %s", text)
	}
}
