"use client";

import { useEffect, useState, type FormEvent } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Disclosure } from "../../../components/choices";
import { Modal } from "../../../components/modal";
import { Button, Input, Textarea } from "../../../components/ui";
import { api, date, pretty, runState, tools, type AssistantThread, type Connection, type Run } from "../../api";
import { ErrorLine, Field, SourceIcon, errorText, providerNames, type Notify } from "../../components/shared";
import { useAppNavigation } from "../../navigation";
import { useMonitoringSettings, type MonitoringConfig, type MonitoringProvider } from "../../proactive";
import { invalidateConnections, qk } from "../../query-keys";
import { AgentConnections, macLauncher } from "../agent-connections";
import { ImportSettings } from "../imports-wizard";

function formatIndexedCount(provider: string, count: number): string {
  const unit =
    provider === "files"
      ? count === 1
        ? "file"
        : "files"
      : provider === "gmail"
        ? count === 1
          ? "message"
          : "messages"
        : provider === "calendar"
          ? count === 1
            ? "event"
            : "events"
          : count === 1
            ? "item"
            : "items";
  return `${count} ${unit} indexed`;
}

function initialIndexingText(c: Connection): string {
  const count = c.indexed_count ?? 0;
  const countLabel = count > 0 ? formatIndexedCount(c.provider, count) : "";
  if (c.sync_state === "syncing") {
    if (c.backfill_pending) {
      return countLabel ? `Importing older messages · ${countLabel}` : "Importing older messages…";
    }
    return countLabel ? `First sync in progress · ${countLabel}` : "First sync in progress…";
  }
  if (c.sync_state === "retrying" && (c.sync_attempts ?? 0) > 0) {
    return countLabel
      ? `Getting your sources ready · Retry attempt ${c.sync_attempts} · ${countLabel}`
      : `Getting your sources ready · Retry attempt ${c.sync_attempts}`;
  }
  if (c.backfill_pending) {
    return countLabel ? `Importing older messages · ${countLabel}` : "Importing older messages";
  }
  return countLabel ? `Getting your sources ready · ${countLabel}` : "Getting your sources ready";
}

export function SetupChecklist() {
  const sources = useQuery({ queryKey: qk.connections, queryFn: () => api<Connection[]>("connections") });
  const monitoring = useQuery({ queryKey: qk.proactiveSettings, queryFn: () => api<MonitoringConfig>("proactive/settings") });
  const threads = useQuery({ queryKey: qk.assistantThreads, queryFn: () => api<AssistantThread[]>("assistant/threads") });
  const connectedCount = sources.data?.filter((item) => item.status === "connected" && item.provider !== "demo").length ?? 0;
  const filesConn = sources.data?.find((item) => item.provider === "files");
  const folderCount = filesConn?.config.selected?.filter(Boolean).length ?? 0;
  const filesActive = filesConn?.status === "connected";
  const filesPaused = filesConn?.status === "paused";
  const monitoringEnabled = !!monitoring.data?.enabled;
  const monitoringSourcesCount = monitoring.data?.sources?.length ?? 0;
  const monitoringConfigured = monitoringEnabled || monitoringSourcesCount > 0;
  const activeThreadCount = threads.data?.filter((item) => (item.turn_count ?? 0) > 0).length ?? 0;
  const steps = [
    {
      title: "Connect a source",
      done: connectedCount > 0,
      text: sources.isPending
        ? "Checking sources…"
        : connectedCount
          ? `${connectedCount} connected`
          : "Add an account or import past conversations.",
      href: "#connections",
      link: "Sources →",
    },
    {
      title: "Choose local folders",
      done: filesActive,
      text: sources.isPending
        ? "Checking folders…"
        : filesActive
          ? filesConn.initial_indexing
            ? folderCount
              ? `${folderCount} ${folderCount === 1 ? "folder" : "folders"} · ${initialIndexingText(filesConn)}`
              : initialIndexingText(filesConn)
            : folderCount
              ? `${folderCount} ${folderCount === 1 ? "folder" : "folders"} indexed`
              : "Local files connected"
          : filesPaused
            ? folderCount
              ? `${folderCount} ${folderCount === 1 ? "folder" : "folders"} · Paused`
              : "File updates paused"
            : "Choose files that can provide context for your work.",
      href: "#connections",
      link: "Manage files →",
    },
    {
      title: "Decide what Continuum can do",
      done: monitoringConfigured,
      text: monitoring.isPending
        ? "Checking assistance settings…"
        : monitoringEnabled
          ? monitoringSourcesCount
            ? `Enabled · ${monitoringSourcesCount} ${monitoringSourcesCount === 1 ? "source" : "sources"}`
            : "Proactive assistance enabled"
          : monitoringSourcesCount
            ? `Configured · ${monitoringSourcesCount} ${monitoringSourcesCount === 1 ? "source" : "sources"} allowed`
            : "Choose how it monitors sources and prepares work.",
      href: "#monitoring",
      link: "Assistance →",
    },
    {
      title: "Ask about your work",
      done: activeThreadCount > 0,
      text: threads.isPending
        ? "Checking conversations…"
        : activeThreadCount
          ? `${activeThreadCount} ${activeThreadCount === 1 ? "thread" : "threads"} started`
          : "Recall a decision or prepare a task from Home.",
      href: "/",
      link: "Home →",
    },
  ];
  return (
    <section className="setup-checklist stack" aria-label="Workspace setup">
      <ErrorLine error={sources.error || monitoring.error || threads.error} />
      {steps.map((step) => (
        <div className="setup-step" key={step.title}>
          <div>
            <h2>{step.title}</h2>
            <p>{step.text}</p>
          </div>
          <div className="inline">
            {step.done && (
              <span className="pill state-ok">
                <span />
                Done
              </span>
            )}
            <a href={step.href}>{step.link}</a>
          </div>
        </div>
      ))}
    </section>
  );
}

