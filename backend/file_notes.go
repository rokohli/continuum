package main

import (
	"io/fs"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"gopkg.in/yaml.v3"
)

type fileNote struct {
	Properties  map[string][]string `json:"properties,omitempty"`
	Links       []string            `json:"links,omitempty"`
	Attachments []string            `json:"attachments,omitempty"`
}

var wikilink = regexp.MustCompile(`(!)?\[\[([^\]\r\n]{1,240})\]\]`)
var noteComment = regexp.MustCompile(`(?s)<!--.*?-->|%%.*?%%`)
var noteCodeSpan = regexp.MustCompile("`+[^`]*`+")

type projectFactAt struct {
	start, end int
	fact       importFact
}

// Project notes opt in to a document structure. Parse the whole document before splitting it into cited sections.
func projectNoteFacts(body, project, mode string) []projectFactAt {
	var facts []projectFactAt
	add := func(start int, kind, prefix, evidence string) {
		const limit = 1000
		evidence = truncate(evidence, max(0, limit-len([]rune(prefix))))
		quote := truncate(prefix+evidence, limit)
		state := ""
		if kind == "decision" {
			state = "approved"
			if importDecisionState("summary", quote) == "replacement" {
				state = "replacement"
			}
		}
		facts = append(facts, projectFactAt{start, start + len(evidence), importFact{
			Type: kind, Quote: quote, Project: project, Topic: importFactTopic(kind, quote), State: state,
		}})
	}
	_, content := noteFrontmatter(body)
	offset := len(body) - len(content)
	// Mask comments without changing section offsets in the original file.
	content = noteComment.ReplaceAllStringFunc(content, func(comment string) string {
		masked := []byte(comment)
		for i, b := range masked {
			if b != '\n' && b != '\r' {
				masked[i] = ' '
			}
		}
		return string(masked)
	})
	fence := ""
	decisionSection := false
	blockedTitle := ""
	for _, raw := range strings.SplitAfter(content, "\n") {
		start := offset
		offset += len(raw)
		line := strings.TrimSpace(raw)
		if fence != "" {
			if strings.Trim(line, string(fence[0])) == "" && len(line) >= len(fence) {
				fence = ""
			}
			continue
		}
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			fence = line[:len(line)-len(strings.TrimLeft(line, string(line[0])))]
			continue
		}
		if strings.HasPrefix(line, "#") {
			heading := strings.ToLower(strings.TrimSpace(strings.TrimLeft(line, "#")))
			decisionSection = heading == "decisions" || heading == "execution decisions"
			blockedTitle = ""
			continue
		}
		switch mode {
		case "decisions":
			if decisionSection && strings.HasPrefix(raw, "- ") {
				add(start+len("- "), "decision", "", strings.TrimPrefix(line, "- "))
			}
		case "backlog":
			if strings.HasPrefix(raw, "- ") {
				const checkbox = "- [ ] "
				item, open := strings.CutPrefix(line, checkbox)
				title, status, _ := strings.Cut(item, " — ")
				title = strings.Trim(title, "* ")
				blockedTitle = ""
				if open && title != "" {
					add(start+len(checkbox)+strings.Index(item, title), "backlog_item", "", title)
					if strings.HasPrefix(status, "Blocked /") {
						blockedTitle = title
					}
				}
			}
			if blockedTitle != "" {
				const detailPrefix = "- **Dependencies/blockers:** "
				detail, found := strings.CutPrefix(line, detailPrefix)
				if found && detail != "" {
					indent := len(raw) - len(strings.TrimLeftFunc(raw, unicode.IsSpace))
					add(start+indent+len(detailPrefix), "project", "Blocker: "+blockedTitle+" — ", detail)
					blockedTitle = ""
				}
			}
		}
	}
	return facts
}

// Move a section boundary past any excerpt that would otherwise straddle it.
func splitProjectNoteSections(body string, facts []projectFactAt, size int) []string {
	chunks := splitSourceText(body, size)
	if len(facts) == 0 || len(chunks) == 1 {
		return chunks
	}
	sections := make([]string, 0, len(chunks))
	start, boundary := 0, 0
	for _, chunk := range chunks {
		boundary += len(chunk)
		for len(facts) > 0 && facts[0].end <= boundary {
			facts = facts[1:]
		}
		end := boundary
		if len(facts) > 0 && facts[0].start < end {
			end = facts[0].end
		}
		if end > start {
			sections = append(sections, body[start:end])
			start = end
		}
	}
	return sections
}

func readFileNote(body string) *fileNote {
	note := &fileNote{}
	note.Properties, body = noteFrontmatter(body)
	seen := map[string]bool{}
	add := func(line string) {
		for _, link := range wikilink.FindAllStringSubmatchIndex(line, -1) {
			if link[0] > 0 && line[link[0]-1] == '\\' {
				continue
			}
			target, _, _ := strings.Cut(line[link[4]:link[5]], "|")
			target, _, _ = strings.Cut(target, "#")
			target = strings.TrimSpace(target)
			if target == "." || !fs.ValidPath(target) || strings.ContainsAny(target, "\\:\x00") {
				continue
			}
			ext := strings.ToLower(path.Ext(target))
			if ext == "" {
				target += ".md"
			}
			if ext != "" && ext != ".md" && ext != ".markdown" {
				if link[2] >= 0 && len(note.Attachments) < 32 && !seen["!"+target] {
					seen["!"+target] = true
					note.Attachments = append(note.Attachments, target)
				}
				continue
			}
			if len(note.Links) < 64 && !seen[target] {
				seen[target] = true
				note.Links = append(note.Links, target)
			}
		}
	}
	for _, line := range importEvidenceLines(noteComment.ReplaceAllString(body, " ")) {
		add(noteCodeSpan.ReplaceAllString(line, " "))
	}
	for _, key := range slices.Sorted(maps.Keys(note.Properties)) {
		for _, value := range note.Properties[key] {
			add(value)
		}
	}
	if len(note.Properties) == 0 && len(note.Links) == 0 && len(note.Attachments) == 0 {
		return nil
	}
	return note
}

func noteFrontmatter(body string) (map[string][]string, string) {
	first, rest, _ := strings.Cut(strings.TrimPrefix(body, "\uFEFF"), "\n")
	if strings.TrimSuffix(first, "\r") != "---" {
		return nil, body
	}
	offset := 0
	for offset < min(8192, len(rest)) {
		line, next, found := strings.Cut(rest[offset:], "\n")
		if strings.TrimSuffix(line, "\r") != "---" {
			if !found {
				break
			}
			offset += len(line) + 1
			continue
		}
		var document yaml.Node
		if yaml.Unmarshal([]byte(rest[:offset]), &document) != nil || len(document.Content) != 1 || document.Content[0].Kind != yaml.MappingNode {
			return nil, body
		}
		content := document.Content[0].Content
		properties := map[string][]string{}
		for i := 0; i < len(content) && len(properties) < 32; i += 2 {
			key, value := content[i], content[i+1]
			if key.Kind != yaml.ScalarNode || key.Value == "" || len(key.Value) > 80 {
				continue
			}
			if _, found := properties[key.Value]; found {
				continue
			}
			fields := []*yaml.Node{value}
			if value.Kind == yaml.SequenceNode {
				fields = value.Content
			}
			for _, field := range fields[:min(16, len(fields))] {
				if field.Kind == yaml.ScalarNode && field.Tag != "!!null" && field.Value != "" && len(field.Value) <= 512 {
					properties[key.Value] = append(properties[key.Value], field.Value)
				}
			}
		}
		return properties, next
	}
	return nil, body
}
