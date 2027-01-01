"use client";

import { useEffect, useRef, useState, type FormEvent, type ReactNode } from "react";
import { useQueries, useQuery, useQueryClient } from "@tanstack/react-query";
import { Modal } from "../../components/modal";
import { Button, Input } from "../../components/ui";
import { api, date, pretty, safeLink, type AssistantThread, type Source, type Task } from "../api";
import { Pages, Problem, memoryAgents } from "../components/shared";
import { invalidateMemory, qk } from "../query-keys";
import { RetrievalLog } from "./agent-connections";
import { RelatedEntities, type GraphNode } from "./entity-graph";
import { RestoreSnapshotModal } from "./project-restore";

type ImportedSource = Source & {
  conversation_id: string;
  projects: string[];
  metadata: {
    FilePath?: string;
    FileType?: string;
    FileSection?: number;
    FilePage?: number;
    Origin?: string;
    Role?: string;
    ThreadID?: string;
    TurnID?: number;
    Restored?: boolean;
    RestoredNoteLinks?: string[];
  };
};
type NoteLink = { id: string; path: string };
type NoteDetails = { properties: Record<string, string[]> | null; links: NoteLink[]; backlinks: NoteLink[]; attachments: string[] | null };
type Message = { id: string; body: string; metadata: { Role: string; Created?: string; ExcludedBranch: boolean } };
type Conversation = { title: string; provider: string; created_at?: string; messages: Message[] };
export type Project = { id: string; name: string; evidence_count: number; first_discussed?: string };
type ProjectTask = Pick<Task, "id" | "title" | "status" | "due_at"> & { has_prerequisite?: boolean };
type ProjectEvidence = { source: string; title: string; occurred_at?: string };
export type Timeline = {
  name: string;
  first_discussed?: string;
  known_status?: string;
  status_source?: string;
  blockers?: { memory: string; source: string; statement: string; title: string; occurred_at?: string }[];
  objectives: { source: string; statement: string }[];
  events: {
    source: string;
    title: string;
    body: string;
    url: string;
    kind: string;
    agent?: string;
    agent_session?: string;
    agent_state?: string;
    sections?: { source: string; section: number | null; page: number | null; excerpt: string }[] | null;
    handoff?: {
      summary: string;
      goal?: string;
      observations?: string[];
      decisions?: string[];
      artifacts?: string[];
      tests?: string[];
      refs?: string[];
      blockers?: string[];
      remaining?: string;
      next_action?: string;
    };
    occurred_at?: string;
    memory?: string;
    statement?: string;
    fact_type?: string;
    resolution?: string;
    owner_confirmed?: boolean;
  }[];
  tasks: ProjectTask[];
  next_tasks?: ProjectTask[];
  blocked_tasks?: ProjectTask[];
  open_pulls?: ProjectEvidence[];
  reported_follow_ups?: (ProjectEvidence & { follow_up: string; agent: string; agent_state: string })[];
  backlog_items?: (ProjectEvidence & { memory: string; statement: string })[];
  open_task_count?: number;
  related?: GraphNode[];
};

const importProviderName = (value: string) => (value === "chatgpt" ? "ChatGPT" : "Claude");
const decisionStatus: Record<string, string> = {
  proposal: "Proposed",
  current: "Current",
  superseded: "Superseded",
  needs_review: "Uncertain",
};

