"use client";

import { useEffect, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Choices, Disclosure } from "../../components/choices";
import { Button, Input } from "../../components/ui";
import { api, date } from "../api";
import { Pages, Problem, memoryAgents } from "../components/shared";
import { useAppNavigation } from "../navigation";
import { qk } from "../query-keys";
import type { Project, Timeline } from "./project-workspace";

function formatRetrievalEvent(event: string): string {
  if (event.includes(" (project)")) return "Project-only read";
  if (event.includes(" (all-projects)")) return "Workspace read";
  return event;
}

export function RetrievalLog({ expanded = false }: { expanded?: boolean }) {
  const [open, setOpen] = useState(expanded);
  const [selected, setSelected] = useState<number>();
  const audit = useQuery({ queryKey: qk.audit, queryFn: () => api<{ id: number; event: string; created_at: string }[]>("audit"), enabled: open });
  const reads = audit.data?.flatMap((row) => {
    const agent = Object.values(memoryAgents).find((name) => row.event.startsWith(name + " read "));
    return agent ? [{ ...row, agent }] : [];
  });
  return (
    <section className="stack flat-section" aria-label="Coding agent retrieval log">
      {expanded ? (
        <h3>Coding agent retrieval log</h3>
      ) : (
        <Button variant="ghost" aria-expanded={open} onClick={() => setOpen(!open)}>
          Coding agent retrieval log
        </Button>
      )}
      {open && (
        <>
          <Problem error={audit.error} />
          {audit.isPending && <p role="status">Loading retrievals…</p>}
          {reads?.length === 0 && <p>No recent agent retrievals.</p>}
          {!!reads?.length && (
            <ul className="retrieval-entries">
              {reads.map((row) => (
                <li key={row.id}>
                  <div className="activity-row-main">
                    <span>
                      <time dateTime={row.created_at}>{date(row.created_at, true)}</time> · {row.agent} ·{" "}
                      <span>{formatRetrievalEvent(row.event.replace(row.agent + " ", ""))}</span>
                    </span>
                    <Button variant="ghost" aria-expanded={selected === row.id} onClick={() => setSelected(selected === row.id ? undefined : row.id)}>
                      Inspect
                    </Button>
                  </div>
                  {selected === row.id && <small>{row.event}</small>}
                </li>
              ))}
            </ul>
          )}
        </>
      )}
    </section>
  );
}

export function AgentSessions({ project }: { project: string }) {
  const [open, setOpen] = useState(false),
    [page, setPage] = useState(0);
  const timeline = useQuery({
    queryKey: [...qk.projectAgentSessions, project, page],
    queryFn: () => api<Timeline>(`projects/${project}?view=sources&offset=${page * 50}`),
    enabled: open,
  });
  const events = timeline.data?.events ?? [];
  const sessions = events.filter((event) => event.agent_session);
  return (
    <Disclosure label="Agent contribution details" onOpenChange={setOpen}>
      <Problem error={timeline.error} />
      {open && timeline.isPending && <p role="status">Loading agent contributions…</p>}
      {timeline.data && !sessions.length && <p className="muted">No agent sessions on this page.</p>}
      <ul className="history">
        {sessions.map((event) => (
          <li key={event.source}>
            <a className="preline" href={"/?view=memory&source=" + event.source}>
              {event.title}
            </a>
            <small>{event.agent_session}</small>
          </li>
        ))}
      </ul>
      {(page > 0 || events.length >= 50) && <Pages page={page} size={50} count={events.length} setPage={setPage} />}
    </Disclosure>
  );
}

export async function macLauncher<T>(path: string, body: unknown, timeoutMs = 8000): Promise<T> {
  let response: Response;
  try {
    response = await fetch("http://127.0.0.1:8319/" + path, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body),
      signal: AbortSignal.timeout(timeoutMs),
    });
  } catch {
    throw new Error("The local Mac helper isn’t running. Run python3 scripts/agent_launcher.py install in the Continuum folder.");
  }
  const data = await response.json().catch(() => null);
  if (!response.ok) throw new Error(data?.error ?? "The Mac helper couldn't complete this request.");
  return data as T;
}

