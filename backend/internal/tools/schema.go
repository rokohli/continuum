package tools

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// OrderedObject builds an object JSON Schema whose properties preserve priorityKeys first
// (e.g. "use", "tool", "action") so constrained decoders choose the discriminator before arguments.
func OrderedObject(properties map[string]any, priorityKeys []string, required ...string) map[string]any {
	var ordered bytes.Buffer
	ordered.WriteByte('{')
	first := true
	seen := map[string]bool{}
	writeProp := func(key string, value any) {
		if !first {
			ordered.WriteByte(',')
		}
		first = false
		name, _ := json.Marshal(key)
		raw, _ := json.Marshal(value)
		ordered.Write(name)
		ordered.WriteByte(':')
		ordered.Write(raw)
	}
	for _, key := range priorityKeys {
		if value, ok := properties[key]; ok {
			seen[key] = true
			writeProp(key, value)
		}
	}
	keys := slices.Sorted(maps.Keys(properties))
	for _, key := range keys {
		if seen[key] {
			continue
		}
		writeProp(key, properties[key])
	}
	ordered.WriteByte('}')
	schema := map[string]any{"type": "object", "properties": json.RawMessage(ordered.Bytes()), "additionalProperties": false}
	if len(required) > 0 {
		schema["required"] = required
	}
	return schema
}

func fieldSchema(f FieldSpec, priorityKeys []string) map[string]any {
	switch f.Kind {
	case FieldInteger:
		return map[string]any{"type": "integer"}
	case FieldBoolean:
		return map[string]any{"type": "boolean"}
	case FieldStringArray:
		out := map[string]any{"type": "array", "items": map[string]any{"type": "string"}}
		if f.MaxItems > 0 {
			out["maxItems"] = f.MaxItems
		}
		return out
	case FieldEnum:
		return map[string]any{"type": "string", "enum": f.Enum}
	case FieldObject:
		props := make(map[string]any, len(f.Nested))
		for _, child := range f.Nested {
			props[child.Name] = fieldSchema(child, priorityKeys)
		}
		return OrderedObject(props, priorityKeys, f.NestedRequired...)
	default:
		return map[string]any{"type": "string"}
	}
}

func fieldsSchema(fields []FieldSpec, required []string, priorityKeys []string) map[string]any {
	props := make(map[string]any, len(fields))
	for _, f := range fields {
		props[f.Name] = fieldSchema(f, priorityKeys)
	}
	return OrderedObject(props, priorityKeys, required...)
}

// HomeSchema generates the constrained JSON Schema for Continuum Home from the canonical 20-tool registry.
func HomeSchema() map[string]any {
	text := map[string]any{"type": "string"}
	number := map[string]any{"type": "integer"}
	boolean := map[string]any{"type": "boolean"}
	object := func(properties map[string]any, required ...string) map[string]any {
		return OrderedObject(properties, []string{"use", "tool"}, required...)
	}
	fields := func(names string) map[string]any {
		properties := map[string]any{}
		for _, name := range strings.Fields(names) {
			properties[name] = text
		}
		return properties
	}

	var stepVariants, runVariants []map[string]any
	names := slices.Sorted(maps.Keys(Registry))
	for _, tool := range names {
		spec := Registry[tool]
		if !spec.InHomeSchema {
			continue
		}
		properties := map[string]any{
			"tool":    map[string]any{"type": "string", "enum": []string{tool}},
			"payload": fieldsSchema(spec.PayloadFields, spec.HomeRequired, []string{"use", "tool"}),
		}
		stepFields := []string{"tool", "payload"}
		if spec.HasDurationMinutes {
			properties["durationMinutes"] = number
			stepFields = []string{"tool", "durationMinutes", "payload"}
		}
		switch {
		case spec.WorkflowAllowed:
			stepVariants = append(stepVariants, object(properties, stepFields...))
		case spec.HomeStandalone:
			properties["use"] = map[string]any{"type": "string", "enum": []string{"run"}}
			properties["task"] = text
			runRequired := []string{"use", "tool", "payload"}
			if spec.HomeTaskRequired {
				runRequired = []string{"use", "tool", "task", "payload"}
			}
			runVariants = append(runVariants, object(properties, runRequired...))
		}
	}

	sources := map[string]any{"type": "array", "items": text, "maxItems": 8}
	steps := map[string]any{"type": "array", "items": map[string]any{"oneOf": stepVariants}, "minItems": 1, "maxItems": 6}
	var variants []map[string]any
	add := func(use string, properties map[string]any, required ...string) {
		properties["use"] = map[string]any{"type": "string", "enum": []string{use}}
		variants = append(variants, object(properties, append([]string{"use"}, required...)...))
	}
	add("plan", map[string]any{"steps": steps, "sources": sources}, "steps")
	add("revise", map[string]any{"steps": steps, "sources": sources}, "steps")
	add("project_review", map[string]any{"project": text, "checklist": text, "calendarTiming": text, "text": text})
	add("search", map[string]any{"query": text, "project": text, "provider": text}, "query")
	add("read", map[string]any{"path": text}, "path")
	add("browser_inspect", map[string]any{"url": text, "hostId": text}, "url")
	add("browser_submit", map[string]any{
		"url":              text,
		"hostId":           text,
		"observationRunId": text,
		"domHash":          text,
		"targetSelector":   text,
		"formValues":       map[string]any{"type": "object", "additionalProperties": text},
		"summary":          text,
	}, "url", "observationRunId", "domHash", "targetSelector", "formValues")
	add("agenda", map[string]any{"period": text, "present": boolean}, "period")
	add("work", map[string]any{"project": text, "query": text, "period": text, "present": boolean})
	add("recap", map[string]any{"project": text, "present": boolean}, "project")
	add("status", map[string]any{"present": boolean})
	add("calculate", map[string]any{"operation": text, "left": text, "right": text, "present": boolean}, "operation", "left", "right")
	add("show", map[string]any{"result": number}, "result")
	add("open", map[string]any{"view": text, "text": text}, "view")
	add("task", map[string]any{"text": text}, "text")
	add("remember", map[string]any{
		"text":     text,
		"title":    text,
		"project":  text,
		"category": map[string]any{"type": "string", "enum": []string{"preference", "fact", "decision", "commitment"}},
	}, "text")
	add("forget", map[string]any{"query": text, "project": text}, "query")
	add("answer", map[string]any{"text": text, "sources": sources}, "text")
	add("clarify", map[string]any{"text": text}, "text")
	_ = fields
	return map[string]any{"oneOf": append(variants, runVariants...)}
}