export function ImportedConversation({ source, conversation, onChanged }: { source: string; conversation: string; onChanged: () => void }) {
  const client = useQueryClient();
  const [page, setPage] = useState(0),
    [error, setError] = useState<unknown>(),
    [busy, setBusy] = useState(false);
  const evidence = useQuery({ queryKey: [...qk.importSource, source], queryFn: () => api<ImportedSource>("sources/" + source), enabled: !!source });
  const id = conversation || evidence.data?.conversation_id;
  const thread = useQuery({
    queryKey: [...qk.importConversation, id, page],
    queryFn: () => api<Conversation>(`import-conversations/${id}?offset=${page * 100}`),
    enabled: !!id,
  });
  const selected = evidence.data;
  const note = useQuery({
    queryKey: [...qk.fileNote, source],
    queryFn: () => api<NoteDetails>("sources/" + source + "/note"),
    enabled:
      selected?.metadata.FileType === "markdown" ||
      Boolean(selected?.metadata.Restored && (selected.kind === "local_file" || selected.metadata.RestoredNoteLinks?.length)),
  }).data;
  async function correctProject(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    setBusy(true);
    setError(undefined);
    try {
      await api("sources/" + source + "/project", "PATCH", { project: new FormData(e.currentTarget).get("project") });
      onChanged();
      await invalidateMemory(client);
    } catch (e) {
      setError(e);
    } finally {
      setBusy(false);
    }
  }
  const c = thread.data;
  return (
    <section className="flat-section below">
      <div className="flat-section-head">
        <h2>{c?.title ?? selected?.title ?? "Source evidence"}</h2>
        {c ? (
          <p>
            {importProviderName(c.provider)} · {date(c.created_at, true)}
          </p>
        ) : (
          selected && (
            <p className="muted">
              {pretty(selected.provider ?? selected.kind)}
              {selected.occurred_at && " · " + date(selected.occurred_at, true)}
            </p>
          )
        )}
      </div>
      <div className="settings-form stack">
        <Problem error={evidence.error || thread.error || error} />
        {source && evidence.isPending && <p role="status">Loading source evidence…</p>}
        {selected && (
          <>
            {selected.metadata.FilePath && (
              <p>
                {selected.metadata.FilePath} · {selected.metadata.FilePage ? "Page " + selected.metadata.FilePage : "Section " + selected.metadata.FileSection}
              </p>
            )}
            <h3>Excerpt</h3>
            <p className="preline">{selected.body || "This excerpt has no text."}</p>
            {safeLink(selected.url) && !selected.url.startsWith("/") && (
              <a href={safeLink(selected.url)} target="_blank" rel="noreferrer">
                Open original
              </a>
            )}
            {note && (note.links.length > 0 || note.backlinks.length > 0 || !!note.attachments?.length || note.properties) && (
              <details>
                <summary>Note properties and relationships</summary>
                {note.properties && (
                  <dl>
                    {Object.entries(note.properties).map(([key, values]) => (
                      <div key={key}>
                        <dt>{key}</dt>
                        <dd>{values.join(", ")}</dd>
                      </div>
                    ))}
                  </dl>
                )}
                {([["Linked notes", note.links], ["Backlinks", note.backlinks]] as const).map(
                  ([label, links]) =>
                    links.length > 0 && (
                      <div key={label}>
                        <h3>{label}</h3>
                        <ul>
                          {links.map((link) => (
                            <li key={link.id}>
                              <a href={"/?view=memory&source=" + link.id}>{link.path}</a>
                            </li>
                          ))}
                        </ul>
                      </div>
                    ),
                )}
                {!!note.attachments?.length && (
                  <div>
                    <h3>Attachment references</h3>
                    <ul>
                      {note.attachments.map((path) => (
                        <li key={path}>{path}</li>
                      ))}
                    </ul>
                  </div>
                )}
              </details>
            )}
            {selected.kind === "user_note" && selected.metadata.Origin && (
              <p className="muted">
                {selected.metadata.Origin === "home_remember"
                  ? "Remembered in Home"
                  : selected.metadata.Origin === "home_promote"
                    ? "Saved from conversation"
                    : "Authored note"}
              </p>
            )}
            {(selected.kind.startsWith("ai_") || selected.kind === "local_file" || selected.kind === "user_note") && (
              <form className="inline" onSubmit={correctProject}>
                <label className="field">
                  <span>Related project</span>
                  <Input key={selected.projects.join(",")} name="project" maxLength={120} defaultValue={selected.projects.join(", ")} placeholder="Leave blank to clear" />
                </label>
                <Button disabled={busy} type="submit" variant="outline">
                  Save project
                </Button>
              </form>
            )}
          </>
        )}
        {c && (
          <>
            <h3>Messages</h3>
            <ul className="source-list">
              {c.messages.map((m) => (
                <li key={m.id} className="stack">
                  <strong>
                    {pretty(m.metadata.Role || "unknown")} · {date(m.metadata.Created, true)}
                    {m.metadata.ExcludedBranch && " · Alternate reply"}
                  </strong>
                  <p className="preline">{m.body || "No message text available."}</p>
                </li>
              ))}
            </ul>
            {(page > 0 || c.messages.length >= 100) && <Pages page={page} size={100} count={c.messages.length} setPage={setPage} />}
          </>
        )}
      </div>
    </section>
  );
}

export function DecisionResolution({
  id,
  chosen,
  onChanged,
  expanded = false,
  inline = false,
  dates,
}: {
  id: string;
  chosen: boolean;
  onChanged: () => void;
  expanded?: boolean;
  inline?: boolean;
  dates?: Map<string, string>;
}) {
  const client = useQueryClient();
  const [review, setReview] = useState(expanded),
    [choice, setChoice] = useState(id),
    [busy, setBusy] = useState(false),
    [error, setError] = useState<unknown>();
  const path = "memory/" + id + "/resolution";
  const query = useQuery({
    queryKey: [...qk.decisionResolution, id],
    queryFn: () => api<{ id: string; statement: string; source: string; title: string }[]>(path),
    enabled: review && !chosen,
    staleTime: 0,
  });
  const missingDates = [...new Set(query.data?.filter((item) => item.source && !dates?.has(item.id)).map((item) => item.source))];
  const sourceDates = useQueries({
    queries: missingDates.map((source) => ({
      queryKey: [...qk.importSource, source],
      queryFn: () => api<ImportedSource>("sources/" + source),
      enabled: review,
    })),
  });
  const dateBySource = new Map(missingDates.map((source, i) => [source, sourceDates[i]?.data?.occurred_at]));
  async function save() {
    setBusy(true);
    setError(undefined);
    try {
      const target = chosen
        ? undefined
        : choice === id
          ? (query.data ?? [])
          : await api<{ id: string; statement: string; source: string; title: string }[]>("memory/" + choice + "/resolution");
      await api(
        chosen ? path : "memory/" + choice + "/resolution",
        chosen ? "DELETE" : "POST",
        chosen ? undefined : { supersede: target?.filter((item) => item.id !== choice).map((item) => item.id) },
      );
      onChanged();
      setReview(false);
      await invalidateMemory(client);
    } catch (e) {
      setError(e);
      if (!chosen) void query.refetch();
    } finally {
      setBusy(false);
    }
  }
  return (
    <>
      {!inline && (
        <div>
          <Button variant="outline" onClick={() => setReview(!review)} aria-expanded={review}>
            {chosen ? "Restore conflicting decisions" : "Review conflicting decisions"}
          </Button>
        </div>
      )}
      {review && (
        <div className="stack">
          <Problem error={error ?? query.error} />
          {chosen ? (
            <p>Make the previously displaced decisions eligible for review again.</p>
          ) : query.isPending ? (
            <p role="status">Loading competing decisions…</p>
          ) : (
            <fieldset className="conflict-options">
              <legend>Which decision should stay current?</legend>
              {query.data?.map((item) => {
                const occurred = dateBySource.get(item.source);
                const when = dates?.get(item.id) ?? (occurred ? date(occurred, true) : undefined);
                return (
                  <div className="conflict-option" key={item.id}>
                    <label>
                      <input type="radio" name={"decision-" + id} value={item.id} checked={choice === item.id} disabled={busy} onChange={() => setChoice(item.id)} />
                      <span>{item.statement}</span>
                    </label>
                    <a href={"/?view=memory&source=" + item.source}>{item.title}</a>
                    {when && <small>{when}</small>}
                  </div>
                );
              })}
            </fieldset>
          )}
          <div className="inline">
            <Button
              disabled={busy || (!chosen && (query.isFetching || !!query.error || (query.data?.length ?? 0) < 2 || !query.data?.some((item) => item.id === choice)))}
              onClick={() => void save()}
            >
              {chosen ? "Restore conflict" : "Confirm current decision"}
            </Button>
            {!inline && (
              <Button
                variant="ghost"
                disabled={busy}
                onClick={() => {
                  setReview(false);
                  setError(undefined);
                }}
              >
                Cancel
              </Button>
            )}
          </div>
        </div>
      )}
    </>
  );
}

