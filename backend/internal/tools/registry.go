package tools

import "slices"

const (
	GmailComposeScope  = "https://www.googleapis.com/auth/gmail.compose"
	GmailSendScope     = "https://www.googleapis.com/auth/gmail.send"
	CalendarWriteScope = "https://www.googleapis.com/auth/calendar.events"
)

var (
	filePathNestedFields = []FieldSpec{
		{Name: "path", Kind: FieldString},
	}
	fileMoveNestedFields = []FieldSpec{
		{Name: "path", Kind: FieldString},
		{Name: "destination", Kind: FieldString},
	}
	calendarCommonFields = []FieldSpec{
		{Name: "title", Kind: FieldString},
		{Name: "start", Kind: FieldString},
		{Name: "end", Kind: FieldString},
		{Name: "timezone", Kind: FieldString},
		{Name: "calendar", Kind: FieldString},
		{Name: "body", Kind: FieldString},
		{Name: "attendees", Kind: FieldStringArray, MaxItems: 20},
	}
	calendarUpdateFields = append(slices.Clone(calendarCommonFields), FieldSpec{Name: "eventId", Kind: FieldString})
)

// Specs is the canonical, ordered 20-tool catalog for Continuum.
var Specs = []ToolSpec{
	{
		Name:             "task.update",
		Category:         CategoryPersonal,
		Description:      "Update one local task",
		UILabel:          "Update local task",
		HomeStandalone:   true,
		InHomeSchema:     true,
		LocalPolicy:      true,
		HomeTaskRequired: true,
		PayloadFields: []FieldSpec{
			{Name: "status", Kind: FieldEnum, Enum: []string{"open", "in_progress", "waiting", "awaiting_review", "blocked", "completed", "dismissed"}},
			{Name: "body", Kind: FieldString},
		},
		HomeRequired: []string{"status", "body"},
		DraftFields: []UIFieldSpec{
			{Key: "status", Label: "New status"},
			{Key: "body", Label: "Reason", Long: true},
		},
	},
	{
		Name:           "settings.update",
		Category:       CategorySettings,
		Description:    "Update safe Continuum preferences",
		UILabel:        "Update preferences",
		HomeStandalone: true,
		InHomeSchema:   true,
		PayloadFields: []FieldSpec{
			{
				Name: "settings",
				Kind: FieldObject,
				Nested: []FieldSpec{
					{Name: "timezone", Kind: FieldString},
					{
						Name:           "weekdayHours",
						Kind:           FieldObject,
						Nested:         []FieldSpec{{Name: "start", Kind: FieldString}, {Name: "end", Kind: FieldString}},
						NestedRequired: []string{"start", "end"},
					},
					{Name: "resetWeekdayHours", Kind: FieldBoolean},
					{Name: "syncMinutes", Kind: FieldInteger},
					{Name: "retentionDays", Kind: FieldInteger},
					{Name: "codingMinutes", Kind: FieldInteger},
					{Name: "codingProvider", Kind: FieldEnum, Enum: []string{"codex", "claude", "grok", "antigravity", "auto"}},
				},
			},
		},
		HomeRequired: []string{"settings"},
	},
	{
		Name:            "email.draft",
		Category:        CategoryPersonal,
		Provider:        "gmail",
		Scope:           GmailComposeScope,
		Description:     "Save one draft in Gmail",
		UILabel:         "Create Gmail draft",
		WorkflowAllowed: true,
		WorkflowPlanner: true,
		InHomeSchema:    true,
		LocalPolicy:     true,
		PayloadFields: []FieldSpec{
			{Name: "to", Kind: FieldString},
			{Name: "subject", Kind: FieldString},
			{Name: "body", Kind: FieldString},
		},
		HomeRequired: []string{"to", "subject", "body"},
		DraftFields: []UIFieldSpec{
			{Key: "to", Label: "Recipient"},
			{Key: "subject", Label: "Subject"},
			{Key: "body", Label: "Message", Long: true},
		},
	},
	{
		Name:           "email.send",
		Category:       CategoryPersonal,
		Provider:       "gmail",
		Scope:          GmailSendScope,
		Description:    "Send one email",
		UILabel:        "Send email",
		HomeStandalone: true,
		InHomeSchema:   true,
		PayloadFields: []FieldSpec{
			{Name: "to", Kind: FieldString},
			{Name: "subject", Kind: FieldString},
			{Name: "body", Kind: FieldString},
		},
		HomeRequired: []string{"to", "subject", "body"},
		DraftFields: []UIFieldSpec{
			{Key: "to", Label: "Recipient"},
			{Key: "subject", Label: "Subject"},
			{Key: "body", Label: "Message", Long: true},
		},
	},
	{
		Name:               "calendar.create",
		Category:           CategoryPersonal,
		Provider:           "calendar",
		Scope:              CalendarWriteScope,
		Description:        "Create one event and notify listed attendees",
		UILabel:            "Create calendar event",
		WorkflowAllowed:    true,
		WorkflowPlanner:    true,
		InHomeSchema:       true,
		HasDurationMinutes: true,
		PayloadFields:      calendarCommonFields,
		HomeRequired:       []string{"title"},
		DraftFields: []UIFieldSpec{
			{Key: "title", Label: "Event title"},
			{Key: "calendar", Label: "Calendar ID"},
			{Key: "start", Label: "Starts (RFC3339 with offset)"},
			{Key: "end", Label: "Ends (RFC3339 with offset)"},
			{Key: "timezone", Label: "Time zone"},
			{Key: "attendees", Label: "Attendee emails, separated by commas"},
			{Key: "body", Label: "Description", Long: true},
		},
	},
	{
		Name:               "calendar.update",
		Category:           CategoryPersonal,
		Provider:           "calendar",
		Scope:              CalendarWriteScope,
		Description:        "Reschedule or update one Calendar event",
		UILabel:            "Update calendar event",
		WorkflowAllowed:    true,
		WorkflowPlanner:    true,
		InHomeSchema:       true,
		HasDurationMinutes: true,
		PayloadFields:      calendarUpdateFields,
		DraftFields: []UIFieldSpec{
			{Key: "title", Label: "Event title"},
			{Key: "calendar", Label: "Calendar ID"},
			{Key: "eventId", Label: "Event ID"},
			{Key: "start", Label: "Starts (RFC3339 with offset)"},
			{Key: "end", Label: "Ends (RFC3339 with offset)"},
			{Key: "timezone", Label: "Time zone"},
			{Key: "attendees", Label: "Attendee emails, separated by commas"},
			{Key: "body", Label: "Description", Long: true},
		},
	},
	{
		Name:            "calendar.delete",
		Category:        CategoryPersonal,
		Provider:        "calendar",
		Scope:           CalendarWriteScope,
		Description:     "Delete one Calendar event",
		UILabel:         "Delete calendar event",
		WorkflowAllowed: true,
		WorkflowPlanner: true,
		InHomeSchema:    true,
		PayloadFields: []FieldSpec{
			{Name: "title", Kind: FieldString},
			{Name: "start", Kind: FieldString},
			{Name: "calendar", Kind: FieldString},
			{Name: "eventId", Kind: FieldString},
		},
		HomeRequired:    []string{"title"},
		PlannerRequired: []string{"title"},
		DraftFields: []UIFieldSpec{
			{Key: "title", Label: "Event title"},
			{Key: "calendar", Label: "Calendar ID"},
			{Key: "start", Label: "Starts (RFC3339 with offset)"},
			{Key: "eventId", Label: "Event ID"},
		},
	},
	{
		Name:            "github.issue",
		Category:        CategoryPersonal,
		Provider:        "github",
		Description:     "Create one GitHub issue",
		UILabel:         "Create GitHub issue",
		WorkflowAllowed: true,
		WorkflowPlanner: true,
		InHomeSchema:    true,
		PayloadFields: []FieldSpec{
			{Name: "repository", Kind: FieldString},
			{Name: "title", Kind: FieldString},
			{Name: "body", Kind: FieldString},
		},
		HomeRequired: []string{"repository", "title", "body"},
		DraftFields: []UIFieldSpec{
			{Key: "repository", Label: "Repository (owner/name)"},
			{Key: "title", Label: "Issue title"},
			{Key: "body", Label: "Description", Long: true},
		},
	},
	{
		Name:            "github.issue.update",
		Category:        CategoryPersonal,
		Provider:        "github",
		Description:     "Update or close one GitHub issue",
		UILabel:         "Update GitHub issue",
		WorkflowAllowed: true,
		WorkflowPlanner: true,
		InHomeSchema:    true,
		PayloadFields: []FieldSpec{
			{Name: "repository", Kind: FieldString},
			{Name: "number", Kind: FieldString},
			{Name: "status", Kind: FieldEnum, Enum: []string{"open", "closed"}},
			{Name: "title", Kind: FieldString},
			{Name: "body", Kind: FieldString},
		},
		HomeRequired:    []string{"repository", "number"},
		PlannerRequired: []string{"repository", "number"},
		DraftFields: []UIFieldSpec{
			{Key: "repository", Label: "Repository (owner/name)"},
			{Key: "number", Label: "Issue number"},
			{Key: "status", Label: "State (open or closed)"},
			{Key: "title", Label: "Issue title"},
			{Key: "body", Label: "Description", Long: true},
		},
	},
	{
		Name:           "github.comment",
		Category:       CategoryPersonal,
		Provider:       "github",
		Description:    "Post one GitHub comment",
		UILabel:        "Post GitHub comment",
		HomeStandalone: true,
		InHomeSchema:   true,
		PayloadFields: []FieldSpec{
			{Name: "repository", Kind: FieldString},
			{Name: "number", Kind: FieldString},
			{Name: "body", Kind: FieldString},
		},
		HomeRequired: []string{"repository", "number", "body"},
		DraftFields: []UIFieldSpec{
			{Key: "repository", Label: "Repository (owner/name)"},
			{Key: "number", Label: "Issue or PR number"},
			{Key: "body", Label: "Comment", Long: true},
		},
	},
	{
		Name:            "coding.run",
		Category:        CategoryCoding,
		Description:     "Delegate a technical task to the selected coding agent",
		UILabel:         "Delegate coding task",
		WorkflowAllowed: true,
		HomeStandalone:  true,
		InHomeSchema:    true,
		PayloadFields: []FieldSpec{
			{Name: "repository", Kind: FieldString},
			{Name: "intent", Kind: FieldString},
			{Name: "prompt", Kind: FieldString},
			{Name: "agent", Kind: FieldString},
		},
		HomeRequired: []string{"repository", "intent", "prompt"},
		DraftFields: []UIFieldSpec{
			{Key: "repository", Label: "Repository (owner/name)"},
			{Key: "agent", Label: "Provider"},
			{Key: "intent", Label: "Work type"},
			{Key: "base", Label: "Base commit (defaults to the runner’s registered commit)"},
			{Key: "prompt", Label: "Task instructions", Long: true},
		},
	},
	{
		Name:        "coding.apply",
		Category:    CategoryCoding,
		Description: "Apply a verified coding patch to the approved target repository",
		UILabel:     "Apply verified patch",
		DraftFields: []UIFieldSpec{
			{Key: "title", Label: "Title"},
			{Key: "repository", Label: "Repository (owner/name)"},
			{Key: "base", Label: "Base commit"},
			{Key: "sourceRunId", Label: "Source coding run"},
			{Key: "artifactDigest", Label: "Patch SHA-256 digest"},
		},
	},
	{
		Name:            "file.create",
		Category:        CategoryPersonal,
		Provider:        "files",
		Description:     "Create a text document",
		UILabel:         "Create document",
		WorkflowAllowed: true,
		WorkflowPlanner: true,
		PlannerGroup:    "file_write",
		InHomeSchema:    true,
		LocalPolicy:     true,
		FileAction:      true,
		PayloadFields: []FieldSpec{
			{Name: "file", Kind: FieldObject, Nested: filePathNestedFields, NestedRequired: []string{"path"}},
			{Name: "body", Kind: FieldString},
		},
		HomeRequired:    []string{"file", "body"},
		PlannerRequired: []string{"file", "body"},
	},
	{
		Name:            "file.edit",
		Category:        CategoryPersonal,
		Provider:        "files",
		Description:     "Apply reviewed text edits",
		UILabel:         "Edit document",
		WorkflowAllowed: true,
		WorkflowPlanner: true,
		PlannerGroup:    "file_write",
		InHomeSchema:    true,
		LocalPolicy:     true,
		FileAction:      true,
		DestructiveFile: true,
		PayloadFields: []FieldSpec{
			{Name: "file", Kind: FieldObject, Nested: filePathNestedFields, NestedRequired: []string{"path"}},
			{Name: "body", Kind: FieldString},
		},
		HomeRequired:    []string{"file", "body"},
		PlannerRequired: []string{"file", "body"},
	},
	{
		Name:            "file.replace",
		Category:        CategoryPersonal,
		Provider:        "files",
		Description:     "Replace a text document",
		UILabel:         "Replace document",
		WorkflowAllowed: true,
		WorkflowPlanner: true,
		PlannerGroup:    "file_write",
		InHomeSchema:    true,
		LocalPolicy:     true,
		FileAction:      true,
		DestructiveFile: true,
		PayloadFields: []FieldSpec{
			{Name: "file", Kind: FieldObject, Nested: filePathNestedFields, NestedRequired: []string{"path"}},
			{Name: "body", Kind: FieldString},
		},
		HomeRequired:    []string{"file", "body"},
		PlannerRequired: []string{"file", "body"},
	},
	{
		Name:            "file.rename",
		Category:        CategoryPersonal,
		Provider:        "files",
		Description:     "Rename a text document",
		UILabel:         "Rename document",
		WorkflowAllowed: true,
		WorkflowPlanner: true,
		PlannerGroup:    "file_transfer",
		InHomeSchema:    true,
		LocalPolicy:     true,
		FileAction:      true,
		DestructiveFile: true,
		PayloadFields: []FieldSpec{
			{Name: "file", Kind: FieldObject, Nested: fileMoveNestedFields, NestedRequired: []string{"path", "destination"}},
		},
		HomeRequired:    []string{"file"},
		PlannerRequired: []string{"file"},
	},
	{
		Name:            "file.move",
		Category:        CategoryPersonal,
		Provider:        "files",
		Description:     "Move a text document",
		UILabel:         "Move document",
		WorkflowAllowed: true,
		WorkflowPlanner: true,
		PlannerGroup:    "file_transfer",
		InHomeSchema:    true,
		LocalPolicy:     true,
		FileAction:      true,
		DestructiveFile: true,
		PayloadFields: []FieldSpec{
			{Name: "file", Kind: FieldObject, Nested: fileMoveNestedFields, NestedRequired: []string{"path", "destination"}},
		},
		HomeRequired:    []string{"file"},
		PlannerRequired: []string{"file"},
	},
	{
		Name:            "file.mkdir",
		Category:        CategoryPersonal,
		Provider:        "files",
		Description:     "Create a directory",
		UILabel:         "Create folder",
		WorkflowAllowed: true,
		WorkflowPlanner: true,
		InHomeSchema:    true,
		LocalPolicy:     true,
		FileAction:      true,
		PayloadFields: []FieldSpec{
			{Name: "file", Kind: FieldObject, Nested: filePathNestedFields, NestedRequired: []string{"path"}},
		},
		HomeRequired:    []string{"file"},
		PlannerRequired: []string{"file"},
	},
	{
		Name:            "file.restore",
		Category:        CategoryPersonal,
		Provider:        "files",
		Description:     "Restore a previous document version",
		UILabel:         "Restore document",
		WorkflowAllowed: true,
		LocalPolicy:     true,
		FileAction:      true,
		DestructiveFile: true,
	},
	{
		Name:        "browser.inspect",
		Category:    CategoryPersonal,
		Description: "Inspect one authorized loopback web page (read-only)",
		UILabel:     "Inspect web page",
	},
	{
		Name:        "browser.submit",
		Category:    CategoryPersonal,
		Description: "Submit one approved form on an authorized loopback web page",
		UILabel:     "Submit web form",
	},
}

