package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

const importUploadLimit = 256 << 20
const importExpandedLimit = 512 << 20

type importedConversation struct {
	ID, Title, Category, Current string
	Created, Updated             *time.Time
	Metadata                     map[string]json.RawMessage
	Messages                     []importedMessage
}

type importedMessage struct {
	ID, Node, Parent, Role, Text, ContentType string
	Created, Updated                          *time.Time
	Metadata                                  map[string]json.RawMessage
	References                                []json.RawMessage
	ExcludedBranch                            bool
}

type exportObject = map[string]json.RawMessage
type importAdapter func(exportObject) (importedConversation, error)

var importAdapters = map[string]importAdapter{"chatgpt": chatGPTConversation, "claude": claudeConversation}
var conversationFile = regexp.MustCompile(`^conversations(?:[-_][0-9]+)?\.json$`)
var claudeMemoryPath = regexp.MustCompile(`(?:^|/)memories(?:-[0-9]+)?/memories/[^/]+\.json$`)
var unsafeJSONEscape = regexp.MustCompile(`(?i)\\u(?:0000|d[89a-f][0-9a-f]{2})`)
var memoryFile = regexp.MustCompile(`^(?:memories|memory|memory_synthesis)\.(?:txt|md)$`)

func readExport(file io.ReaderAt, size int64, filename, provider string, summary bool, emit func(importedConversation) error) (int, error) {
	adapter, ok := importAdapters[provider]
	if !ok || size == 0 || size > importUploadLimit {
		return 0, errors.New("Choose a supported provider and a nonempty file up to 256 MiB")
	}
	ext := strings.ToLower(path.Ext(filename))
	if summary && (ext == ".txt" || ext == ".md") {
		return 0, readMemorySummary(io.NewSectionReader(file, 0, size), emit)
	}
	if summary && provider == "claude" && ext == ".json" {
		return 0, readClaudeMemory(io.NewSectionReader(file, 0, size), emit)
	}
	if !summary && ext == ".json" {
		return 0, readConversations(io.NewSectionReader(file, 0, size), adapter, emit)
	}
	if summary || ext != ".zip" {
		return 0, errors.New("Use a ZIP or conversation JSON, or paste a memory summary as text")
	}
	// Even a small ZIP can declare many zero-length directory entries.
	z, err := zip.NewReader(file, size)
	if err != nil || len(z.File) > 20000 {
		return 0, errors.New("Invalid ZIP or too many archive entries")
	}
	var total uint64
	seen := map[string]bool{}
	for _, entry := range z.File {
		name := entry.Name
		clean := strings.TrimSuffix(name, "/")
		if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") ||
			path.IsAbs(clean) || path.Clean(clean) != clean || strings.ContainsAny(name, "\\:\x00") ||
			(!entry.Mode().IsRegular() && !entry.Mode().IsDir()) || seen[clean] {
			return 0, errors.New("Unsafe or duplicate ZIP entry")
		}
		seen[clean] = true
		if entry.UncompressedSize64 > importExpandedLimit-total ||
			entry.UncompressedSize64 > (1<<20)+min(entry.CompressedSize64, uint64(importUploadLimit))*250 {
			return 0, errors.New("ZIP exceeds the expansion limit")
		}
		total += entry.UncompressedSize64
	}
	recognized, skipped := 0, 0
	for _, entry := range z.File {
		if entry.Mode().IsDir() {
			continue
		}
		base := strings.ToLower(path.Base(entry.Name))
		isConversation, isSummary := conversationFile.MatchString(base), memoryFile.MatchString(base)
		isClaudeMemory := provider == "claude" && (base == "memories.json" || claudeMemoryPath.MatchString(entry.Name))
		if !isConversation && !isSummary && !isClaudeMemory {
			skipped++
			continue
		}
		input, err := entry.Open()
		if err != nil {
			return skipped, errors.New("Could not open a supported ZIP entry")
		}
		limited := io.LimitReader(input, int64(entry.UncompressedSize64)+1)
		if isConversation {
			err = readConversations(limited, adapter, emit)
		} else if isClaudeMemory {
			err = readClaudeMemory(limited, emit)
		} else {
			err = readMemorySummary(limited, emit)
		}
		_ = input.Close()
		if err != nil {
			return skipped, err
		}
		recognized++
	}
	if recognized == 0 {
		return skipped, errors.New("ZIP has no supported conversation JSON or plain-text memory summary")
	}
	return skipped, nil
}