const projectPanels = [
  { id: "overview", label: "Overview" },
  { id: "work", label: "Work" },
  { id: "timeline", label: "Timeline" },
  { id: "files", label: "Files" },
] as const;
type ProjectPanel = (typeof projectPanels)[number]["id"];
const decisionSentences = typeof Intl.Segmenter === "function" ? new Intl.Segmenter(undefined, { granularity: "sentence" }) : undefined;

function decisionPreview(statement: string) {
  const text = statement.trim();
  const first = decisionSentences?.segment(text).containing(0)?.segment.trim();
  return first && first !== text ? first + " …" : text;
}

function ProjectFilter({ label, value, apply }: { label: string; value: string; apply: (value: string) => void }) {
  const input = useRef<HTMLInputElement>(null);
  return (
    <form
      className="inline project-filter"
      aria-label={label}
      onSubmit={(event) => {
        event.preventDefault();
        apply(String(new FormData(event.currentTarget).get("query") ?? "").trim());
      }}
    >
      <Input ref={input} type="search" name="query" aria-label={label} placeholder={label} defaultValue={value} maxLength={240} />
      <Button type="submit" variant="outline">
        Filter
      </Button>
      {value && (
        <Button
          type="button"
          variant="ghost"
          onClick={() => {
            if (input.current) {
              input.current.value = "";
              input.current.focus();
            }
            apply("");
          }}
        >
          Clear filter
        </Button>
      )}
    </form>
  );
}

export function SourceEvidenceLink({
  source,
  inspect,
  children,
  className,
}: {
  source: string;
  inspect?: (source: string) => void;
  children: ReactNode;
  className?: string;
}) {
  return (
    <a
      className={className}
      href={"/?view=memory&source=" + encodeURIComponent(source)}
      onClick={
        inspect
          ? (event) => {
              if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey || event.button !== 0) return;
              event.preventDefault();
              inspect(source);
            }
          : undefined
      }
    >
      {children}
    </a>
  );
}

export function SourceEvidenceDialog({ source, close, onChanged }: { source: string; close: () => void; onChanged?: () => void }) {
  return (
    <Modal title="Source evidence" close={close}>
      <ImportedConversation source={source} conversation="" onChanged={() => onChanged?.()} />
    </Modal>
  );
}