// Registry indexes all 21 canonical ToolSpecs by name.
var Registry = func() map[string]ToolSpec {
	m := make(map[string]ToolSpec, len(Specs))
	for _, spec := range Specs {
		m[spec.Name] = spec
	}
	return m
}()

// Lookup returns the ToolSpec for tool if registered.
func Lookup(tool string) (ToolSpec, bool) {
	spec, ok := Registry[tool]
	return spec, ok
}

// WorkflowAllowed reports whether tool is permitted as a workflow step.
func WorkflowAllowed(tool string) bool {
	spec, ok := Registry[tool]
	return ok && spec.WorkflowAllowed
}

// HomeStandalone reports whether tool can be proposed via Home standalone run.
func HomeStandalone(tool string) bool {
	spec, ok := Registry[tool]
	return ok && spec.HomeStandalone
}

// IsLocalPolicyTool reports whether tool is eligible for the "local" auto-approval policy.
func IsLocalPolicyTool(tool string) bool {
	spec, ok := Registry[tool]
	return ok && spec.LocalPolicy
}

// FileActionKind reports whether tool operates on local files.
func FileActionKind(tool string) bool {
	spec, ok := Registry[tool]
	return ok && spec.FileAction
}

// FileDestructive reports whether tool mutates or moves an existing local file.
func FileDestructive(tool string) bool {
	spec, ok := Registry[tool]
	return ok && spec.DestructiveFile
}