func readConversations(r io.Reader, adapter importAdapter, emit func(importedConversation) error) error {
	d := json.NewDecoder(r)
	first, err := d.Token()
	if err != nil || first != json.Delim('[') {
		return errors.New("Conversation JSON must contain a top-level array")
	}
	for index := 1; d.More(); index++ {
		var raw exportObject
		if err := d.Decode(&raw); err != nil {
			return fmt.Errorf("Malformed conversation JSON at record %d", index)
		}
		conversation, err := adapter(raw)
		if err != nil {
			return fmt.Errorf("Conversation %d: %w", index, err)
		}
		if err = emit(conversation); err != nil {
			return err
		}
	}
	if end, err := d.Token(); err != nil || end != json.Delim(']') || d.Decode(new(any)) != io.EOF {
		return errors.New("Conversation JSON has an incomplete array or unexpected trailing data")
	}
	return nil
}

func readMemorySummary(r io.Reader, emit func(importedConversation) error) error {
	const limit = 2 << 20
	body, err := io.ReadAll(io.LimitReader(r, limit+1))
	body = bytes.TrimSpace(bytes.TrimPrefix(body, []byte("\xef\xbb\xbf")))
	if err != nil || len(body) == 0 || len(body) > limit || !utf8.Valid(body) || bytes.Contains(body, []byte{0}) {
		return errors.New("Memory summaries must be nonempty UTF-8 text up to 2 MiB")
	}
	return emit(summaryConversation("Memory summary", "", string(body), nil))
}

func summaryConversation(title, origin, body string, updated *time.Time) importedConversation {
	id := digest([]byte(origin + "\x00" + body))
	return importedConversation{ID: id, Title: truncate(title, 500), Category: "summary", Updated: updated,
		Messages: []importedMessage{{ID: id, Node: id, Role: "summary", Text: strings.ReplaceAll(body, "\x00", "�"), ContentType: "text", Updated: updated}}}
}

func readClaudeMemory(r io.Reader, emit func(importedConversation) error) error {
	const limit = 16 << 20
	body, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil || len(body) > limit {
		return errors.New("Claude memory JSON exceeds 16 MiB or could not be read")
	}
	type account struct {
		Conversations string            `json:"conversations_memory"`
		Projects      map[string]string `json:"project_memories"`
		Files         []struct {
			Path, Content string
			Updated       json.RawMessage `json:"updated_at"`
		} `json:"memory_files"`
	}
	var accounts []account
	if json.Unmarshal(body, &accounts) != nil {
		var single account
		if json.Unmarshal(body, &single) != nil {
			return errors.New("Malformed Claude memory JSON")
		}
		accounts = []account{single}
	}
	emitted := 0
	for i, a := range accounts {
		before := emitted
		if strings.TrimSpace(a.Conversations) != "" {
			if err := emit(summaryConversation("Claude account memory", "account", a.Conversations, nil)); err != nil {
				return err
			}
			emitted++
		}
		keys := make([]string, 0, len(a.Projects))
		for key := range a.Projects {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			if strings.TrimSpace(a.Projects[key]) == "" {
				continue
			}
			if err := emit(summaryConversation("Claude project memory · "+key, "project:"+key, a.Projects[key], nil)); err != nil {
				return err
			}
			emitted++
		}
		for _, file := range a.Files {
			if strings.TrimSpace(file.Content) == "" {
				continue
			}
			if err := emit(summaryConversation("Claude memory file · "+file.Path, "file:"+file.Path, file.Content, exportTime(file.Updated))); err != nil {
				return err
			}
			emitted++
		}
		if emitted == before {
			return fmt.Errorf("Claude memory record %d contains no supported memory", i+1)
		}
	}
	if emitted == 0 {
		return errors.New("Claude memory JSON contains no supported memory records")
	}
	return nil
}

