package mcp

import (
	"encoding/json"
	"slices"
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

func TestLongListsAreCutBetweenItems(t *testing.T) {
	item := "- " + strings.TrimSpace(strings.Repeat("word ", 180))
	if parts := paragraphsUpTo(strings.Join([]string{item, item, item}, "\n"), passageLength); len(parts) != 3 || parts[2] != item {
		t.Fatalf("parts: %q", parts)
	}
}

// People ask in Italian too, while the guide is in English.
func TestQuestionsAboutAnAutoscalerOfOnesOwnFindTheirSection(t *testing.T) {
	for question, section := range map[string]string{
		"Come aggiungo un autoscaler custom da GitHub?":        "Add one to the Catalog",
		"Cosa devo scrivere in kubephos-autoscaler.yaml?":      "The descriptor, kubephos-autoscaler.yaml",
		"Quali permessi può chiedere un autoscaler?":           "Permissions of the autoscaler",
		"Which permissions can my autoscaler ask for?":         "Permissions of the autoscaler",
		"Dove creo il token GitHub per un repository privato?": "Private repositories and their access token",
		"How do I create the token of a private repository?":   "Private repositories and their access token",
		"La build dell'autoscaler è fallita, perché?":          "When the build fails",
		"Why did the build of my autoscaler fail?":             "When the build fails",
		"Come è isolata la build?":                             "How the build is isolated",
		"Quali variabili riceve il mio autoscaler?":            "What it receives",
	} {
		found := searchGuide(guideFor(false), question)
		if !slices.ContainsFunc(found, func(item passage) bool { return strings.HasSuffix(item.Title, section) }) {
			t.Errorf("%s: %+v", question, found)
		}
	}
}

// A paragraph over the limit loses its end, so the guides keep them shorter.
func TestNoParagraphOfTheGuidesIsCut(t *testing.T) {
	for _, item := range guide {
		if strings.HasSuffix(item.Text, "…") {
			t.Errorf("%s: %s", item.Title, item.Text[len(item.Text)-80:])
		}
	}
}

// The simulator is explained in its own README, and only administrators have it.
func TestQuestionsAboutTheSimulatorFindItsGuide(t *testing.T) {
	const meaning = "take over half a second"
	for question, answer := range map[string]string{
		`Che vuol dire "slow requests" nel simulatore?`:         meaning,
		"What does slow requests mean in the simulator?":        meaning,
		"Cosa sono i crowded nodes nel simulatore?":             "waits for a CPU",
		"Come si calcola il cloud cost del simulatore?":         "one core worth 8 GiB",
		"Come faccio la calibrazione del simulatore?":           "**Calibrate**",
		"How long can a simulation last in the simulator?":      "30 days",
		"Che vuol dire slow requests nei risultati di una run?": "slower than the SLO",
	} {
		if text := WithGuide(question, true, false); !strings.Contains(strings.Join(strings.Fields(text), " "), answer) {
			t.Errorf("%s: %s", question, text)
		}
	}
	if text := WithGuide(`Che vuol dire "slow requests" nel simulatore?`, false, false); strings.Contains(text, "Reading a result") {
		t.Errorf("a user read the guide of the simulator: %s", text)
	}
	if text := WithGuide("Quante slow requests ci sono state?", true, true); strings.Contains(text, "Simulator") {
		t.Errorf("a question about a run brought the simulator along: %s", text)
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
