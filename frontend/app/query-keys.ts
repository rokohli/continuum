import type { QueryClient } from "@tanstack/react-query";

export const qk = {
  me: ["me"] as const,
  overview: ["overview"] as const,
  briefing: ["briefing"] as const,
  proactiveSettings: ["proactive-settings"] as const,
  proactiveMetrics: ["proactive-metrics"] as const,
  observationFeedback: ["observation-feedback"] as const,
  observationPriorityPreview: ["observation-priority-preview"] as const,
  settings: ["settings"] as const,
  diagnostics: ["diagnostics"] as const,
  audit: ["audit"] as const,
  connections: ["connections"] as const,
  connectionProviders: ["connection-providers"] as const,
  connectionOptions: ["connection-options"] as const,
  fileFolders: ["file-folders"] as const,
  fileHostState: ["file-host-state"] as const,
  indexedFiles: ["indexed-files"] as const,
  tasks: ["tasks"] as const,
  task: (id?: string) => (id ? (["task", id] as const) : (["task"] as const)),
  workflows: ["workflows"] as const,
  workflow: ["workflow"] as const,
  workflowFocus: ["workflow-focus"] as const,
  runs: ["runs"] as const,
  run: (id?: string) => (id ? (["run", id] as const) : (["run"] as const)),
  coding: ["coding"] as const,
  memory: ["memory"] as const,
  entities: ["entities"] as const,
  relatedEntities: ["related-entities"] as const,
  projects: ["projects"] as const,
  project: ["project"] as const,
  projectFilter: ["project-filter"] as const,
  projectAgentSessions: ["project-agent-sessions"] as const,
  fileNote: ["file-note"] as const,
  decisionResolution: ["decision-resolution"] as const,
  imports: ["imports"] as const,
  importBatch: ["import"] as const,
  importMemories: ["import-memories"] as const,
  importSource: ["import-source"] as const,
  importConversation: ["import-conversation"] as const,
  agentContributions: ["agent-contributions"] as const,
  agentGrants: ["agent-grants"] as const,
  assistantThreads: ["assistant-threads"] as const,
  assistantTurns: ["assistant-turns"] as const,
  computerUse: ["computer-use"] as const,
};

function invalidatePrefixes(client: QueryClient, keys: readonly (readonly unknown[])[]) {
  return Promise.all(keys.map((queryKey) => client.invalidateQueries({ queryKey })));
}

export function invalidateDemo(client: QueryClient) {
  return invalidatePrefixes(client, [
    qk.overview,
    qk.briefing,
    qk.connections,
    qk.tasks,
    qk.task(),
    qk.workflows,
    qk.workflow,
    qk.workflowFocus,
    qk.runs,
    qk.run(),
    qk.memory,
    qk.projects,
    qk.project,
    qk.projectFilter,
    qk.entities,
    qk.relatedEntities,
    qk.projectAgentSessions,
    qk.diagnostics,
  ]);
}

export function invalidateTasks(client: QueryClient, taskId?: string) {
  return invalidatePrefixes(client, [
    qk.tasks,
    qk.task(taskId),
    qk.overview,
    qk.briefing,
    qk.project,
    qk.workflows,
    qk.workflowFocus,
  ]);
}

export function invalidateConnections(client: QueryClient, includeIndexedData = false) {
  const keys: (readonly unknown[])[] = [
    qk.connections,
    qk.connectionOptions,
    qk.fileFolders,
    qk.fileHostState,
    qk.indexedFiles,
    qk.diagnostics,
    qk.overview,
    qk.audit,
    qk.briefing,
    qk.proactiveSettings,
    qk.runs,
  ];
  if (includeIndexedData) {
    keys.push(
      qk.memory,
      qk.projects,
      qk.project,
      qk.projectFilter,
      qk.entities,
      qk.relatedEntities,
      qk.projectAgentSessions,
      qk.tasks,
      qk.imports,
      qk.importBatch,
    );
  }
  return invalidatePrefixes(client, keys);
}

export function invalidateSettings(client: QueryClient) {
  return invalidatePrefixes(client, [
    qk.settings,
    qk.diagnostics,
    qk.briefing,
    qk.overview,
    qk.proactiveSettings,
  ]);
}

export function invalidateWorkflows(client: QueryClient) {
  return invalidatePrefixes(client, [
    qk.workflows,
    qk.workflow,
    qk.workflowFocus,
    qk.runs,
    qk.overview,
    qk.briefing,
    qk.tasks,
    qk.task(),
    qk.coding,
    qk.audit,
    qk.memory,
  ]);
}

export function invalidateRuns(client: QueryClient, runId?: string) {
  return invalidatePrefixes(client, [
    qk.run(runId),
    qk.runs,
    qk.workflows,
    qk.workflow,
    qk.overview,
    qk.tasks,
    qk.task(),
    qk.briefing,
    qk.audit,
    qk.memory,
    qk.projects,
    qk.project,
    qk.coding,
  ]);
}

export function invalidateMemory(client: QueryClient) {
  return invalidatePrefixes(client, [
    qk.memory,
    qk.project,
    qk.projects,
    qk.projectFilter,
    qk.entities,
    qk.relatedEntities,
    qk.projectAgentSessions,
    qk.overview,
    qk.briefing,
    qk.imports,
    qk.importSource,
    qk.importMemories,
    qk.fileNote,
    qk.decisionResolution,
    qk.agentContributions,
  ]);
}

export function invalidateImports(client: QueryClient) {
  return invalidatePrefixes(client, [
    qk.imports,
    qk.importBatch,
    qk.importMemories,
    qk.importSource,
    qk.importConversation,
    qk.memory,
    qk.projects,
    qk.project,
    qk.projectFilter,
    qk.entities,
    qk.relatedEntities,
    qk.projectAgentSessions,
    qk.tasks,
    qk.overview,
    qk.briefing,
    qk.diagnostics,
  ]);
}

export function invalidateProactive(client: QueryClient, includeSettings = false) {
  const keys: (readonly unknown[])[] = [
    qk.briefing,
    qk.overview,
    qk.tasks,
    qk.workflows,
    qk.proactiveMetrics,
    qk.observationFeedback,
  ];
  if (includeSettings) {
    keys.push(qk.proactiveSettings, qk.observationPriorityPreview);
  }
  return invalidatePrefixes(client, keys);
}