// PostgreSQL JSONB rejects NUL and isolated UTF-16 surrogate escapes.
func safeImportJSON(raw []byte) []byte {
	if !unsafeJSONEscape.Match(raw) {
		return raw
	}
	var value any
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if d.Decode(&value) != nil {
		return raw
	}
	clean, _ := json.Marshal(value)
	var normalized bytes.Buffer
	for i := 0; i < len(clean); i++ {
		if clean[i] == '\\' && i+1 < len(clean) {
			if bytes.HasPrefix(clean[i:], []byte(`\u0000`)) {
				normalized.WriteString(`\ufffd`)
				i += 5
				continue
			}
			normalized.WriteByte(clean[i])
			i++
		}
		normalized.WriteByte(clean[i])
	}
	return normalized.Bytes()
}

func exportString(raw json.RawMessage) string {
	var value string
	_ = json.Unmarshal(raw, &value)
	return strings.ReplaceAll(value, "\x00", "�")
}

func exportTime(raw json.RawMessage) *time.Time {
	if value := exportString(raw); value != "" {
		if date, err := time.Parse(time.RFC3339Nano, value); err == nil {
			date = date.UTC()
			return &date
		}
	}
	var seconds float64
	if json.Unmarshal(raw, &seconds) == nil && seconds > 0 && seconds < 253402300799 {
		whole, frac := math.Modf(seconds)
		t := time.Unix(int64(whole), int64(frac*1e9)).UTC()
		return &t
	}
	return nil
}

func chatGPTConversation(raw exportObject) (importedConversation, error) {
	c := importedConversation{ID: exportString(raw["conversation_id"]), Title: exportString(raw["title"]), Category: "conversation",
		Current: exportString(raw["current_node"]), Created: exportTime(raw["create_time"]), Updated: exportTime(raw["update_time"])}
	if c.ID == "" {
		c.ID = exportString(raw["id"])
	}
	var mapping map[string]struct {
		Parent  string
		Message exportObject
	}
	if json.Unmarshal(raw["mapping"], &mapping) != nil || mapping == nil {
		return c, errors.New("Expected a ChatGPT message mapping")
	}
	// A missing current node is safe to infer only when the graph has one tip.
	current := c.Current
	if _, known := mapping[current]; !known {
		parents := make(map[string]bool, len(mapping))
		for _, item := range mapping {
			parents[item.Parent] = true
		}
		current = ""
		for node := range mapping {
			if parents[node] {
				continue
			}
			if current != "" {
				current = ""
				break
			}
			current = node
		}
	}
	active := map[string]bool{}
	for node := current; node != "" && !active[node]; node = mapping[node].Parent {
		active[node] = true
	}
	for node, item := range mapping {
		m := item.Message
		msg := importedMessage{ID: exportString(m["id"]), Node: strings.ReplaceAll(node, "\x00", "�"),
			Parent: strings.ReplaceAll(item.Parent, "\x00", "�"), Created: exportTime(m["create_time"]), Updated: exportTime(m["update_time"]),
			ExcludedBranch: !active[node], Metadata: m}
		if msg.ID == "" {
			msg.ID = msg.Node
		}
		var author, content exportObject
		_ = json.Unmarshal(m["author"], &author)
		_ = json.Unmarshal(m["content"], &content)
		msg.Role, msg.ContentType = exportString(author["role"]), exportString(content["content_type"])
		if m == nil {
			msg.Role = "structure"
		}
		var parts []json.RawMessage
		partsErr := json.Unmarshal(content["parts"], &parts)
		if partsErr != nil && content["parts"] != nil {
			msg.References = append(msg.References, content["parts"])
		}
		lines := []string{}
		for _, part := range parts {
			if value := exportString(part); value != "" {
				lines = append(lines, value)
			} else if len(part) > 0 && part[0] != '"' {
				msg.References = append(msg.References, part)
			}
		}
		if value := exportString(content["text"]); value != "" {
			lines = append(lines, value)
		}
		msg.Text = strings.Join(lines, "\n")
		delete(m, "content")
		if len(content) != 0 {
			delete(content, "parts")
			delete(content, "text")
			m["content_metadata"], _ = json.Marshal(content)
		}
		c.Messages = append(c.Messages, msg)
	}
	sort.Slice(c.Messages, func(i, j int) bool {
		a, b := c.Messages[i], c.Messages[j]
		if a.Created != nil && b.Created != nil && !a.Created.Equal(*b.Created) {
			return a.Created.Before(*b.Created)
		}
		if (a.Created == nil) != (b.Created == nil) {
			return a.Created == nil
		}
		return a.Node < b.Node
	})
	// Place parents before children even when the provider omitted turn timestamps.
	index := make(map[string]int, len(c.Messages))
	for i, m := range c.Messages {
		index[m.Node] = i
	}
	ordered := make([]importedMessage, 0, len(c.Messages))
	visit := make([]uint8, len(c.Messages))
	chain := []int{}
	for i := range c.Messages {
		chain = chain[:0]
		for visit[i] == 0 {
			visit[i] = 1
			chain = append(chain, i)
			parent, exists := index[c.Messages[i].Parent]
			if !exists {
				break
			}
			if visit[parent] == 1 {
				return c, errors.New("ChatGPT message mapping contains a parent cycle")
			}
			i = parent
		}
		for k := len(chain) - 1; k >= 0; k-- {
			at := chain[k]
			visit[at] = 2
			ordered = append(ordered, c.Messages[at])
		}
	}
	c.Messages = ordered
	delete(raw, "mapping")
	return finishConversation(c, raw)
}

