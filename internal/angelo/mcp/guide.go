package mcp

import (
	"cmp"
	"io/fs"
	"math"
	"slices"
	"strings"
	"unicode"

	"kubephos.dev/kubephos/docs"
	"kubephos.dev/kubephos/simulator"
)

// A guide passage is one section of a guide, or a part of a long one, with the headings
// that lead to it.
type passage struct {
	Title string `json:"title"`
	Text  string `json:"text"`
	// administrators marks a passage of a guide only administrators may read.
	administrators bool
}

const (
	passageLength = 1500
	guideResults  = 3
)

// administratorGuides are about installing and running KubePhos itself, which only
// administrators do; the other guides are for everyone.
var administratorGuides = map[string]bool{"installation.md": true, "architecture.md": true}

// guide is every passage of the embedded guides, read once. Only administrators have the
// simulator.
var guide = append(readGuides(docs.Guides), passagesOf(simulator.Guide(), true)...)

func readGuides(files fs.FS) []passage {
	names, _ := fs.Glob(files, "*.md")
	passages := []passage{}
	for _, name := range names {
		content, err := fs.ReadFile(files, name)
		if err != nil {
			continue
		}
		passages = append(passages, passagesOf(string(content), administratorGuides[name])...)
	}
	return passages
}

func passagesOf(content string, administrators bool) []passage {
	passages := splitGuide(content)
	for index := range passages {
		passages[index].administrators = administrators
	}
	return passages
}

// guideFor is the part of the guide a person may read.
func guideFor(administrator bool) []passage {
	if administrator {
		return guide
	}
	return slices.DeleteFunc(slices.Clone(guide), func(item passage) bool { return item.administrators })
}

// splitGuide cuts a Markdown guide at its headings, and long sections between paragraphs.
func splitGuide(content string) []passage {
	passages := []passage{}
	headings := []string{}
	var text strings.Builder
	flush := func() {
		title := strings.Join(headings, " › ")
		for _, part := range paragraphsUpTo(strings.TrimSpace(text.String()), passageLength) {
			passages = append(passages, passage{Title: title, Text: part})
		}
		text.Reset()
	}
	code := false
	for _, line := range strings.Split(content, "\n") {
		// A # inside a code block is a shell comment, not a heading.
		if strings.HasPrefix(line, "```") {
			code = !code
		}
		level := len(line) - len(strings.TrimLeft(line, "#"))
		if code || level == 0 || level > 6 || !strings.HasPrefix(line[level:], " ") {
			text.WriteString(line + "\n")
			continue
		}
		flush()
		headings = append(headings[:min(level-1, len(headings))], strings.TrimSpace(line[level:]))
	}
	flush()
	return passages
}

// paragraphsUpTo groups paragraphs into parts of at most limit bytes. A longer list is taken
// item by item; any other longer paragraph is a part of its own, cut at the limit.
func paragraphsUpTo(text string, limit int) []string {
	parts := []string{}
	var part strings.Builder
	paragraphs := []string{}
	for _, paragraph := range strings.Split(text, "\n\n") {
		if len(paragraph) > limit {
			paragraph = strings.ReplaceAll(paragraph, "\n- ", "\n\n- ")
		}
		paragraphs = append(paragraphs, strings.Split(paragraph, "\n\n")...)
	}
	for _, paragraph := range paragraphs {
		if paragraph = strings.TrimSpace(paragraph); paragraph == "" {
			continue
		}
		if part.Len() > 0 && part.Len()+len(paragraph)+2 > limit {
			parts = append(parts, part.String())
			part.Reset()
		}
		if part.Len() > 0 {
			part.WriteString("\n\n")
		}
		part.WriteString(paragraph)
	}
	if part.Len() > 0 {
		parts = append(parts, part.String())
	}
	for index, value := range parts {
		parts[index] = truncate(value, limit)
	}
	return parts
}

