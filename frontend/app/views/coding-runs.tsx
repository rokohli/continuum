"use client";

import { useState, type FormEvent } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Code2, Sparkles } from "lucide-react";
import { Choices } from "../../components/choices";
import { Modal } from "../../components/modal";
import { Button, Input, Textarea } from "../../components/ui";
import { api, date, pretty, runState, statuses, tools, type Action, type Run } from "../api";
import { Badge, Empty, ErrorLine, Field, codingProviders, errorText } from "../components/shared";
import { qk } from "../query-keys";
import { generatedActionFields } from "../tool-specs.generated";
import { macLauncher } from "./agent-connections";

type Preview = { tool: string; payload: Action; connection: string; sourceHash: string; description: string; demo: boolean };
const actionFields: Record<string, [keyof Action, string, boolean?][]> = generatedActionFields;

export function DraftSheet({
  task,
  tool,
  parentRun,
  openConnections,
  close,
  created,
}: {
  task?: string;
  tool?: string;
  parentRun?: string;
  openConnections: () => void;
  close: () => void;
  created: (id: string) => void;
}) {
  const [selected, setSelected] = useState(tool ?? "email.draft"),
    [error, setError] = useState(""),
    [busy, setBusy] = useState(false);
  const auto = !!task && !tool;
  const preview = useQuery({
    queryKey: ["preview", task, parentRun, auto ? "auto" : selected],
    queryFn: () => api<Preview>("runs", "POST", { task, parentRun, tool: auto ? "" : selected, preview: true, payload: {} }),
  });
  const actual = preview.data?.tool ?? selected;
  async function submit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    if (!preview.data) return;
    const data = new FormData(e.currentTarget);
    const payload = { ...preview.data.payload };
    for (const [field] of actionFields[actual]) {
      const value = String(data.get(field) ?? "");
      if (field === "attendees" && actual === "calendar.update" && !value.trim() && !preview.data.payload.attendees?.length) {
        delete payload.attendees;
        continue;
      }
      Object.assign(payload, { [field]: field === "attendees" ? value.split(",").map((s) => s.trim()).filter(Boolean) : value });
    }
    setBusy(true);
    setError("");
    try {
      const out = await api<{ id: string }>("runs", "POST", {
        task,
        parentRun,
        tool: actual,
        connection: preview.data.connection,
        sourceHash: preview.data.sourceHash,
        payload,
      });
      created(out.id);
    } catch (e) {
      setError(errorText(e));
    } finally {
      setBusy(false);
    }
  }
  return (
    <Modal title="Prepare an action" close={close}>
      <div className="stack">
        {!task && !tool && (
          <Choices
            label="Action type"
            value={selected}
            onChange={setSelected}
            options={Object.entries(tools).filter(([key]) => key !== "task.update" && (key !== "coding.apply" || !!parentRun))}
          />
        )}
        <ErrorLine error={preview.error || error} />
        {/^(?:Connect |Connection unavailable|Authorize |Select the (?:calendar|repository))/.test(error || preview.error?.message || "") && (
          <Button variant="outline" onClick={openConnections}>
            Open Connections
          </Button>
        )}
        {preview.isPending && <p>Preparing source context…</p>}
        {preview.data && (
          <form key={actual} className="stack" onSubmit={submit}>
            <div className="inline">
              <span className="pill">{preview.data.description}</span>
              {preview.data.demo && <span className="pill demo-pill">Simulation</span>}
            </div>
            {actionFields[actual].map(([field, label, long]) => {
              const raw = preview.data.payload[field];
              const value = Array.isArray(raw) ? raw.join(", ") : String(raw ?? "");
              if ((field === "repository" && parentRun) || (actual === "coding.apply" && ["base", "sourceRunId", "artifactDigest"].includes(field)))
                return (
                  <Field label={label} key={field}>
                    <Input name={field} defaultValue={value} readOnly />
                  </Field>
                );
              if (field === "status" && actual === "github.issue.update")
                return (
                  <Choices
                    key={field}
                    label={label}
                    name={field}
                    defaultValue={value}
                    options={[
                      ["", "Unchanged"],
                      ["open", "Open"],
                      ["closed", "Closed"],
                    ]}
                  />
                );
              if (field === "status")
                return (
                  <Choices
                    key={field}
                    label={label}
                    name={field}
                    defaultValue={value}
                    options={statuses.filter((status) => status !== "suggested").map((status) => [status, pretty(status)])}
                  />
                );
              if (field === "agent")
                return (
                  <Choices
                    key={field}
                    label={label}
                    name={field}
                    defaultValue={value || "codex"}
                    options={[
                      ["auto", "Automatic with approved fallback"],
                      ...Object.entries(codingProviders).map(([id, name]) => [id, name + (id === "grok" || id === "antigravity" ? " (experimental)" : "")] as const),
                    ]}
                  />
                );
              if (field === "intent")
                return (
                  <Choices
                    key={field}
                    label={label}
                    name={field}
                    defaultValue={value || "triage"}
                    disabled={!!task}
                    options={[
                      ["coding", "Coding"],
                      ["review", "Review"],
                      ["triage", "Triage"],
                    ]}
                  />
                );
              return (
                <Field label={label} key={field}>
                  {long ? <Textarea name={field} defaultValue={value} rows={5} /> : <Input name={field} defaultValue={value} />}
                </Field>
              );
            })}
            <Button type="submit" disabled={busy}>
              {busy ? "Saving proposal…" : "Request approval"}
            </Button>
          </form>
        )}
      </div>
    </Modal>
  );
}