export function ConnectionsAndData({
  accountId,
  demo,
  notify,
  focusFilesTick = 0,
}: {
  accountId?: string;
  demo: () => void;
  notify: Notify;
  focusFilesTick?: number;
}) {
  const { params } = useAppNavigation();
  const connectAgent = params.has("connectAgent");
  const [agentsOpen, setAgentsOpen] = useState(false);
  useEffect(() => {
    if (connectAgent) setAgentsOpen(true);
  }, [connectAgent]);
  return (
    <div className="stack" id="connections">
      <Connections accountId={accountId} demo={demo} notify={notify} focusFilesTick={focusFilesTick} />
      <section className="settings-section stack" aria-label="Coding agent memory">
        <div className="settings-row">
          <div>
            <h2>Coding agent memory (MCP)</h2>
            <p className="muted">Give your local Codex or Claude Code sessions persistent MCP access to project context and handoffs.</p>
          </div>
          <Button variant="outline" aria-expanded={agentsOpen} onClick={() => setAgentsOpen((value) => !value)}>
            {agentsOpen ? "Close" : "Manage coding agents"}
          </Button>
        </div>
        {agentsOpen && <AgentConnections />}
      </section>
      <ImportSettings notify={notify} />
    </div>
  );
}

const connectionProviders = ["gmail", "calendar", "github", "files", "demo"] as const;

function hasScope(scopes: string | undefined, suffix: string): boolean {
  if (!scopes) return false;
  return scopes.split(/[ ,]+/).some((scope) => scope === suffix || scope.endsWith("/" + suffix));
}

