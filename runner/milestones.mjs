const agentNames = new Map([
  ["codex", "Codex"], ["claude", "Claude Code"], ["antigravity", "Antigravity"], ["grok", "Grok"],
]);

// Provider diagnostics can contain prompts, commands, paths or credentials.
export function codingMilestone(stage, agent, at = new Date().toISOString()) {
  const running = "Running " + (agentNames.get(agent) ?? "coding agent");
  switch (stage) {
    case "routing": return {stage, at, phase:"Choosing an approved agent", summary:"Using the approved fallback agent."};
    case "sandbox": return {stage, at, phase:"Preparing isolated workspace", summary:"Preparing a workspace from the approved commit."};
    case "provider_started": return {stage, at, phase:running, summary:"The coding agent started."};
    case "command":
    case "tool":
    case "file_change": return {stage, at, phase:running, summary:"The coding agent is working in the isolated workspace."};
    case "usage": return {stage, at, phase:running, summary:"The coding agent reported usage."};
    case "diff_ready": return {stage, at, phase:"Collecting changes and report", summary:"Checking changes in the isolated workspace."};
    case "report_ready": return {stage, at, phase:"Report ready", summary:"The report and available changes are ready for review."};
    case "error": return {stage, at, phase:"Agent reported an error", summary:"See the run outcome for next steps."};
  }
}
