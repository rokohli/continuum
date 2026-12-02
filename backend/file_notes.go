package main

import (
	"io/fs"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"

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