export function ProjectTimelines({
  open,
  project,
  onProject,
  view,
  onChanged,
  initialPanel = "timeline",
  search,
  ask,
}: {
  open: (id: string) => void;
  project: string;
  onProject: (id: string) => void;
  onChanged?: () => void;
  view: "Graph" | "Timeline";
  initialPanel?: ProjectPanel;
  search?: (project: string) => ReactNode;
  ask?: (project: string, question: string) => void;
}) {
  const client = useQueryClient();
  const [page, setPage] = useState(0),
    [projectPage, setProjectPage] = useState(0);
  const [taskPage, setTaskPage] = useState(0);
  const [timelineView, setTimelineView] = useState("");
  const [entryQuery, setEntryQuery] = useState(""),
    [taskQuery, setTaskQuery] = useState("");
  const [panel, setPanel] = useState(initialPanel);
  const [showGraph, setShowGraph] = useState(false);
  const [choose, setChoose] = useState(false),
    [showExport, setShowExport] = useState(false),
    [showRestore, setShowRestore] = useState(false);
  const [entry, setEntry] = useState("");
  const [evidence, setEvidence] = useState("");
  const [reviewBusy, setReviewBusy] = useState(false),
    [reviewError, setReviewError] = useState<unknown>();
  const projects = useQuery({ queryKey: [...qk.projects, projectPage], queryFn: () => api<Project[]>("projects?offset=" + projectPage * 100) });
  const selected = project || projects.data?.[0]?.id || "";
  const filter = panel === "overview" ? "current-decisions" : panel === "work" ? "agents" : panel === "files" ? "files" : timelineView;
  const taskOffset = panel === "work" ? taskPage * 25 : 0;
  const timeline = useQuery({
    queryKey: [...qk.project, selected, page, filter, taskOffset, entryQuery, taskQuery],
    queryFn: () =>
      api<Timeline>(
        `projects/${selected}?` +
          new URLSearchParams({
            offset: String(page * 50),
            view: filter,
            task_offset: String(taskOffset),
            entry_query: entryQuery,
            task_query: taskQuery,
          }),
      ),
    enabled: !!selected,
  });
  const p = timeline.data;
  const files = useQuery({
    queryKey: [...qk.project, selected, 0, "files"],
    queryFn: () => api<Timeline>("projects/" + selected + "?offset=0&view=files"),
    enabled: !!selected && panel === "work" && view === "Timeline",
  });
  const openTasks = (p?.tasks ?? []).filter((task) => ["open", "in_progress", "waiting", "blocked", "awaiting_review"].includes(task.status));
  const decisions = (p?.events ?? []).filter((event) => event.resolution === "current");
  const context = (p?.related ?? []).filter((item) => item.kind === "person" || item.kind === "repository");
  const taskList = (items: ProjectTask[]) => (
    <ul className="memory-items">
      {items.map((task) => (
        <li key={task.id}>
          <button type="button" className="memory-item" onClick={() => open(task.id)}>
            <span>{task.title}</span>
            <small>
              {pretty(task.status)}
              {task.has_prerequisite && " · Prerequisite pending"}
              {task.due_at && " · Due " + date(task.due_at)}
            </small>
          </button>
        </li>
      ))}
    </ul>
  );
  function showPanel(next: ProjectPanel, nextFilter = "") {
    setPanel(next);
    setTimelineView(nextFilter);
    setPage(0);
    setTaskPage(0);
    setEntryQuery("");
    setTaskQuery("");
    setEntry("");
  }
  function select(id: string) {
    onProject(id);
    setPage(0);
    setTaskPage(0);
    setEntryQuery("");
    setTaskQuery("");
    setChoose(false);
    setEntry("");
  }
  async function reviewContribution(source: string, decision: "approve" | "verify" | "reject") {
    setReviewBusy(true);
    setReviewError(undefined);
    try {
      await api(`agent-contributions/${source}/${decision}`, "POST");
      if (decision === "reject") setEntry("");
      await invalidateContributions(client);
    } catch (e) {
      setReviewError(e);
    } finally {
      setReviewBusy(false);
    }
  }
  return (
    <section id="project-memory" className="stack memory-project" aria-label="Project memory">
      <Problem error={projects.error || timeline.error || reviewError} />
      {(projects.isPending || (selected && timeline.isPending)) && <p role="status">Loading project…</p>}
      {!selected && projects.data?.length === 0 && (
        <div className="stack">
          <p className="muted">No projects have linked evidence yet.</p>
          <div className="inline">
            <Button variant="outline" onClick={() => setShowRestore(true)}>
              Restore snapshot
            </Button>
          </div>
        </div>
      )}
      {selected && (
        <header className="project-title">
          <div className="memory-project-heading">
            <h2>{p?.name ?? projects.data?.find((item) => item.id === selected)?.name ?? "Project"}</h2>
            <Button variant="ghost" aria-expanded={choose} onClick={() => setChoose(!choose)}>
              Change project
            </Button>
          </div>
        </header>
      )}
      {choose && (
        <div className="stack memory-project-picker" aria-label="Choose a project">
          <ul className="memory-items">
            {projects.data?.map((item) => (
              <li key={item.id}>
                <button type="button" className="memory-item" aria-pressed={selected === item.id} onClick={() => select(item.id)}>
                  {item.name}
                </button>
              </li>
            ))}
          </ul>
          {(projectPage > 0 || (projects.data?.length ?? 0) >= 100) && (
            <Pages page={projectPage} size={100} count={projects.data?.length ?? 0} setPage={setProjectPage} />
          )}
        </div>
      )}
      {selected && view === "Timeline" && (
        <div className="tabs memory-views" role="group" aria-label="Project views">
          {projectPanels.map((item) => (
            <Button
              key={item.id}
              variant={panel === item.id ? "outline" : "ghost"}
              aria-pressed={panel === item.id}
              onClick={() => {
                if (panel !== item.id) showPanel(item.id, timelineView);
              }}
            >
              {item.label}
            </Button>
          ))}
        </div>
      )}
      {selected && view === "Timeline" && panel === "timeline" && (
        <>
          <div className="memory-project-heading">
            <label className="field">
              <span>Timeline entries</span>
              <select
                value={timelineView}
                onChange={(event) => {
                  setTimelineView(event.target.value);
                  setPage(0);
                  setEntry("");
                }}
              >
                <option value="">All entries</option>
                <option value="decisions">Decisions</option>
                <option value="current-decisions">Current decisions</option>
                <option value="blockers">Recorded blockers</option>
                <option value="backlog-items">Backlog items</option>
                <option value="sources">Sources</option>
              </select>
            </label>
            <div className="inline">
              <Button variant="ghost" aria-expanded={showExport} onClick={() => setShowExport(!showExport)}>
                Export project memory
              </Button>
              <Button variant="ghost" onClick={() => setShowRestore(true)}>
                Restore snapshot
              </Button>
            </div>
          </div>
          {showExport && (
            <div className="inline">
              <a href={"/api/projects/" + selected + "/export?format=json"}>Download JSON</a>
              <a href={"/api/projects/" + selected + "/export?format=markdown"}>Download Markdown</a>
            </div>
          )}
          {search?.(selected)}
        </>
      )}
      {selected && view === "Timeline" && (panel === "timeline" || panel === "files") && (
        <ProjectFilter
          key={selected + panel}
          label={panel === "timeline" ? "Filter timeline" : "Filter linked sources"}
          value={entryQuery}
          apply={(value) => {
            setEntryQuery(value);
            setPage(0);
            setEntry("");
          }}
        />
      )}
      {selected && view === "Timeline" && panel === "work" && (
        <ProjectFilter
          key={selected}
          label="Filter commitments"
          value={taskQuery}
          apply={(value) => {
            setTaskQuery(value);
            setTaskPage(0);
          }}
        />
      )}
      {p && view === "Graph" && <RelatedEntities key={selected} project={{ id: selected, name: p.name, kind: "project" }} ask={ask} />}
      {showRestore && (
        <RestoreSnapshotModal
          targetProject={selected ? { id: selected, name: p?.name ?? projects.data?.find((item) => item.id === selected)?.name ?? "Project" } : undefined}
          onClose={() => setShowRestore(false)}
          onRestored={(projectId) => select(projectId)}
        />
      )}
      {p && view === "Timeline" && panel === "overview" && (
        <nav className="inline project-jumps" aria-label="Project overview sections">
          <a href="#project-decisions">Current decisions</a>
          <a href="#project-blockers">Blockers</a>
          <a href="#project-next-tasks">Next tasks</a>
        </nav>
      )}
      {p && view === "Timeline" && panel === "overview" && (
        <>
          {p.known_status && (
            <section className="project-status" aria-label="Project status">
              <h3>Status</h3>
              {p.status_source ? (
                <SourceEvidenceLink className="memory-item" source={p.status_source} inspect={setEvidence}>
                  <span>{p.known_status.replace(/^status:\s*/i, "")}</span>
                </SourceEvidenceLink>
              ) : (
                <p>{p.known_status.replace(/^status:\s*/i, "")}</p>
              )}
            </section>
          )}
          <div className="project-summary">
            <section id="project-decisions" tabIndex={-1} aria-label="Current decisions">
              <h3>Current decisions</h3>
              {decisions.length ? (
                <ul className="memory-items">
                  {decisions.slice(0, 2).map((event) => (
                    <li key={event.memory}>
                      <SourceEvidenceLink className="memory-item" source={event.source} inspect={setEvidence}>
                        <span>{decisionPreview(event.statement ?? event.title)}</span>
                      </SourceEvidenceLink>
                    </li>
                  ))}
                </ul>
              ) : (
                <p className="muted">No decisions recorded.</p>
              )}
              <Button variant="ghost" onClick={() => showPanel("timeline", decisions.length > 2 ? "current-decisions" : decisions.length ? "decisions" : "sources")}>
                {decisions.length > 2 ? "View current decisions" : decisions.length ? "Decision history" : "Browse sources"}
              </Button>
            </section>
            <section id="project-blockers" tabIndex={-1} aria-label="Blockers">
              <h3>Blockers</h3>
              {!!p.blocked_tasks?.length && taskList(p.blocked_tasks.slice(0, 2))}
              {!p.blocked_tasks?.length && !p.blockers?.length && <p className="muted">No blockers recorded.</p>}
              {!!p.blockers?.length && (
                <ul className="memory-items">
                  {p.blockers.slice(0, 2).map((item) => (
                    <li key={item.memory}>
                      <SourceEvidenceLink className="memory-item" source={item.source} inspect={setEvidence}>
                        <span>{item.statement.replace(/^blocker:\s*/i, "")}</span>
                      </SourceEvidenceLink>
                    </li>
                  ))}
                </ul>
              )}
              {(p.blockers?.length ?? 0) > 2 && (
                <Button variant="ghost" onClick={() => showPanel("timeline", "blockers")}>
                  View recorded blockers
                </Button>
              )}
              {(p.blocked_tasks?.length ?? 0) > 2 && (
                <Button variant="ghost" onClick={() => showPanel("work")}>
                  View blocked tasks
                </Button>
              )}
            </section>
            <section id="project-next-tasks" tabIndex={-1} aria-label="Next tasks">
              <h3>Next tasks</h3>
              {p.next_tasks?.length ? taskList(p.next_tasks.slice(0, 2)) : <p className="muted">No ready tasks.</p>}
              {!!(p.open_task_count ?? openTasks.length) && (
                <Button variant="ghost" onClick={() => showPanel("work")}>
                  View open commitments
                </Button>
              )}
              {!!p.backlog_items?.length && (
                <Button variant="ghost" onClick={() => showPanel("timeline", "backlog-items")}>
                  View backlog
                </Button>
              )}
            </section>
          </div>
          {ask && (
            <form
              className="project-handoff prompt-handoff"
              onSubmit={(event) => {
                event.preventDefault();
                const question = String(new FormData(event.currentTarget).get("question") ?? "").trim();
                if (question) ask(selected, question);
              }}
            >
              <Input name="question" aria-label={"Ask about " + p.name} placeholder="Ask about this project…" maxLength={3000} required />
              <Button type="submit" aria-label="Continue in Threads">
                ↑
              </Button>
            </form>
          )}
        </>
      )}
      {p && view === "Timeline" && panel !== "overview" && (
        <>
          {panel === "timeline" && (
            <>
              <details className="project-graph-disclosure" open={showGraph} onToggle={(event) => setShowGraph(event.currentTarget.open)}>
                <summary>Explore project graph</summary>
                {showGraph && <RelatedEntities key={selected} project={{ id: selected, name: p.name, kind: "project" }} ask={ask} />}
              </details>
              {timelineView === "" && !entryQuery && !!p.tasks.length && (
                <section>
                  <h3>Commitments</h3>
                  {taskList(p.tasks)}
                </section>
              )}
            </>
          )}
          <div className={panel === "work" ? "project-overview" : "stack"}>
            {panel === "work" && (
              <div className="stack">
                <section className="stack" aria-label="Goals">
                  <h3>Goals</h3>
                  {p.objectives?.length ? (
                    <ul className="project-goals">
                      {p.objectives.map((item) => (
                        <li key={item.source + item.statement}>
                          <p>{item.statement}</p>
                          <SourceEvidenceLink source={item.source} inspect={setEvidence}>
                            View evidence
                          </SourceEvidenceLink>
                        </li>
                      ))}
                    </ul>
                  ) : (
                    <p className="muted">No sourced objectives yet.</p>
                  )}
                </section>
                <section className="stack">
                  <h3>
                    Open commitments <small>· {p.open_task_count ?? openTasks.length}</small>
                  </h3>
                  {openTasks.length ? (
                    ["in_progress", "blocked", "waiting", "awaiting_review", "open"].map((status) => {
                      const tasks = openTasks.filter((task) => task.status === status);
                      return tasks.length ? (
                        <div key={status}>
                          <h4 className="eyebrow">{pretty(status)}</h4>
                          {taskList(tasks)}
                        </div>
                      ) : null;
                    })
                  ) : (
                    <p className="muted">{taskQuery ? "No matching open commitments." : "No open commitments."}</p>
                  )}
                  {(taskPage > 0 || (p.open_task_count ?? 0) > 25) && (
                    <Pages page={taskPage} size={25} count={(p.open_task_count ?? 0) > taskOffset + 25 ? 25 : 0} setPage={setTaskPage} />
                  )}
                </section>
                <ProjectThreads project={selected} />
                {!!p.reported_follow_ups?.length && (
                  <section aria-label="Agent follow-ups">
                    <h3>Agent follow-ups</h3>
                    <ul className="memory-items">
                      {p.reported_follow_ups.map((item) => (
                        <li key={item.source}>
                          <SourceEvidenceLink className="memory-item" source={item.source} inspect={setEvidence}>
                            <span>{item.follow_up}</span>
                            <small>
                              {item.agent_state === "verified" ? "Verified report" : "Agent-reported"} · {memoryAgents[item.agent] ?? "Connected agent"}
                            </small>
                          </SourceEvidenceLink>
                        </li>
                      ))}
                    </ul>
                  </section>
                )}
              </div>
            )}
            <div className={panel === "work" ? "project-aside stack" : "stack"}>
              {panel === "work" && (
                <>
                  <section className="stack">
                    <h3>Repository &amp; files</h3>
                    <Problem error={files.error} />
                    {context
                      .filter((item) => item.kind === "repository")
                      .map((item) => (
                        <a key={item.id} href={"/?view=memory&project=" + item.id + "&panel=overview"}>
                          {item.name}
                        </a>
                      ))}
                    {files.data?.events.slice(0, 5).map((event) => (
                      <SourceEvidenceLink key={event.source} source={event.source} inspect={setEvidence}>
                        {event.title}
                      </SourceEvidenceLink>
                    ))}
                    <Button variant="ghost" onClick={() => showPanel("files")}>
                      View linked sources
                    </Button>
                  </section>
                  {!!p.open_pulls?.length && (
                    <section aria-label="Open pull requests">
                      <h3>Open pull requests</h3>
                      <ul className="memory-items">
                        {p.open_pulls.map((item) => (
                          <li key={item.source}>
                            <SourceEvidenceLink className="memory-item" source={item.source} inspect={setEvidence}>
                              <span>{item.title}</span>
                              <small>Indexed from GitHub{item.occurred_at && " · " + date(item.occurred_at)}</small>
                            </SourceEvidenceLink>
                          </li>
                        ))}
                      </ul>
                    </section>
                  )}
                  <h3>Agent contributions</h3>
                </>
              )}
              {panel === "files" && <h3>Linked sources</h3>}
              {!p.events.length && (
                <p className="muted">
                  {panel === "work"
                    ? "No linked agent contributions."
                    : panel === "files"
                      ? "No linked file or repository records."
                      : "No matching timeline entries on this page."}
                </p>
              )}
              <ul className="memory-items">
                {p.events.map((ev) => {
                  const key = ev.source + (ev.memory ?? "");
                  const agentName = memoryAgents[ev.agent ?? ""] ?? "connected agent";
                  const agentTag =
                    ev.kind === "agent_handoff"
                      ? (ev.agent_state === "verified" ? "Verified agent report" : "Agent report") + " from " + agentName
                      : ev.kind === "agent_decision"
                        ? (ev.agent_state === "approved" ? "Approved decision" : "Proposed decision") + " from " + agentName
                        : "";
                  const details = [
                    agentTag,
                    ev.occurred_at && date(ev.occurred_at, true),
                    filter === "" && ev.fact_type && pretty(ev.fact_type),
                    filter !== "current-decisions" && ev.resolution && (decisionStatus[ev.resolution] ?? pretty(ev.resolution)),
                  ]
                    .filter(Boolean)
                    .join(" · ");
                  const sections = ev.sections;
                  return (
                    <li key={key}>
                      <button type="button" className="memory-item" aria-expanded={entry === key} onClick={() => setEntry(entry === key ? "" : key)}>
                        <span>{["sources", "files", "agents"].includes(filter) ? ev.title : ev.statement || ev.title}</span>
                        {sections?.length ? (
                          <small>
                            {sections.length} {entryQuery ? "matching " : ""}
                            {sections.length === 1 ? "section" : "sections"}
                          </small>
                        ) : (
                          details && <small>{details}</small>
                        )}
                      </button>
                      {entry === key &&
                        (sections?.length ? (
                          <div className="file-sections memory-detail" role="region" aria-label="File sections" tabIndex={0}>
                            <ul className="memory-items">
                              {sections.map((section, index) => (
                                <li key={section.source}>
                                  <SourceEvidenceLink className="memory-item" source={section.source} inspect={setEvidence}>
                                    <strong>
                                      {section.page && "Page " + section.page + " · "}Section {section.section ?? index + 1}
                                    </strong>
                                    {section.excerpt && <span className="muted">{section.excerpt}</span>}
                                  </SourceEvidenceLink>
                                </li>
                              ))}
                            </ul>
                          </div>
                        ) : (
                          <ContributionDetails ev={ev} reviewBusy={reviewBusy} reviewContribution={reviewContribution} inspect={setEvidence}>
                            {["decisions", "current-decisions"].includes(filter) && ev.memory && (ev.resolution === "needs_review" || ev.owner_confirmed) && (
                              <DecisionResolution id={ev.memory} chosen={!!ev.owner_confirmed} onChanged={() => onChanged?.()} />
                            )}
                          </ContributionDetails>
                        ))}
                    </li>
                  );
                })}
              </ul>
              {(page > 0 || p.events.length >= 50) && (
                <Pages
                  page={page}
                  size={50}
                  count={p.events.length}
                  setPage={(next) => {
                    setPage(next);
                    setEntry("");
                  }}
                />
              )}
            </div>
          </div>
        </>
      )}
      {evidence && <SourceEvidenceDialog source={evidence} close={() => setEvidence("")} onChanged={onChanged} />}
    </section>
  );
}