export function Runs({ coding, open, openWorkflow }: { coding: boolean; open: (id: string) => void; openWorkflow: (id: string) => void }) {
  const client = useQueryClient();
  const [repoBusy, setRepoBusy] = useState(false);
  const [repoError, setRepoError] = useState("");
  const workflows = useQuery({
    queryKey: qk.workflows,
    queryFn: () => api<{ id: string; goal: string; completion?: string; state: string }[]>("workflows"),
    enabled: coding,
    refetchInterval: 3000,
  });
  const plans = workflows.data?.filter((workflow) => workflow.completion === "coding_reports") ?? [];
  const q = useQuery({ queryKey: qk.runs, queryFn: () => api<Run[]>("runs"), refetchInterval: 3000 });
  const info = useQuery({
    queryKey: qk.coding,
    queryFn: () =>
      api<{
        enabled: boolean;
        available: boolean;
        updatedAt?: string;
        repositories: string[];
        providers: { agent: keyof typeof codingProviders; model: string; intents: string[]; experimental?: boolean }[];
      }>("coding"),
    enabled: coding,
    refetchInterval: 15000,
  });
  const list = (q.data ?? []).filter((r) => (r.tool === "coding.run" || r.tool === "coding.apply") === coding);
  async function addRepo() {
    setRepoBusy(true);
    setRepoError("");
    try {
      const res = await macLauncher<{ cancelled?: boolean; repository?: string }>("pick-repo", {}, 120000);
      if (!res.cancelled) await client.invalidateQueries({ queryKey: qk.coding });
    } catch (e) {
      setRepoError(errorText(e));
    } finally {
      setRepoBusy(false);
    }
  }
  async function removeRepo(repository: string) {
    setRepoBusy(true);
    setRepoError("");
    try {
      await macLauncher("remove-repo", { repository });
      await client.invalidateQueries({ queryKey: qk.coding });
    } catch (e) {
      setRepoError(errorText(e));
    } finally {
      setRepoBusy(false);
    }
  }
  return (
    <>
      {coding && (
        <section className="flat-section coding-info">
          <div className="stack">
            <div className="flat-section-head">
              <div>
                <h2>Repository access</h2>
                <p>
                  {info.data?.enabled
                    ? info.data.repositories.length
                      ? "Repositories registered with your local runner:"
                      : "No repositories registered yet."
                    : "Live coding is unavailable. Try a sample GitHub task in the demo workspace."}
                </p>
              </div>
              {info.data?.enabled && (
                <Button variant="outline" disabled={repoBusy} onClick={() => void addRepo()}>
                  {repoBusy ? "Adding…" : "Add repository…"}
                </Button>
              )}
            </div>
            <ErrorLine error={repoError} />
            {info.data?.enabled && !!info.data.repositories.length && (
              <ul className="history">
                {info.data.repositories.map((repo) => (
                  <li key={repo}>
                    <code>{repo}</code>
                    <Button variant="ghost" disabled={repoBusy} onClick={() => void removeRepo(repo)}>
                      Remove
                    </Button>
                  </li>
                ))}
              </ul>
            )}
          </div>
        </section>
      )}
      {coding && info.data?.enabled && (
        <section className="flat-section settings-form stack">
          <div className="flat-section-head">
            <div>
              <h2>Autonomous coding runner</h2>
              <p className="muted">
                Runs tasks in an isolated scratch workspace using your local Codex or Claude Code CLI (no API keys required) and records handoffs back
                into shared memory.
              </p>
            </div>
            <Badge state={info.data.available ? "connected" : "paused"} />
          </div>
          {!info.data.available ? (
            <div className="stack">
              <p>The background runner is offline. Start it once as a background service (no open terminal needed):</p>
              <code>node runner/host.mjs install</code>
              <p className="muted">
                Or run <code>node runner/host.mjs</code> in the foreground, and check status with <code>node runner/host.mjs status</code>.
              </p>
            </div>
          ) : info.data.providers?.length ? (
            <div className="stack">
              {info.data.updatedAt && <p className="muted">Last heartbeat {date(info.data.updatedAt, true)}</p>}
              <ul>
                {info.data.providers.map((item) => (
                  <li key={item.agent}>
                    {codingProviders[item.agent]} · <code>{item.model === "cli-default" ? "Local CLI default" : item.model}</code>
                    {item.experimental && " · Experimental"}
                  </li>
                ))}
              </ul>
            </div>
          ) : (
            <p>The runner is active, but no local CLI or provider configuration is ready.</p>
          )}
        </section>
      )}
      {(!!plans.length || workflows.error) && (
        <section className="flat-section">
          <div className="flat-section-head">
            <h2>Coding workflows</h2>
          </div>
          <ErrorLine error={workflows.error} />
          <ul className="task-list">
            {plans.map((plan) => (
              <li key={plan.id}>
                <button className="task-row" onClick={() => openWorkflow(plan.id)}>
                  <strong>{plan.goal}</strong>
                  <Badge state={plan.state} />
                  <span className="row-action-label">View</span>
                </button>
              </li>
            ))}
          </ul>
        </section>
      )}
      <section className="flat-section">
        <div className="flat-section-head">
          <div>
            <h2>{coding ? "Run history" : "Execution history"}</h2>
          </div>
        </div>
        <ErrorLine error={q.error} />
        {list.length ? (
          <ul className="task-list">
            {list.map((r) => (
              <li key={r.id}>
                <button className="task-row" onClick={() => open(r.id)}>
                  <span className="tile source-tile">{coding ? <Code2 size={17} /> : <Sparkles size={17} />}</span>
                  <span className="task-name">
                    <strong>{r.payload.subject || r.payload.title || r.payload.repository || tools[r.tool]}</strong>
                    <small>
                      {tools[r.tool]} · {date(r.created_at, true)}
                      {r.provider === "demo" ? " · Demo" : ""}
                    </small>
                  </span>
                  <Badge state={runState(r)} />
                  <span className="row-action-label">View</span>
                </button>
              </li>
            ))}
          </ul>
        ) : (
          <Empty title={q.isPending ? "Loading runs…" : "No runs yet"} text="Prepare an action from a task or start from this view." />
        )}
      </section>
    </>
  );
}
