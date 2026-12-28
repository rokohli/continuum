"use client";

import { useState, type FormEvent } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Check, ChevronRight, ExternalLink, Sparkles } from "lucide-react";
import { Modal } from "../../components/modal";
import { Button, Input, Textarea } from "../../components/ui";
import { api, date, kinds, pretty, safeLink, statuses, type Source, type Task, type TaskDetail } from "../api";
import { Badge, Empty, ErrorLine, Field, Pagination, SourceIcon, errorText, providerNames, type Notify } from "../components/shared";
import { invalidateTasks, qk } from "../query-keys";
import { SourceEvidenceDialog, SourceEvidenceLink } from "./project-workspace";

export function TaskRows({ tasks, open }: { tasks: Task[]; open: (id: string) => void }) {
  if (!tasks.length) return <Empty title="No tasks here" text="New work and suggested commitments appear here." />;
  return (
    <ul className="task-list">
      {tasks.map((t) => (
        <li key={t.id}>
          <button className="task-row" onClick={() => open(t.id)}>
            <span className="tile neutral">
              <SourceIcon provider={t.origin} />
            </span>
            <span className="task-name">
              <strong>{t.title}</strong>
              <small>
                {t.project || providerNames[t.origin] || pretty(t.origin)}
                {t.due_at ? " · Due " + date(t.due_at) : ""}
              </small>
            </span>
            <Badge state={t.status} />
            <ChevronRight size={16} className="row-chevron" />
          </button>
        </li>
      ))}
    </ul>
  );
}

export function Loops({ open }: { open: (id: string) => void }) {
  const [status, setStatus] = useState(""),
    [origin, setOrigin] = useState(""),
    [project, setProject] = useState(""),
    [kind, setKind] = useState(""),
    [priority, setPriority] = useState(""),
    [soon, setSoon] = useState(false),
    [page, setPage] = useState(0);
  const [filters, setFilters] = useState(false);
  const q = new URLSearchParams({ status, origin, project, kind, priority, soon: String(soon), offset: String(50 * page) });
  const tasks = useQuery({ queryKey: [...qk.tasks, q.toString()], queryFn: () => api<Task[]>("tasks?" + q), refetchInterval: 5000 });
  const filtered = !!(status || origin || project || kind || priority || soon);
  return (
    <section className="stack">
      <div>
        <Button variant="ghost" aria-expanded={filters} aria-controls="task-filters" onClick={() => setFilters(!filters)}>
          {filters ? "Hide filters" : filtered ? "Filters applied" : "Filter tasks"}
        </Button>
      </div>
      <div className="filters" id="task-filters" hidden={!filters}>
        <select
          aria-label="Status"
          value={status}
          onChange={(e) => {
            setStatus(e.target.value);
            setPage(0);
          }}
        >
          <option value="">All statuses</option>
          {["historical_candidate", ...statuses].map((s) => (
            <option key={s} value={s}>
              {pretty(s)}
            </option>
          ))}
        </select>
        <select
          aria-label="Source"
          value={origin}
          onChange={(e) => {
            setOrigin(e.target.value);
            setPage(0);
          }}
        >
          <option value="">All sources</option>
          {Object.entries(providerNames).map(([k, v]) => (
            <option key={k} value={k}>
              {v}
            </option>
          ))}
        </select>
        <select
          aria-label="Task type"
          value={kind}
          onChange={(e) => {
            setKind(e.target.value);
            setPage(0);
          }}
        >
          <option value="">All types</option>
          {kinds.map((k) => (
            <option key={k} value={k}>
              {pretty(k)}
            </option>
          ))}
        </select>
        <select
          aria-label="Priority"
          value={priority}
          onChange={(e) => {
            setPriority(e.target.value);
            setPage(0);
          }}
        >
          <option value="">Any priority</option>
          <option value="1">High</option>
          <option value="2">Normal</option>
          <option value="3">Low</option>
        </select>
        <Input
          aria-label="Project"
          placeholder="Filter project"
          value={project}
          onChange={(e) => {
            setProject(e.target.value);
            setPage(0);
          }}
        />
        <label className="check">
          <input
            type="checkbox"
            checked={soon}
            onChange={(e) => {
              setSoon(e.target.checked);
              setPage(0);
            }}
          />{" "}
          Due in 7 days
        </label>
      </div>
      <ErrorLine error={tasks.error} />
      {tasks.isPending ? <p className="loading">Loading tasks…</p> : <TaskRows tasks={tasks.data ?? []} open={open} />}
      {(page > 0 || tasks.data?.length === 50) && (
        <Pagination className="panel-footer" showPageNumber={false} page={page} size={50} count={tasks.data?.length ?? 0} setPage={setPage} />
      )}
    </section>
  );
}