function ProjectThreads({ project }: { project: string }) {
  const threads = useQuery({
    queryKey: [...qk.assistantThreads, project],
    queryFn: () => api<AssistantThread[]>("assistant/threads?project=" + encodeURIComponent(project)),
  });
  return (
    <section aria-label="Project threads">
      <h3>Threads</h3>
      <Problem error={threads.error} />
      {threads.isPending ? (
        <p className="muted">Loading threads…</p>
      ) : threads.data?.length ? (
        <ul className="project-evidence">
          {threads.data.map((item) => (
            <li key={item.id}>
              <a href={"/?view=threads&thread=" + encodeURIComponent(item.id)}>{item.title}</a>
            </li>
          ))}
        </ul>
      ) : (
        <p className="muted">No threads linked to this project yet.</p>
      )}
    </section>
  );
}

type ContributionDecision = "approve" | "verify" | "reject";
type Contribution = Timeline["events"][number] & { project: { id: string; name: string } };
type ContributionPage = { count: number; events: Contribution[] };

export function useAgentContributions(page = 0, project = "", enabled = true) {
  const params = new URLSearchParams({ state: "pending", offset: String(page * 50) });
  if (project) params.set("project", project);
  return useQuery({
    queryKey: [...qk.agentContributions, page, project],
    queryFn: () => api<ContributionPage>("agent-contributions?" + params),
    enabled,
  });
}