export function Connections({
  accountId,
  demo,
  notify,
  focusFilesTick = 0,
}: {
  accountId?: string;
  demo: () => void;
  notify: Notify;
  focusFilesTick?: number;
}) {
  const q = useQuery({ queryKey: qk.connections, queryFn: () => api<Connection[]>("connections"), refetchInterval: 5000 });
  const providerReadiness = useQuery({
    queryKey: qk.connectionProviders,
    queryFn: () => api<Record<string, boolean>>("connections/providers"),
    retry: false,
  });
  const client = useQueryClient();
  const monitoring = useMonitoringSettings();
  const [selected, setSelected] = useState<string>(() => (focusFilesTick > 0 ? "files" : ""));
  useEffect(() => {
    if (focusFilesTick > 0) {
      setSelected("files");
      document.getElementById("connection-row-files")?.scrollIntoView({ block: "nearest" });
    }
  }, [focusFilesTick]);
  const [editing, setEditing] = useState<Connection>(),
    [disconnect, setDisconnect] = useState<Connection>(),
    [busy, setBusy] = useState(false);
  const [folders, setFolders] = useState(false);
  const audit = useQuery({ queryKey: qk.audit, queryFn: () => api<{ id: number; event: string; created_at: string }[]>("audit") });
  const recentRuns = useQuery({ queryKey: qk.runs, queryFn: () => api<Run[]>("runs") });
  const activity = useQuery({
    queryKey: [...qk.diagnostics, "sync"],
    queryFn: () => api<{ jobs: { provider?: string; active: boolean; kind: string }[] }>("diagnostics"),
    enabled: !!selected && selected !== "files" && selected !== "demo",
    refetchInterval: 4000,
  });
  async function connect(provider: string, write = false) {
    setBusy(true);
    try {
      const result = await api<{ url: string }>("connections/" + provider + "/start", "POST", { write });
      window.location.assign(result.url);
    } catch (e) {
      notify(errorText(e));
      setBusy(false);
    }
  }
  async function refresh(id: string, cancel = false) {
    try {
      await api("connections/" + id + (cancel ? "/cancel-sync" : "/sync"), "POST", {});
      await invalidateConnections(client, !cancel);
      notify(cancel ? "Sync cancelled. Automatic updates will resume on schedule." : "Synchronization scheduled");
    } catch (e) {
      notify(errorText(e));
    }
  }
  async function controlFiles(action: "pause" | "connect" | "reindex") {
    setBusy(true);
    try {
      const filesConn = q.data?.find((row) => row.provider === "files");
      if (action === "reindex" && filesConn?.config.hostSync) {
        const state = await api<{ folders: string[]; cursor: Record<string, string> }>("connections/files/host-state");
        if (state.folders.length) {
          const scan = await macLauncher<{ folders: string[]; files: unknown[]; keepPaths: string[] }>(
            "scan-folders",
            { folders: state.folders, cursor: state.cursor },
            60000,
          );
          await api("connections/files/host-sync", "POST", {
            folders: scan.folders,
            prune: true,
            keepPaths: scan.keepPaths,
            files: scan.files,
          });
          await invalidateConnections(client, true);
          notify("Mac folders synced");
          return;
        }
      }
      await api("connections/files/" + action, "POST");
      await invalidateConnections(client, action === "reindex");
      notify(action === "pause" ? "File indexing paused" : action === "connect" ? "File indexing resumed" : "File reindex scheduled");
    } catch (e) {
      notify(errorText(e));
    } finally {
      setBusy(false);
    }
  }
  async function remove(deleteData: boolean) {
    if (!disconnect) return;
    setBusy(true);
    try {
      const res = await api<{ revoked: boolean }>("connections/" + disconnect.id, "DELETE", { deleteData });
      const google = ["gmail", "calendar"].includes(disconnect.provider);
      setDisconnect(undefined);
      setSelected("");
      await invalidateConnections(client, deleteData);
      notify(
        disconnect.provider === "github"
          ? "Disconnected from Continuum. Revoke the provider grant in GitHub’s Authorized GitHub Apps."
          : google && !res.revoked
            ? "Disconnected locally. Provider grant revocation was not confirmed."
            : "Provider disconnected",
      );
    } catch (e) {
      notify(errorText(e));
    } finally {
      setBusy(false);
    }
  }
  function permission(provider: MonitoringProvider, label: string) {
    const config = monitoring.config;
    if (!config) return null;
    return (
      <label className="check">
        <input
          type="checkbox"
          checked={config.sources.includes(provider)}
          disabled={monitoring.busy}
          onChange={(event) => {
            const sources = event.target.checked ? [...config.sources, provider] : config.sources.filter((source) => source !== provider);
            void monitoring.update({ ...config, sources, enabled: config.enabled && sources.length > 0 });
          }}
        />
        {label}
      </label>
    );
  }
  const events = [
    ...(q.data ?? []).flatMap((item) =>
      item.provider !== "demo" && item.last_sync ? [{ id: "sync-" + item.id, at: item.last_sync, text: (providerNames[item.provider] ?? pretty(item.provider)) + " synced" }] : [],
    ),
    ...(recentRuns.data ?? []).flatMap((run) =>
      run.provider && run.provider !== "demo"
        ? [{ id: "run-" + run.id, at: run.completed_at ?? run.created_at, text: (tools[run.tool] ?? pretty(run.tool)) + " · " + pretty(runState(run)) }]
        : [],
    ),
    ...(audit.data ?? [])
      .filter((row) => /sync|connection|folder|indexed/i.test(row.event))
      .map((row) => ({ id: "audit-" + row.id, at: row.created_at, text: row.event })),
  ]
    .sort((a, b) => b.at.localeCompare(a.at))
    .slice(0, 8);
  return (
    <section className="settings-section stack" aria-label="Source connections">
      <ErrorLine error={q.error || monitoring.error} />
      {q.isPending && <p role="status">Loading connections…</p>}
      <div className="source-settings-grid">
        <ul className="settings-list">
          {connectionProviders.map((provider) => {
            const c = q.data?.find((row) => row.provider === provider);
            const active = c?.status === "connected";
            const paused = provider === "files" && c?.status === "paused";
            const chosen = c?.config.selected?.filter(Boolean) ?? [];
            const summary =
              provider === "files"
                ? chosen.length
                  ? chosen.map((folder) => (folder === "." ? "This folder" : folder)).join(", ")
                  : "Choose the folders Continuum can use"
                : provider === "github"
                  ? active && chosen.length
                    ? chosen.join(", ")
                    : c?.account || "Repositories, issues, and pull requests"
                  : c?.account ||
                    (
                      {
                        gmail: "Messages and conversation threads",
                        calendar: "Events and availability",
                        demo: "Sample sources and simulated actions",
                      } as const
                    )[provider];
            const name = provider === "demo" ? "Sample data" : providerNames[provider];
            const shown = selected === provider;
            const syncState = c?.sync_state;
            const syncing = syncState
              ? ["syncing", "queued", "retrying"].includes(syncState)
              : activity.data?.jobs.some((job) => job.kind === "sync" && job.active && job.provider === provider);
            const google = provider === "gmail" || provider === "calendar";
            const isOAuth = google || provider === "github";
            const oauthUnconfigured =
              isOAuth &&
              providerReadiness.data !== undefined &&
              !Array.isArray(providerReadiness.data) &&
              providerReadiness.data[provider] === false;
            const canComposeGmail = provider === "gmail" && hasScope(c?.scopes, "gmail.compose");
            const canSendGmail = provider === "gmail" && hasScope(c?.scopes, "gmail.send");
            const canWriteCalendar = provider === "calendar" && (hasScope(c?.scopes, "calendar.events") || hasScope(c?.scopes, "calendar"));
            const canWrite = provider === "gmail" ? canComposeGmail || canSendGmail : canWriteCalendar;
            const proactiveAllowed = active && provider !== "demo" && monitoring.config?.sources.includes(provider);
            const indexedLabel =
              active && provider !== "demo" && (c?.indexed_count ?? 0) > 0 ? formatIndexedCount(provider, c!.indexed_count!) : "";
            const status = paused
              ? "File updates paused"
              : c && !active
                ? "Disconnected"
                : c?.error
                  ? "Needs attention"
                  : active && provider === "github" && chosen.length === 0
                    ? "Connected · Choose repositories to get started"
                    : active && provider !== "demo" && c?.initial_indexing
                      ? initialIndexingText(c)
                      : active
                        ? [
                            "Connected",
                            indexedLabel,
                            proactiveAllowed ? "Assistance enabled" : "",
                          ]
                            .filter(Boolean)
                            .join(" · ")
                        : oauthUnconfigured
                          ? "OAuth not configured on this server"
                          : "";
            return (
              <li key={provider} id={"connection-row-" + provider}>
                <div className="settings-row">
                  <div className="connection-title">
                    <span className="tile source-tile">
                      <SourceIcon provider={provider} size={18} />
                    </span>
                    <div>
                      <h3>{name}</h3>
                      <p>{summary}</p>
                      {status && <small>{status}</small>}
                      {oauthUnconfigured && !active && !c && (
                        <p className="muted">
                          Add {name} OAuth credentials to <code>.env</code> and restart Continuum before connecting.
                        </p>
                      )}
                    </div>
                  </div>
                  {!active && provider === "files" && !c && !shown && <Button onClick={() => setFolders(true)}>Choose folders</Button>}
                  {!active && provider !== "files" && !c && (
                    <Button
                      variant="outline"
                      disabled={busy || oauthUnconfigured}
                      aria-label={provider === "demo" ? "Load demo workspace" : "Connect " + name}
                      onClick={() => (provider === "demo" ? demo() : connect(provider, google))}
                    >
                      {provider === "demo" ? "Load demo workspace" : "Connect"}
                    </Button>
                  )}
                  {(active || c) && (
                    <div className="inline">
                      {active && provider === "github" && chosen.length === 0 && !shown && <Button onClick={() => setEditing(c)}>Choose repositories</Button>}
                      <Button
                        variant="outline"
                        aria-label={shown ? "Close " + name + " details" : undefined}
                        aria-expanded={shown}
                        aria-controls={shown ? "connection-" + provider : undefined}
                        onClick={() => setSelected(shown ? "" : provider)}
                      >
                        {shown ? "Close" : "Manage " + name}
                      </Button>
                    </div>
                  )}
                </div>
                {shown && (c || provider === "files") && (
                  <div id={"connection-" + provider} className="connection-detail stack" role="region" aria-label={name + " details"}>
                    {active && provider !== "demo" && <p>{c.last_sync ? "Last synced " + date(c.last_sync, true) : "Waiting for the first update"}</p>}
                    {syncState && (
                      <p className="muted">
                        {({ syncing: "Updating", queued: "Update pending", retrying: "Trying again", scheduled: "Next update" })[syncState]}
                        {c?.sync_at ? " · " + date(c.sync_at, true) : ""}
                      </p>
                    )}
                    {active && c.initial_indexing && (
                      <p className="muted" role="status">
                        {initialIndexingText(c)}
                      </p>
                    )}
                    {active && !c.initial_indexing && provider !== "demo" && (c.indexed_count ?? 0) > 0 && (
                      <p className="muted">{formatIndexedCount(provider, c.indexed_count!)}</p>
                    )}
                    {oauthUnconfigured && (
                      <p className="muted">
                        Add {name} OAuth credentials to <code>.env</code> and restart Continuum to connect or reconnect.
                      </p>
                    )}
                    {c?.needs_reconnect ? (
                      <p role="alert" className="form-error">
                        Reconnect {name} to resume updates.
                      </p>
                    ) : (
                      c?.error && (
                        <p role="alert" className="form-error">
                          {c.error}
                        </p>
                      )
                    )}
                    {active && c.sync_warning && <p className="muted">{c.sync_warning}</p>}
                    {active && provider === "gmail" && (
                      <p className="muted">
                        {canComposeGmail && canSendGmail
                          ? "Can read emails, save drafts, and send emails"
                          : canSendGmail
                            ? "Can read and send emails"
                            : canComposeGmail
                              ? "Can read emails and save drafts"
                              : "Can read emails"}
                      </p>
                    )}
                    {active && provider === "calendar" && (
                      <p className="muted">
                        {canWriteCalendar ? "Can read, create, update, and delete events" : "Can read events"}
                      </p>
                    )}
                    {active && google && (
                      <p className="muted">
                        Account permissions control what Continuum can access. Actions still follow your{" "}
                        <a href="#models-privacy">Approval mode</a>.
                      </p>
                    )}
                    {active && provider === "github" && chosen.length === 0 && (
                      <p className="muted">Choose at least one repository below to see its issues and pull requests.</p>
                    )}
                    {provider !== "demo" && c && (active || monitoring.config?.sources.includes(provider)) && permission(provider, "Allow proactive assistance for " + name)}
                    <div className="inline">
                      {!active && provider !== "files" && (
                        <Button disabled={busy || oauthUnconfigured} onClick={() => (provider === "demo" ? demo() : connect(provider, google))}>
                          {provider === "demo" ? "Load demo workspace" : "Connect"}
                        </Button>
                      )}
                      {provider === "files" && <Button onClick={() => setFolders(true)}>{c ? "Change folders" : "Choose folders"}</Button>}
                      {active && provider === "github" && (
                        <Button variant={chosen.length === 0 ? undefined : "outline"} onClick={() => setEditing(c)}>
                          {chosen.length ? "Change repositories" : "Choose repositories"}
                        </Button>
                      )}
                      {active && google && (
                        <Button variant="outline" onClick={() => setEditing(c)}>
                          Manage sources
                        </Button>
                      )}
                      {active && provider !== "demo" && provider !== "files" && (
                        <Button variant="outline" onClick={() => refresh(c.id, syncing)}>
                          {syncing ? "Cancel sync" : "Sync now"}
                        </Button>
                      )}
                      {active && google && !canWrite && (
                        <Button variant="outline" disabled={busy || oauthUnconfigured} onClick={() => connect(provider, true)}>
                          {provider === "gmail" ? "Allow Gmail drafts and send" : "Allow Calendar event changes"}
                        </Button>
                      )}
                      {active && (provider === "calendar" || c.needs_reconnect || (["gmail", "github"].includes(provider) && c.error)) && (
                        <Button variant="outline" disabled={busy || oauthUnconfigured} onClick={() => connect(provider, google && canWrite)}>
                          Reconnect {name}
                        </Button>
                      )}
                      {c && provider !== "files" && (
                        <Button variant="ghost" onClick={() => setDisconnect(c)}>
                          {active ? "Disconnect" : "Manage data"}
                        </Button>
                      )}
                    </div>
                    {provider === "files" && c && (
                      <FileIndexing connection={c} onControl={controlFiles} revoke={() => setDisconnect(c)} />
                    )}
                  </div>
                )}
              </li>
            );
          })}
          <li className="settings-row">
            <div>
              <h3>Confirmed commitments</h3>
              <p className="muted">Tasks you’ve confirmed in Continuum.</p>
            </div>
            {permission("tasks", "Allow proactive assistance for confirmed commitments")}
          </li>
        </ul>
        <aside className="settings-inspector" aria-label="Source activity">
          <h2>Activity log</h2>
          <ErrorLine error={audit.error || recentRuns.error} />
          {!audit.isPending && !recentRuns.isPending && events.length === 0 && <p className="muted">No recent source activity.</p>}
          <ul className="source-activity">
            {events.map((event) => (
              <li key={event.id}>
                <small>
                  <time dateTime={event.at}>{date(event.at, true)}</time>
                </small>
                <strong>{event.text}</strong>
              </li>
            ))}
          </ul>
        </aside>
      </div>
      {monitoring.saved && <p role="status">Source permission updated.</p>}
      {folders && (
        <LocalFolders
          accountId={accountId}
          connection={q.data?.find((row) => row.provider === "files")}
          notify={notify}
          close={() => setFolders(false)}
        />
      )}
      {editing && <ConnectionEditor connection={editing} notify={notify} close={() => setEditing(undefined)} />}
      {disconnect && (
        <Modal
          title={disconnect.provider === "files" ? "Revoke local folder access" : "Disconnect " + providerNames[disconnect.provider]}
          close={() => setDisconnect(undefined)}
        >
          <div className="stack">
            <p>
              {disconnect.provider === "files"
                ? "This removes these files from search and clears memories created from them. The original files stay where they are."
                : "Choose whether to keep your imported data or remove it along with the memories and activity it created."}
            </p>
            {disconnect.provider === "github" && (
              <a href="https://docs.github.com/en/apps/using-github-apps/reviewing-and-revoking-authorization-of-github-apps" target="_blank" rel="noreferrer">
                GitHub revocation guide
              </a>
            )}
            <div className="inline">
              {disconnect.provider !== "files" && (
                <Button variant="outline" disabled={busy} onClick={() => remove(false)}>
                  Keep imported data
                </Button>
              )}
              <Button variant="danger" disabled={busy} onClick={() => remove(true)}>
                Remove imported data
              </Button>
            </div>
          </div>
        </Modal>
      )}
    </section>
  );
}