// WorkflowModelSchema generates the constrained JSON Schema for goal-only workflow planning
// and project review from the canonical 19-tool registry.
func WorkflowModelSchema(reviewIDs []string) map[string]any {
	text := map[string]any{"type": "string"}
	object := func(properties map[string]any, required ...string) map[string]any {
		return OrderedObject(properties, []string{"action", "payload"}, required...)
	}
	if len(reviewIDs) > 0 {
		calendar := map[string]any{"title": text, "calendar": text, "start": text, "end": text, "timezone": text}
		return object(map[string]any{
			"evidence": map[string]any{"type": "array", "minItems": 1, "maxItems": min(8, len(reviewIDs)),
				"items": map[string]any{"type": "string", "enum": reviewIDs}},
			"calendar": object(calendar, "title"),
		}, "evidence", "calendar")
	}

	type plannerEntry struct {
		tools []string
		spec  ToolSpec
	}
	var groups []plannerEntry
	groupIdx := map[string]int{}
	for _, spec := range Specs {
		if !spec.WorkflowPlanner {
			continue
		}
		if spec.PlannerGroup != "" {
			if idx, ok := groupIdx[spec.PlannerGroup]; ok {
				groups[idx].tools = append(groups[idx].tools, spec.Name)
				continue
			}
			groupIdx[spec.PlannerGroup] = len(groups)
		}
		groups = append(groups, plannerEntry{tools: []string{spec.Name}, spec: spec})
	}

	variants := make([]map[string]any, 0, len(groups))
	for _, entry := range groups {
		payload := fieldsSchema(entry.spec.PayloadFields, entry.spec.PlannerRequired, []string{"action", "payload"})
		// Put the action before its fields so constrained decoding chooses the action first.
		step := object(map[string]any{
			"action":  map[string]any{"type": "string", "enum": entry.tools},
			"payload": payload,
		}, "action", "payload")
		variants = append(variants, step)
	}
	return object(map[string]any{"steps": map[string]any{
		"type": "array", "items": map[string]any{"oneOf": variants}, "minItems": 1, "maxItems": 6,
	}}, "steps")
}

// RenderTypeScriptSpec renders the canonical TypeScript tool catalog consumed by frontend/app/*.
func RenderTypeScriptSpec() string {
	var buf bytes.Buffer
	buf.WriteString("// Code generated by backend/internal/tools; DO NOT EDIT.\n")
	buf.WriteString("import type { Action } from \"./api\";\n\n")

	buf.WriteString("export const generatedTools: Record<string, string> = {\n")
	for _, spec := range Specs {
		if spec.FileAction {
			continue
		}
		fmt.Fprintf(&buf, "  %q: %q,\n", spec.Name, spec.UILabel)
	}
	buf.WriteString("};\n\n")

	buf.WriteString("export const generatedFileActionLabels: Record<string, string> = {\n")
	for _, spec := range Specs {
		if !spec.FileAction {
			continue
		}
		fmt.Fprintf(&buf, "  %q: %q,\n", spec.Name, spec.UILabel)
	}
	buf.WriteString("};\n\n")

	buf.WriteString("export const generatedWorkflowTools: string[] = [\n")
	for _, spec := range Specs {
		if !spec.WorkflowPlanner {
			continue
		}
		fmt.Fprintf(&buf, "  %q,\n", spec.Name)
	}
	buf.WriteString("];\n\n")

	buf.WriteString("export const generatedActionFields: Record<string, [keyof Action, string, boolean?][]> = {\n")
	for _, spec := range Specs {
		if len(spec.DraftFields) == 0 {
			continue
		}
		fmt.Fprintf(&buf, "  %q: [\n", spec.Name)
		for _, field := range spec.DraftFields {
			if field.Long {
				fmt.Fprintf(&buf, "    [%q, %q, true],\n", field.Key, field.Label)
			} else {
				fmt.Fprintf(&buf, "    [%q, %q],\n", field.Key, field.Label)
			}
		}
		buf.WriteString("  ],\n")
	}
	buf.WriteString("};\n")
	return buf.String()
}