function invalidateContributions(client: ReturnType<typeof useQueryClient>) {
  return invalidateMemory(client);
}

function ContributionDetails({
  ev,
  children,
  reviewBusy,
  reviewContribution,
  inspect,
}: {
  ev: Timeline["events"][number];
  children?: ReactNode;
  reviewBusy: boolean;
  reviewContribution?: (source: string, decision: ContributionDecision) => Promise<void>;
  inspect?: (source: string) => void;
}) {
  const canReview =
    (ev.kind === "agent_decision" && ev.agent_state === "proposed") || (ev.kind === "agent_handoff" && ev.agent_state === "agent_reported");
  return (
    <div className="memory-detail stack">
      {ev.handoff?.goal && (
        <p className="preline">
          <strong>Goal</strong>
          <br />
          {ev.handoff.goal}
        </p>
      )}
      <p className="preline">
        {ev.handoff?.summary ?? (ev.kind === "agent_handoff" || ev.kind === "agent_decision" ? ev.body.split("\n").slice(1).join("\n") || ev.body : ev.body)}
      </p>
      {children}
      {!!ev.handoff?.observations?.length && (
        <div>
          <h3>Observations</h3>
          <ul>
            {ev.handoff.observations.map((item, i) => (
              <li key={i}>{item}</li>
            ))}
          </ul>
        </div>
      )}
      {!!ev.handoff?.decisions?.length && (
        <div>
          <h3>Decisions</h3>
          <ul>
            {ev.handoff.decisions.map((item, i) => (
              <li key={i}>{item}</li>
            ))}
          </ul>
        </div>
      )}
      {!!ev.handoff?.blockers?.length && (
        <div>
          <h3>Blockers</h3>
          <ul>
            {ev.handoff.blockers.map((item, i) => (
              <li key={i}>{item}</li>
            ))}
          </ul>
        </div>
      )}
      {!!ev.handoff?.artifacts?.length && (
        <div>
          <h3>Artifacts</h3>
          <ul>
            {ev.handoff.artifacts.map((artifact, i) => (
              <li key={i}>{artifact}</li>
            ))}
          </ul>
        </div>
      )}
      {!!ev.handoff?.tests?.length && (
        <div>
          <h3>Reported checks</h3>
          <ul>
            {ev.handoff.tests.map((check, i) => (
              <li key={i}>{check}</li>
            ))}
          </ul>
        </div>
      )}
      {!!ev.handoff?.refs?.length && (
        <div>
          <h3>References</h3>
          <ul>
            {ev.handoff.refs.map((ref, i) => (
              <li key={i}>{ref}</li>
            ))}
          </ul>
        </div>
      )}
      {ev.handoff?.remaining && (
        <p className="preline">
          <strong>Remaining work</strong>
          <br />
          {ev.handoff.remaining}
        </p>
      )}
      {ev.handoff?.next_action && (
        <p className="preline">
          <strong>Next action</strong>
          <br />
          {ev.handoff.next_action}
        </p>
      )}
      {canReview && reviewContribution && (
        <div className="inline">
          <Button variant="outline" disabled={reviewBusy} onClick={() => void reviewContribution(ev.source, ev.kind === "agent_decision" ? "approve" : "verify")}>
            {ev.kind === "agent_decision" ? "Approve decision" : "Verify handoff"}
          </Button>
          <Button variant="ghost" disabled={reviewBusy} onClick={() => void reviewContribution(ev.source, "reject")}>
            Reject
          </Button>
        </div>
      )}
      <div className="inline">
        <SourceEvidenceLink source={ev.source} inspect={inspect}>
          View evidence
        </SourceEvidenceLink>
        {safeLink(ev.url) && !ev.url.startsWith("/") && (
          <a href={safeLink(ev.url)} target="_blank" rel="noreferrer">
            Open original
          </a>
        )}
      </div>
    </div>
  );
}