// searchGuide returns the passages that best match the words of the query, best first. A word
// in a heading counts more than one in the text, and a word few passages have more than one
// found everywhere: "simulator" is in the whole guide of the simulator, "crowded" is not.
// A word repeated in the text adds less and less, up to twice as much as a single one.
func searchGuide(passages []passage, query string) []passage {
	type scored struct {
		passage
		title, text []string
		score       float64
	}
	items := make([]scored, len(passages))
	for index, item := range passages {
		items[index] = scored{passage: item, title: stems(item.Title), text: stems(item.Text)}
	}
	terms := stems(query)
	slices.Sort(terms)
	for _, term := range slices.Compact(terms) {
		has := func(item scored) bool { return slices.Contains(item.title, term) || slices.Contains(item.text, term) }
		holders := 0
		for _, item := range items {
			if has(item) {
				holders++
			}
		}
		for index, item := range items {
			if has(item) {
				rarity := math.Log(1 + float64(len(items))/float64(holders))
				repeated := float64(count(item.text, term))
				items[index].score += rarity * (3*float64(count(item.title, term)) + 2*repeated/(repeated+1))
			}
		}
	}
	found := slices.DeleteFunc(items, func(item scored) bool { return item.score == 0 })
	slices.SortStableFunc(found, func(a, b scored) int { return cmp.Compare(b.score, a.score) })
	result := []passage{}
	for _, item := range found[:min(len(found), guideResults)] {
		result = append(result, item.passage)
	}
	return result
}

// WithGuide puts the guide passages that best match a question before it, for the model to
// read before it answers, or leaves it as it is when none match. A small model given them up front answers
// with the right steps more reliably than one that has to think of searching the guide.
// Only administrators get passages of the guides for administrators. They are a part of the
// question, not of the instructions, because they change with it: a model server reads again
// all that follows the first change, and so the conversation before the question is not.
//
// With results open most questions are about them, and a passage that has only a word in
// common would take time to read for nothing: it must be about something the question names.
func WithGuide(question string, administrator, resultsOpen bool) string {
	found := searchGuide(guideFor(administrator), question)
	if resultsOpen {
		terms := stems(question)
		found = slices.DeleteFunc(found, func(item passage) bool {
			title := stems(item.Title)
			return !slices.ContainsFunc(terms, func(term string) bool { return slices.Contains(title, term) })
		})
	}
	if len(found) == 0 {
		return question
	}
	var text strings.Builder
	text.WriteString("KubePhos adds these passages of its guide, which may answer the question below:")
	for _, item := range found {
		text.WriteString("\n\n## " + item.Title + "\n\n" + item.Text)
	}
	text.WriteString("\n\n---\n\nThe question of the person, to answer in its own language:\n\n" + question)
	return text.String()
}

// stems are the meaningful words of a text, lowercased and cut to their first letters, so
// "clusters" finds "cluster" and "scheduling" finds "scheduler".
func stems(text string) []string {
	words := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	result := []string{}
	for _, word := range words {
		if len(word) < 3 || stopWords[word] {
			continue
		}
		if len(word) > 6 {
			word = word[:6]
		}
		if english, ok := italianStems[word]; ok {
			word = english
		}
		result = append(result, word)
	}
	return result
}

func count(words []string, term string) int {
	total := 0
	for _, word := range words {
		if word == term {
			total++
		}
	}
	return total
}

// italianStems are the first letters of the Italian words people ask with whose English,
// in the guides, starts otherwise.
var italianStems = map[string]string{
	"aggior": "update", "avviso": "alert", "carico": "load", "condiv": "sharin", "costru": "build", "esperi": "experi",
	"fallis": "fails", "fallit": "fails", "nodi": "nodes", "permes": "permis",
	"richie": "reques",
}

var stopWords = map[string]bool{"the": true, "and": true, "for": true, "are": true, "with": true, "how": true, "what": true, "can": true, "does": true, "this": true, "that": true, "from": true, "into": true, "when": true, "which": true, "your": true, "you": true, "use": true, "kubephos": true, "run": true,
	"che": true, "chi": true, "come": true, "con": true, "cos": true, "cosa": true, "dove": true, "gli": true, "per": true, "qual": true, "quale": true, "quali": true, "quando": true, "quanta": true, "quante": true, "quanti": true, "quanto": true, "sono": true, "stata": true, "stati": true, "stato": true, "tra": true, "una": true, "uno": true}