function LocalFolders({
  accountId,
  connection,
  notify,
  close,
}: {
  accountId?: string;
  connection?: Connection;
  notify: Notify;
  close: () => void;
}) {
  const client = useQueryClient();
  const available = useQuery({ queryKey: qk.fileFolders, queryFn: () => api<{ folders: string[]; writes: boolean }>("connections/files/folders") });
  const hostState = useQuery({
    queryKey: qk.fileHostState,
    queryFn: () => api<{ hostSync: boolean; folders: string[]; cursor: Record<string, string> }>("connections/files/host-state"),
  });
  const initial = connection?.config.selected ?? [];
  const [picked, setPicked] = useState(initial);
  const [edit, setEdit] = useState(Object.keys(connection?.config.writeFolders ?? {}).length > 0);
  const [indexing, setIndexing] = useState(false);
  const [mountSetupOpen, setMountSetupOpen] = useState(false);
  const [copiedId, setCopiedId] = useState(false);
  const [busy, setBusy] = useState(false),
    [error, setError] = useState("");
  const mountReady = !available.error && (available.data?.folders?.length ?? 0) > 0;
  const folders = [...new Set([...(available.data?.folders ?? []), ...(mountReady ? picked : [])])];
  const hostFolders = hostState.data?.folders ?? (connection?.config.hostSync ? initial : []);
  function toggle(folder: string, on: boolean) {
    setPicked((current) => {
      if (folder === ".") return on ? ["."] : current.filter((item) => item !== ".");
      const next = on ? [...current.filter((item) => item !== "."), folder] : current.filter((item) => item !== folder);
      return next;
    });
  }
  async function syncHostFolders(nextFolders: string[], keepExisting = false) {
    setBusy(true);
    setError("");
    try {
      if (nextFolders.length === 0 && connection) {
        await api("connections/" + connection.id, "DELETE", { deleteData: true });
        await invalidateConnections(client, true);
        notify("Mac folder access removed");
        close();
        return;
      }
      if (keepExisting) {
        await api("connections/files/host-sync", "POST", { folders: nextFolders, keepExisting: true, files: [] });
      } else {
        const scan = await macLauncher<{ folders: string[]; files: unknown[]; keepPaths: string[] }>(
          "scan-folders",
          { folders: nextFolders, cursor: hostState.data?.cursor ?? {} },
          60000,
        );
        const batchSize = 25;
        for (let i = 0; i < scan.files.length || i === 0; i += batchSize) {
          const chunk = scan.files.slice(i, i + batchSize);
          const last = i + batchSize >= scan.files.length;
          await api("connections/files/host-sync", "POST", {
            folders: scan.folders,
            prune: last,
            keepPaths: last ? scan.keepPaths : undefined,
            files: chunk,
          });
          if (last) break;
        }
      }
      await invalidateConnections(client, true);
      notify(keepExisting ? "Folder removed" : "Mac folder synced and indexed");
    } catch (e) {
      setError(errorText(e));
    } finally {
      setBusy(false);
    }
  }
  async function pickMacFolder() {
    setBusy(true);
    setError("");
    try {
      const chosen = await macLauncher<{ cancelled?: boolean; path?: string }>("pick-folder", {}, 120000);
      if (chosen.cancelled || !chosen.path) {
        setBusy(false);
        return;
      }
      const next = [...new Set([...hostFolders, chosen.path])];
      await syncHostFolders(next, false);
    } catch (e) {
      setError(errorText(e));
      setBusy(false);
    }
  }
  async function save(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    if (!picked.length) {
      setError("Choose at least one folder.");
      return;
    }
    setBusy(true);
    setError("");
    try {
      await api("connections/files/connect", "POST", { selected: picked });
      if (available.data?.writes)
        await api("connections/files/permissions", "PUT", { folders: edit ? Object.fromEntries(picked.map((folder) => [folder, true])) : {} });
      await invalidateConnections(client, true);
      notify(edit ? "Folders saved, including edits" : "Folders saved");
      close();
    } catch (e) {
      setError(errorText(e));
    } finally {
      setBusy(false);
    }
  }
  return (
    <Modal title="Local folders" close={close}>
      <form onSubmit={save} className="stack">
        <ErrorLine error={error} />
        {!mountReady && (
          <div className="stack">
            <div className="inline">
              <Button type="button" disabled={busy} onClick={() => void pickMacFolder()}>
                {busy ? "Syncing folder…" : "Choose folder on Mac…"}
              </Button>
              {!!hostFolders.length && (
                <Button type="button" variant="outline" disabled={busy} onClick={() => void syncHostFolders(hostFolders, false)}>
                  Sync now
                </Button>
              )}
            </div>
            {!!hostFolders.length && (
              <ul className="history">
                {hostFolders.map((folder) => (
                  <li key={folder}>
                    <code>{folder}</code>
                    <Button type="button" variant="ghost" disabled={busy} onClick={() => void syncHostFolders(hostFolders.filter((item) => item !== folder), true)}>
                      Remove
                    </Button>
                  </li>
                ))}
              </ul>
            )}
          </div>
        )}
        {available.error && !folders.length && (
          <div className="stack">
            <p className="muted">
              Folder access is not available for this account yet. Use Choose folder on Mac above, or follow the{" "}
              <a href="https://github.com/rokohli/continuum#index-local-folders" target="_blank" rel="noreferrer">
                folder setup guide
              </a>{" "}
              for container mounts, then reopen this window.
            </p>
            {accountId && (
              <Disclosure label="Container mount setup" onOpenChange={setMountSetupOpen}>
                {mountSetupOpen && (
                  <div className="stack">
                    <div className="inline">
                      <span>
                        Local account ID: <code>{accountId}</code>
                      </span>
                      <Button
                        type="button"
                        variant="outline"
                        onClick={async () => {
                          try {
                            await navigator.clipboard.writeText(accountId);
                            setCopiedId(true);
                          } catch {
                            notify("Copy the account ID shown above.");
                          }
                        }}
                      >
                        {copiedId ? "Copied" : "Copy ID"}
                      </Button>
                    </div>
                    <small className="muted">
                      Use this ID as <code>CONTINUUM_FILES_OWNER</code> with <code>compose.files.yaml</code>.
                    </small>
                  </div>
                )}
              </Disclosure>
            )}
          </div>
        )}
        {available.isPending ? (
          <p>Looking for folders…</p>
        ) : folders.length ? (
          <div className="stack">
            {folders.map((folder) => (
              <label className="check" key={folder}>
                <input type="checkbox" checked={picked.includes(folder)} onChange={(event) => toggle(folder, event.target.checked)} />
                {folder === "." ? "This folder" : folder}
              </label>
            ))}
          </div>
        ) : (
          !available.error && <p>No folders are available yet.</p>
        )}
        {available.data?.writes && (
          <label className="check">
            <input type="checkbox" checked={edit} onChange={(event) => setEdit(event.target.checked)} />
            Allow Continuum to edit these folders
          </label>
        )}
        <p>Continuum can search the folders you choose. Removing a folder also removes it from search.</p>
        {mountReady && (
          <Button type="submit" disabled={busy || available.isPending || !!available.error}>
            Save folders
          </Button>
        )}
        {connection && (
          <Button type="button" variant="ghost" aria-expanded={indexing} onClick={() => setIndexing((value) => !value)}>
            {indexing ? "Hide searchable files" : "Searchable files"}
          </Button>
        )}
        {connection && indexing && <FileIndexing connection={connection} />}
      </form>
    </Modal>
  );
}