export function AgentMemoryPanel({ project, setProject }: { project: string; setProject: (id: string) => void }) {
  const [page, setPage] = useState(0);
  const [reviewBusy, setReviewBusy] = useState(false);
  const [reviewError, setReviewError] = useState<unknown>();
  const client = useQueryClient();
  const pending = useAgentContributions(page, project);
  const count = pending.data?.count;
  useEffect(() => {
    if (count !== undefined && page * 50 >= count && page > 0) setPage(Math.max(0, Math.ceil(count / 50) - 1));
  }, [count, page]);
  async function reviewContribution(source: string, decision: ContributionDecision) {
    setReviewBusy(true);
    setReviewError(undefined);
    try {
      await api(`agent-contributions/${source}/${decision}`, "POST");
      await invalidateContributions(client);
    } catch (e) {
      setReviewError(e);
    } finally {
      setReviewBusy(false);
    }
  }
  const scopes = useQuery({
    queryKey: qk.agentGrants,
    queryFn: () => api<{ agent: string; project: string | null; expires_at: string }[]>("agent-grants"),
  });
  const projects = useQuery({ queryKey: [...qk.projects, 0], queryFn: () => api<Project[]>("projects?offset=0") });
  const active = scopes.data?.filter((grant) => !grant.expires_at || new Date(grant.expires_at).getTime() > Date.now());
  return (
    <div className="project-overview" aria-label="Agent memory">
      <div className="stack">
        <p className="muted">Review what connected agents contributed and see when they retrieved context.</p>
        <section className="stack" aria-label="Contribution review">
          <div className="memory-project-heading">
            <h2>Pending contributions</h2>
            <label className="field">
              <span>Project</span>
              <select
                aria-label="Project"
                value={project}
                onChange={(event) => {
                  setProject(event.target.value);
                  setPage(0);
                }}
              >
                <option value="">All projects</option>
                {projects.data?.map((item) => (
                  <option key={item.id} value={item.id}>
                    {item.name}
                  </option>
                ))}
              </select>
            </label>
          </div>
          <Problem error={pending.error || reviewError} />
          {pending.isPending && <p role="status">Loading contributions…</p>}
          {count === 0 && <p className="muted">No pending contributions.</p>}
          <ul className="memory-items">
            {pending.data?.events.map((ev) => (
              <li key={ev.source}>
                <div className="memory-item">
                  <strong>{ev.title}</strong>
                  <small>
                    {ev.kind === "agent_decision" ? "Proposed decision" : "Agent report"} from {memoryAgents[ev.agent ?? ""] ?? "connected agent"} ·{" "}
                    {date(ev.occurred_at, true)}
                  </small>
                  <a href={"/?view=memory&panel=overview&project=" + encodeURIComponent(ev.project.id) + "#project-memory"}>{ev.project.name}</a>
                </div>
                <ContributionDetails ev={ev} reviewBusy={reviewBusy} reviewContribution={reviewContribution} />
              </li>
            ))}
          </ul>
          {(page > 0 || (count ?? 0) > 50) && <Pages page={page} size={50} count={(count ?? 0) - (page + 1) * 50 > 0 ? 50 : 0} setPage={setPage} />}
        </section>
        <RetrievalLog expanded />
      </div>
      <aside className="project-aside stack" aria-label="Agent access">
        <h3>Connected agents</h3>
        <Problem error={scopes.error} />
        {scopes.isPending && <p role="status">Loading access…</p>}
        {active?.length === 0 && <p className="muted">No active agent grants.</p>}
        {!!active?.length && (
          <ul className="memory-items">
            {active.map((grant) => (
              <li key={grant.agent + "|" + grant.project}>
                <div className="memory-item">
                  {memoryAgents[grant.agent] ?? pretty(grant.agent)}
                  <p className="muted">Reads project context and contributes reports for review. Personal sources are outside this grant.</p>
                  <small>
                    {grant.project ? (projects.data?.find((item) => item.id === grant.project)?.name ?? "Project-only access") : "Workspace access"}
                    {grant.expires_at ? " · Expires " + date(grant.expires_at) : ""}
                  </small>
                </div>
              </li>
            ))}
          </ul>
        )}
        <a href="/?view=settings#connections">Manage agent access</a>
      </aside>
    </div>
  );
}
