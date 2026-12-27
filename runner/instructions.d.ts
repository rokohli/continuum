export function buildCodingInstructions(options: {
  intent: "coding" | "review" | "triage" | string;
  prompt: string;
  projectContext?: string;
  workspaceLabel?: string;
}): string;