export function TaskEditor({ task, initialTitle, close, notify }: { task?: Task; initialTitle?: string; close: () => void; notify: Notify }) {
  const client = useQueryClient();
  const [error, setError] = useState(""),
    [busy, setBusy] = useState(false);
  async function submit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    const form = new FormData(e.currentTarget);
    const due = String(form.get("due") || "");
    setError("");
    setBusy(true);
    try {
      await api(task ? "tasks/" + task.id : "tasks", task ? "PATCH" : "POST", {
        title: form.get("title"),
        description: form.get("description"),
        project: form.get("project"),
        kind: form.get("kind"),
        priority: Number(form.get("priority")),
        dueAt: due ? new Date(due).toISOString() : null,
      });
      await invalidateTasks(client, task?.id);
      notify(task ? "Task updated" : "Task created");
      close();
    } catch (e) {
      setError(errorText(e));
    } finally {
      setBusy(false);
    }
  }
  return (
    <Modal title={task ? "Edit task" : "New task"} close={close}>
      <form className="stack" onSubmit={submit}>
        <Field label="Title">
          <Input name="title" maxLength={240} defaultValue={task?.title ?? initialTitle} required />
        </Field>
        <Field label="Description">
          <Textarea name="description" maxLength={12000} defaultValue={task?.description} />
        </Field>
        <div className="form-grid">
          <Field label="Project">
            <Input name="project" defaultValue={task?.project} />
          </Field>
          <Field label="Type">
            <select name="kind" defaultValue={task?.kind || ""}>
              {!task && <option value="">Detect from task</option>}
              {kinds.map((k) => (
                <option value={k} key={k}>
                  {pretty(k)}
                </option>
              ))}
            </select>
          </Field>
          <Field label="Priority">
            <select name="priority" defaultValue={task?.priority || 2}>
              <option value="1">High</option>
              <option value="2">Normal</option>
              <option value="3">Low</option>
            </select>
          </Field>
          <Field label="Due date">
            <Input name="due" type="date" defaultValue={task?.due_at?.slice(0, 10)} />
          </Field>
        </div>
        <ErrorLine error={error} />
        <Button type="submit" disabled={busy}>
          {busy ? "Saving…" : "Save task"}
        </Button>
      </form>
    </Modal>
  );
}

export function TaskSheet({
  id,
  close,
  plan,
  workflow,
  openWorkflow,
  notify,
}: {
  id: string;
  close: () => void;
  plan: (tool?: string) => void;
  workflow: () => void;
  openWorkflow: (id: string) => void;
  notify: Notify;
}) {
  const [edit, setEdit] = useState(false),
    [dependencyEdit, setDependencyEdit] = useState(false),
    [error, setError] = useState(""),
    [busy, setBusy] = useState(false);
  const [evidence, setEvidence] = useState("");
  const client = useQueryClient();
  const q = useQuery({ queryKey: qk.task(id), queryFn: () => api<TaskDetail>("tasks/" + id) });
  const t = q.data;
  async function change(status: string) {
    setBusy(true);
    try {
      await api("tasks/" + id, "PATCH", { status });
      await invalidateTasks(client, id);
      notify("Task moved to " + pretty(status).toLowerCase());
    } catch (e) {
      setError(errorText(e));
    } finally {
      setBusy(false);
    }
  }
  if (edit && t) return <TaskEditor task={t} close={() => setEdit(false)} notify={notify} />;
  if (dependencyEdit && t) return <DependencyEditor task={t} close={() => setDependencyEdit(false)} notify={notify} />;
  return (
    <>
      <Modal title={t?.title ?? "Task details"} close={close}>
        <ErrorLine error={error || q.error} />
        {q.isPending && <p>Loading task…</p>}
        {t && (
          <div className="stack">
            <div className="inline">
              <Badge state={t.status} />
              <span>{pretty(t.kind)}</span>
              {t.due_at && <span>Due {date(t.due_at)}</span>}
            </div>
            {t.description && <p className="preline">{t.description}</p>}
            <div className="inline">
              {t.status === "historical_candidate" && (
                <Button disabled={busy} onClick={() => change("open")}>
                  Promote to open task
                </Button>
              )}
              {t.status === "suggested" && (
                <Button disabled={busy} onClick={() => change("open")}>
                  <Check size={16} /> Confirm
                </Button>
              )}
              <Button variant="outline" onClick={() => setEdit(true)}>
                Edit
              </Button>
              <Button
                variant="outline"
                disabled={t.status === "historical_candidate"}
                onClick={() => plan(["coding", "triage", "review"].includes(t.kind) ? "coding.run" : undefined)}
              >
                <Sparkles size={15} /> Prepare action
              </Button>
              {t.origin !== "demo" && ["open", "in_progress", "waiting", "awaiting_review"].includes(t.status) && (
                <Button variant="outline" onClick={workflow}>
                  Prepare workflow
                </Button>
              )}
              {t.origin === "files" && (
                <Button variant="outline" onClick={() => plan("email.draft")}>
                  Prepare Gmail draft
                </Button>
              )}
              <select aria-label="Change task status" disabled={busy} value={t.status} onChange={(e) => change(e.target.value)}>
                {(t.status === "historical_candidate" ? ["historical_candidate", "open", "dismissed"] : statuses).map((s) => (
                  <option value={s} key={s}>
                    {s === "open" && t.status === "historical_candidate" ? "Promote to open task" : pretty(s)}
                  </option>
                ))}
              </select>
            </div>
            <div>
              <h3>Source evidence</h3>
              {t.evidence.length ? <Sources sources={t.evidence} inspect={setEvidence} /> : <p className="muted">No imported evidence for this task.</p>}
            </div>
            {!!t.review_evidence?.length && (
              <div>
                <h3>Later related evidence</h3>
                <Sources sources={t.review_evidence} inspect={setEvidence} />
              </div>
            )}
            {!!t.related?.length && (
              <div>
                <h3>Related tasks</h3>
                <ul className="history">
                  {t.related.map((item) => (
                    <li key={item.id}>
                      <span>{item.title}</span>
                      <small>
                        {pretty(item.status)} · {pretty(item.origin)}
                      </small>
                    </li>
                  ))}
                </ul>
              </div>
            )}
            <details open={t.dependencies.length > 0 || undefined}>
              <summary>Prerequisites</summary>
              {t.dependencies.length ? (
                <ul className="history">
                  {t.dependencies.map((d) => (
                    <li key={d.id}>
                      <span>{d.title}</span>
                      <Badge state={d.status} />
                    </li>
                  ))}
                </ul>
              ) : (
                <p className="muted">No prerequisites.</p>
              )}
              <Button variant="ghost" onClick={() => setDependencyEdit(true)}>
                Edit prerequisites
              </Button>
            </details>
            {!!t.workflows?.length && (
              <div>
                <h3>Related actions</h3>
                <ul className="history">
                  {t.workflows.map((item) => (
                    <li key={item.id}>
                      <Button variant="ghost" onClick={() => openWorkflow(item.id)}>
                        {item.goal}
                      </Button>
                      <Badge state={item.state} />
                    </li>
                  ))}
                </ul>
              </div>
            )}
            <details>
              <summary>Task history</summary>
              <ul className="history">
                {t.history.map((h) => (
                  <li key={h.id}>
                    <span>
                      {pretty(h.status)} · {h.reason}
                    </span>
                    <small>{date(h.created_at, true)}</small>
                  </li>
                ))}
              </ul>
            </details>
          </div>
        )}
      </Modal>
      {evidence && <SourceEvidenceDialog source={evidence} close={() => setEvidence("")} />}
    </>
  );
}