function FileIndexing({
  connection,
  onControl,
  revoke,
}: {
  connection: Connection;
  onControl?: (action: "pause" | "connect" | "reindex") => Promise<void>;
  revoke?: () => void;
}) {
  const [offset, setOffset] = useState(0),
    [busy, setBusy] = useState(false),
    [error, setError] = useState("");
  const client = useQueryClient();
  const paused = connection.status === "paused";
  const files = useQuery({
    queryKey: [...qk.indexedFiles, offset],
    queryFn: () => api<{ path: string; modified_at: string; source: string }[]>("connections/files/indexed?offset=" + offset),
    refetchInterval: 5000,
  });
  async function control(action: "pause" | "connect" | "reindex") {
    setBusy(true);
    setError("");
    try {
      if (onControl) await onControl(action);
      else {
        await api("connections/files/" + action, "POST");
        await invalidateConnections(client, action === "reindex");
      }
    } catch (e) {
      setError(errorText(e));
    } finally {
      setBusy(false);
    }
  }
  const flag = paused
    ? "Paused"
    : connection.sync_state === "syncing"
      ? connection.initial_indexing
        ? "First index"
        : "Indexing"
      : connection.sync_state === "retrying"
        ? "Retrying"
        : connection.sync_state === "queued"
          ? "Queued"
          : connection.initial_indexing
            ? "Setting up"
            : "Indexed";
  const folders = connection.config.selected ?? [];
  const latestChange = files.data?.reduce((latest, file) => (file.modified_at > latest ? file.modified_at : latest), "");
  const totalIndexed = connection.indexed_count ?? files.data?.length;
  return (
    <section className="source-settings-grid" aria-label="Searchable files">
      <div className="stack">
        <ErrorLine error={error || files.error} />
        {connection.initial_indexing && !paused && (
          <p className="muted" role="status">
            {initialIndexingText(connection)}
          </p>
        )}
        {!!folders.length && (
          <section className="stack">
            <h3>Configured folders</h3>
            <ul className="retrieval-entries">
              {folders.map((folder) => (
                <li key={folder}>
                  <div className="activity-row-main">
                    <span>{folder === "." ? "All mounted folders" : folder}</span>
                    <small>{flag}</small>
                  </div>
                </li>
              ))}
            </ul>
          </section>
        )}
        <h3>Indexed files</h3>
        {files.isPending ? (
          <p>Loading files…</p>
        ) : files.data?.length ? (
          <ul className="history">
            {files.data.map((file) => (
              <li key={file.path}>
                <span>
                  <a href={"/?view=memory&source=" + file.source}>
                    <b>{file.path}</b>
                  </a>
                </span>
                <small>{date(file.modified_at, true)}</small>
              </li>
            ))}
          </ul>
        ) : (
          <p>No searchable files yet.</p>
        )}
        <div className="inline">
          {offset > 0 && (
            <Button type="button" variant="outline" onClick={() => setOffset(offset - 100)}>
              Previous files
            </Button>
          )}
          {files.data?.length === 100 && (
            <Button type="button" variant="outline" onClick={() => setOffset(offset + 100)}>
              Next files
            </Button>
          )}
        </div>
      </div>
      <aside className="settings-inspector stack" aria-label="File indexing summary">
        <h3>Index summary</h3>
        <dl className="model-usage">
          <div>
            <dt>Total indexed files</dt>
            <dd>{totalIndexed ?? "—"}</dd>
          </div>
          {files.data && connection.indexed_count !== undefined && files.data.length !== connection.indexed_count && (
            <div>
              <dt>Showing on this page</dt>
              <dd>{files.data.length}</dd>
            </div>
          )}
          <div>
            <dt>Last sync</dt>
            <dd>{connection.last_sync ? date(connection.last_sync, true) : "No sync recorded"}</dd>
          </div>
          {latestChange && (
            <div>
              <dt>Latest change on this page</dt>
              <dd>{date(latestChange, true)}</dd>
            </div>
          )}
          <div>
            <dt>Folder edits</dt>
            <dd>{Object.values(connection.config.writeFolders ?? {}).some(Boolean) ? "Allowed in selected folders" : "Read only"}</dd>
          </div>
        </dl>
        {revoke && <a href="/?view=settings&connectAgent=1#connections">Manage coding agent access</a>}
        <div className="inline">
          {paused ? (
            <Button type="button" disabled={busy} onClick={() => control("connect")}>
              Resume file updates
            </Button>
          ) : (
            <Button type="button" variant="outline" disabled={busy} onClick={() => control("pause")}>
              Pause file updates
            </Button>
          )}
          {!paused && (
            <Button type="button" variant="outline" disabled={busy} onClick={() => control("reindex")}>
              Check for file changes
            </Button>
          )}
          {revoke && (
            <Button type="button" variant="ghost" onClick={revoke}>
              Revoke access
            </Button>
          )}
        </div>
      </aside>
    </section>
  );
}

