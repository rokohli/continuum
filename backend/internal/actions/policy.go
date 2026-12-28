package actions

import (
	"continuum/internal/core"
	"continuum/internal/tools"
)

// PolicyAllowsStep reports whether policy ("local" or "full") allows automatic execution of tool.
func PolicyAllowsStep(policy, tool string) bool {
	if core.IsComputerUseTool(tool) {
		return false
	}
	switch policy {
	case "local":
		return tools.IsLocalPolicyTool(tool)
	case "full":
		return tools.IsLocalPolicyTool(tool) || tool == "calendar.create" || tool == "calendar.update" ||
			tool == "calendar.delete" || tool == "github.issue" || tool == "github.issue.update" ||
			tool == "github.comment" || tool == "email.send" || tool == "coding.run"
	default:
		return false
	}
}

// PolicyAllowsWorkflow reports whether policy permits automatic execution of every step in a non-empty workflow.
func PolicyAllowsWorkflow(policy string, steps []tools.PreparedWorkflowStep) bool {
	if policy != "local" && policy != "full" || len(steps) == 0 {
		return false
	}
	for _, step := range steps {
		if !PolicyAllowsStep(policy, step.Spec.Tool) {
			return false
		}
	}
	return true
}