export function AgentConnections() {
  const client = useQueryClient();
  const { params, location, replaceUrl } = useAppNavigation();
  const [pair, setPair] = useState<{ agent: string; hash: string }>();
  const [project, setProject] = useState(""),
    [projectPage, setProjectPage] = useState(0);
  const [advancedOpen, setAdvancedOpen] = useState(false);
  const grants = useQuery({
    queryKey: qk.agentGrants,
    queryFn: () => api<{ agent: string; project: string | null; expires_at: string }[]>("agent-grants"),
  });
  const projects = useQuery({
    queryKey: [...qk.projects, projectPage],
    queryFn: () => api<Project[]>("projects?offset=" + projectPage * 100),
    enabled: !pair && advancedOpen,
  });
  const [notice, setNotice] = useState("");
  const [problem, setProblem] = useState<unknown>();
  const [busy, setBusy] = useState(false);
  const section = useRef<HTMLElement>(null);

  useEffect(() => {
    const agent = params.get("connectAgent") ?? "",
      hash = params.get("connectHash") ?? "";
    if (params.get("connectScope") === "all" && Object.hasOwn(memoryAgents, agent) && /^[a-f0-9]{64}$/.test(hash)) {
      setPair({ agent, hash });
      section.current?.focus();
    }
  }, [params]);

  function clearPair() {
    const url = new URL(window.location.href);
    for (const name of ["connectAgent", "connectHash", "connectScope"]) url.searchParams.delete(name);
    replaceUrl(url.pathname + url.search + location.hash);
    setPair(undefined);
  }

  async function connect(agent: string) {
    if (busy) return;
    setBusy(true);
    setProblem(undefined);
    setNotice("");
    try {
      const { tokenHash } = pair ? { tokenHash: pair.hash } : await macLauncher<{ tokenHash: string }>("prepare", { agent });
      await api(`agent-grants/${agent}`, "POST", { tokenHash });
      await client.invalidateQueries({ queryKey: qk.agentGrants });
      if (pair) {
        clearPair();
        setNotice(memoryAgents[agent] + " MCP access approved. Return to your setup command.");
      } else {
        await macLauncher("launch", { tokenHash });
        setNotice(memoryAgents[agent] + " connected via MCP. Start any session—no extra terminal window needs to stay open.");
      }
    } catch (e) {
      setProblem(e);
    } finally {
      setBusy(false);
    }
  }

  async function disconnect(agent: string) {
    if (busy) return;
    setBusy(true);
    setProblem(undefined);
    setNotice("");
    try {
      await api(`agent-grants/${agent}`, "DELETE");
      await client.invalidateQueries({ queryKey: qk.agentGrants });
      setNotice(memoryAgents[agent] + " disconnected.");
    } catch (e) {
      setProblem(e);
    } finally {
      setBusy(false);
    }
  }

  return (
    <section className="flat-section stack agent-connections" tabIndex={-1} ref={section}>
      <h2>Connect coding agents</h2>
      <div className="stack">
        <p>
          Give your local Codex, Claude Code, or Cursor / Grok Build sessions persistent MCP access to read project memory and contribute handoffs
          across sessions.
        </p>
        {pair && (
          <p>
            Check that your setup command shows code <strong>{pair.hash.slice(-8)}</strong>.
          </p>
        )}
        <Problem error={grants.error} />
        <ul className="settings-list">
          {(pair ? [pair.agent] : Object.keys(memoryAgents)).map((agent) => {
            const grant = grants.data?.find((item) => item.agent === agent && !item.project);
            const active = !!grant && Date.parse(grant.expires_at) > Date.now();
            const expired = !!grant && !active;
            return (
              <li key={agent} className="settings-row">
                <div>
                  <h3>{memoryAgents[agent]}</h3>
                  <small>{active ? `Connected · Expires ${date(grant.expires_at, true)}` : expired ? `Expired ${date(grant.expires_at, true)}` : "Not connected"}</small>
                </div>
                <div className="inline">
                  {active && !pair && (
                    <span className="pill state-connected">
                      <span />
                      Connected
                    </span>
                  )}
                  <Button variant={active ? "outline" : undefined} disabled={busy} onClick={() => void connect(agent)}>
                    {active && !pair ? `Reconnect ${memoryAgents[agent]}` : `Connect ${memoryAgents[agent]}`}
                  </Button>
                  {grant && !pair && (
                    <Button variant="ghost" disabled={busy} onClick={() => void disconnect(agent)}>
                      Disconnect {memoryAgents[agent]}
                    </Button>
                  )}
                  {pair && (
                    <Button variant="outline" disabled={busy} onClick={clearPair}>
                      Cancel
                    </Button>
                  )}
                </div>
              </li>
            );
          })}
        </ul>
        {!pair && (
          <p className="muted">
            Configures persistent MCP access for your local CLI or IDE sessions—no terminal stays open. For autonomous coding runs, open Coding sessions
            in Agents.
          </p>
        )}
        {notice && <p role="status">{notice}</p>}
        <Problem error={problem} />
        {!pair && (
          <Disclosure label="Manual & project-scoped tokens" onOpenChange={setAdvancedOpen}>
            {advancedOpen && (
              <div className="stack">
                <AgentMemoryGrant />
                <Problem error={projects.error} />
                {!!projects.data?.length && (
                  <Choices
                    label="Limit access to a project"
                    value={project}
                    onChange={setProject}
                    list
                    options={[["", "No project selected"], ...projects.data.map((item) => [item.id, item.name] as const)]}
                  />
                )}
                {(projectPage > 0 || (projects.data?.length ?? 0) >= 100) && (
                  <Pages
                    page={projectPage}
                    size={100}
                    count={projects.data?.length ?? 0}
                    setPage={(next) => {
                      setProjectPage(next);
                      setProject("");
                    }}
                  />
                )}
                {project && (
                  <div key={project} className="stack">
                    <AgentMemoryGrant project={project} />
                    <AgentSessions project={project} />
                  </div>
                )}
              </div>
            )}
          </Disclosure>
        )}
      </div>
    </section>
  );
}