function DependencyEditor({ task, close, notify }: { task: TaskDetail; close: () => void; notify: Notify }) {
  const [selected, setSelected] = useState(task.dependencies.map((d) => d.id));
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const q = useQuery({ queryKey: [...qk.tasks, "prerequisites"], queryFn: () => api<Task[]>("tasks") });
  const client = useQueryClient();
  const candidates = Array.from(new Map([...task.dependencies, ...(q.data ?? [])].filter((d) => d.id !== task.id).map((d) => [d.id, d])).values());
  return (
    <Modal title="Edit prerequisites" close={close}>
      <form
        className="stack"
        onSubmit={async (e) => {
          e.preventDefault();
          setBusy(true);
          try {
            await api("tasks/" + task.id + "/dependencies", "PUT", { dependencies: selected });
            await invalidateTasks(client, task.id);
            notify("Prerequisites saved");
            close();
          } catch (error) {
            setError(errorText(error));
          } finally {
            setBusy(false);
          }
        }}
      >
        <ErrorLine error={error || q.error} />
        {candidates.map((d) => (
          <label className="check" key={d.id}>
            <input
              type="checkbox"
              checked={selected.includes(d.id)}
              onChange={(e) => setSelected(e.target.checked ? [...selected, d.id] : selected.filter((id) => id !== d.id))}
            />
            {d.title}
          </label>
        ))}
        {!q.isPending && !candidates.length && <p className="muted">Create another task to add a prerequisite.</p>}
        <Button type="submit" disabled={busy || q.isPending}>
          Save prerequisites
        </Button>
      </form>
    </Modal>
  );
}

function Sources({ sources, numbered = false, inspect }: { sources: Source[]; numbered?: boolean; inspect?: (source: string) => void }) {
  return (
    <ul className="source-list">
      {sources.map((s, i) => (
        <li key={s.id}>
          <div>
            <span className="tile neutral">
              <SourceIcon provider={s.provider ?? s.kind} />
            </span>
            <strong>
              {numbered ? "[" + (i + 1) + "] " : ""}
              {inspect ? (
                <SourceEvidenceLink source={s.id} inspect={inspect}>
                  {s.title}
                </SourceEvidenceLink>
              ) : (
                s.title
              )}
            </strong>
            {safeLink(s.url) && (
              <a href={safeLink(s.url)} target="_blank" rel="noreferrer" aria-label={"Open source " + s.title}>
                <ExternalLink size={15} />
              </a>
            )}
          </div>
          {numbered && s.evidence?.length ? (
            s.evidence.map((span, index) => (
              <p className="preline" key={index}>
                {span.text}
              </p>
            ))
          ) : (
            <p className="preline">{s.body}</p>
          )}
          <small>
            {s.provider && providerNames[s.provider] + " · "}
            {date(s.occurred_at, true)}
          </small>
        </li>
      ))}
    </ul>
  );
}