function ConnectionEditor({ connection: c, notify, close }: { connection: Connection; notify: Notify; close: () => void }) {
  const [selected, setSelected] = useState(c.config.selected ?? []),
    [error, setError] = useState(""),
    [busy, setBusy] = useState(false);
  const q = useQuery({
    queryKey: [...qk.connectionOptions, c.id],
    queryFn: () => api<{ id: string; name: string }[]>("connections/" + c.id + "/options"),
    enabled: c.provider !== "gmail",
  });
  const client = useQueryClient();
  async function submit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    const form = new FormData(e.currentTarget);
    setBusy(true);
    try {
      await api("connections/" + c.id, "PATCH", {
        selected,
        exclude: String(form.get("exclude"))
          .split("\n")
          .map((s) => s.trim())
          .filter(Boolean),
        historyDays: Number(form.get("days")),
      });
      await invalidateConnections(client, true);
      notify("Source settings saved");
      close();
    } catch (e) {
      setError(errorText(e));
    } finally {
      setBusy(false);
    }
  }
  const github = c.provider === "github";
  return (
    <Modal title={github ? "Repositories" : c.provider === "gmail" ? "Gmail sources" : "Calendars"} close={close}>
      <form onSubmit={submit} className="stack">
        <ErrorLine error={q.error || error} />
        {q.isFetching && <p>Loading…</p>}
        {q.data && (
          <div className="stack">
            {q.data.length ? (
              q.data.map((o) => (
                <label className="check" key={o.id}>
                  <input
                    type="checkbox"
                    checked={selected.includes(o.id)}
                    onChange={(e) => setSelected(e.target.checked ? [...selected, o.id] : selected.filter((s) => s !== o.id))}
                  />
                  {o.name || o.id}
                </label>
              ))
            ) : (
              <p className="muted">{github ? "No repositories are available for this GitHub account." : "No calendars are available."}</p>
            )}
          </div>
        )}
        <Disclosure label="Sync options">
          <Field label="Initial history (days)">
            <Input type="number" name="days" min={1} max={365} defaultValue={c.config.historyDays ?? 60} required />
          </Field>
          <Field label="Exclude phrases, one per line">
            <Textarea name="exclude" defaultValue={c.config.exclude?.join("\n")} />
          </Field>
        </Disclosure>
        <Button type="submit" disabled={busy || q.isFetching}>
          {github ? "Save repositories" : c.provider === "gmail" ? "Save Gmail sources" : "Save calendars"}
        </Button>
      </form>
    </Modal>
  );
}