function AgentMemoryGrant({ project }: { project?: string }) {
  const client = useQueryClient();
  const grants = useQuery({
    queryKey: qk.agentGrants,
    queryFn: () => api<{ agent: string; project: string | null; expires_at: string }[]>("agent-grants"),
  });
  const [agent, setAgent] = useState("codex");
  const [token, setToken] = useState(""),
    [notice, setNotice] = useState(""),
    [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>();
  const port = typeof window !== "undefined" && window.location.port ? window.location.port : "3000";
  const command = "python3 scripts/agent_memory.py connect " + agent;
  const mcpCommand = `python3 scripts/agent_memory.py mcp-install ${agent} --api-port ${port}${agent === "codex" || agent === "claude-code" || agent === "cursor" ? " --apply" : ""}`;
  const grant = grants.data?.find((item) => item.agent === agent && (item.project ?? undefined) === project);
  const active = !!grant && Date.parse(grant.expires_at) > Date.now();
  async function copy(text: string, label: string) {
    try {
      await navigator.clipboard.writeText(text);
      setError(undefined);
      setNotice(label + " copied.");
    } catch {
      setError(new Error("Copy the text shown above."));
    }
  }
  async function change(revoke: boolean) {
    setBusy(true);
    setError(undefined);
    setNotice("");
    try {
      const result = await api<{ token: string }>(`${project ? `projects/${project}/` : ""}agent-grants/${agent}`, revoke ? "DELETE" : "POST");
      setToken(revoke ? "" : result.token);
      await client.invalidateQueries({ queryKey: qk.agentGrants });
      setNotice(revoke ? memoryAgents[agent] + " token revoked." : "Copy the token now. It is only shown once.");
    } catch (e) {
      setError(e);
    } finally {
      setBusy(false);
    }
  }
  return (
    <section className="stack grant-card" aria-label={project ? "Project-only access" : "Workspace access"}>
      <h3>{project ? "Project-only access" : "Workspace access"}</h3>
      <p className="muted">
        {project ? "Read and contribute handoffs for this project." : "Read and contribute handoffs across current and future projects."}
      </p>
      <Choices
        label="Agent"
        value={agent}
        disabled={busy}
        options={Object.entries(memoryAgents)}
        onChange={(value) => {
          setAgent(value);
          setToken("");
          setNotice("");
          setError(undefined);
        }}
      />
      <Problem error={grants.error} />
      {grant ? <p role="status">{active ? "Expires" : "Expired"} {date(grant.expires_at, true)}</p> : grants.data && <p>Access is off.</p>}
      {!project && (
        <Disclosure label="Manual setup">
          <p>Register Continuum MCP automatically via browser pairing (persists across sessions):</p>
          <code>{command}</code>
          <p>Or configure {memoryAgents[agent]} stdio MCP using a token below:</p>
          <code>{mcpCommand}</code>
          <div className="inline">
            <Button variant="outline" onClick={() => void copy(command, "MCP pair command")}>
              Copy pair command
            </Button>
            <Button variant="outline" onClick={() => void copy(mcpCommand, "MCP command")}>
              Copy MCP command
            </Button>
          </div>
        </Disclosure>
      )}
      <div className="inline">
        <Button variant="outline" disabled={busy} onClick={() => void change(false)}>
          {active ? "Replace" : "Issue"} {memoryAgents[agent]} token
        </Button>
        <Button variant="outline" disabled={busy || !grant} onClick={() => void change(true)}>
          Revoke {memoryAgents[agent]} token
        </Button>
      </div>
      {token && (
        <div className="stack">
          <label className="field">
            <span>{memoryAgents[agent]} token</span>
            <Input value={token} readOnly autoComplete="off" onFocus={(event) => event.target.select()} />
          </label>
          <div className="inline">
            <Button variant="outline" onClick={() => void copy(token, "Token")}>
              Copy token
            </Button>
            <Button variant="outline" onClick={() => void copy(mcpCommand, "MCP command")}>
              Copy MCP setup
            </Button>
          </div>
          <small className="muted">
            Export <code>CONTINUUM_AGENT_TOKEN</code> in your shell and run <code>{mcpCommand}</code>.
          </small>
        </div>
      )}
      {notice && <p role="status">{notice}</p>}
      <Problem error={error} />
    </section>
  );
}