func claudeConversation(raw exportObject) (importedConversation, error) {
	c := importedConversation{ID: exportString(raw["uuid"]), Title: exportString(raw["name"]), Category: "conversation",
		Created: exportTime(raw["created_at"]), Updated: exportTime(raw["updated_at"])}
	var messages []exportObject
	if json.Unmarshal(raw["chat_messages"], &messages) != nil || messages == nil {
		return c, errors.New("Expected a Claude chat_messages array")
	}
	for i, m := range messages {
		id := exportString(m["uuid"])
		if id == "" {
			id = fmt.Sprintf("position-%d", i)
		}
		role := exportString(m["sender"])
		if role == "human" {
			role = "user"
		}
		msg := importedMessage{ID: id, Node: id, Role: role, Parent: exportString(m["parent_message_uuid"]),
			Created: exportTime(m["created_at"]), Updated: exportTime(m["updated_at"]), Metadata: m, ContentType: "text"}
		if msg.Parent == "" {
			msg.Parent = exportString(m["parent_id"])
		}
		msg.Text = exportString(m["text"])
		var blocks []exportObject
		if json.Unmarshal(m["content"], &blocks) != nil && len(m["content"]) > 0 && string(m["content"]) != "null" {
			msg.References = append(msg.References, m["content"])
		}
		blockText := []string{}
		for _, block := range blocks {
			if exportString(block["type"]) == "text" {
				blockText = append(blockText, exportString(block["text"]))
				delete(block, "text")
			}
			if len(block) > 1 || exportString(block["type"]) != "text" {
				data, _ := json.Marshal(block)
				msg.References = append(msg.References, data)
			}
		}
		richText := strings.Join(blockText, "\n")
		if richText != "" && !strings.Contains(msg.Text, richText) {
			if msg.Text != "" {
				msg.Text += "\n"
			}
			msg.Text += richText
		}
		delete(m, "text")
		delete(m, "content")
		c.Messages = append(c.Messages, msg)
	}
	delete(raw, "chat_messages")
	return finishConversation(c, raw)
}

func finishConversation(c importedConversation, raw exportObject) (importedConversation, error) {
	if c.Title == "" {
		c.Title = "Untitled conversation"
	}
	c.Title = truncate(c.Title, 500)
	c.Metadata = raw
	if c.ID == "" {
		data, _ := json.Marshal(c)
		c.ID = "content-" + digest(data)
	}
	return c, nil
}
