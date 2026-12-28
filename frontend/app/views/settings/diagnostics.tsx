"use client";

import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Button } from "../../../components/ui";
import { api, date, pretty, type Connection, type Settings } from "../../api";
import { Badge, ErrorLine, errorText, providerNames } from "../../components/shared";
import { qk } from "../../query-keys";

type SubsystemHealth = { id: string; name: string; status: "ok" | "warning" | "error" | string; summary: string; detail?: string };
type DiagnosticsPayload = {
  status?: "ok" | "warning" | "error" | string;
  revision?: string;
  schema?: string;
  subsystems?: SubsystemHealth[];
  models: { requests: number; tokens: number; reservedCents: number; failures: number; averageLatencyMs: number };
  jobs: { kind: string; attempts: number; active: boolean; error: string; provider?: string; created_at: string }[];
};

function SubsystemList({ items, label }: { items?: SubsystemHealth[]; label: string }) {
  if (!items?.length) return null;
  return (
    <ul className="history" aria-label={label}>
      {items.map((sub) => (
        <li key={sub.id}>
          <span>
            <strong>{sub.name}</strong>
            <small className="event-data">
              {sub.summary}
              {sub.detail ? " · " + sub.detail : ""}
            </small>
          </span>
          <Badge state={sub.status} />
        </li>
      ))}
    </ul>
  );
}

export function SystemHealth() {
  const diagnostics = useQuery({ queryKey: [...qk.diagnostics, "health"], queryFn: () => api<DiagnosticsPayload>("diagnostics") });
  const connections = useQuery({ queryKey: qk.connections, queryFn: () => api<Connection[]>("connections") });
  const settings = useQuery({ queryKey: qk.settings, queryFn: () => api<Settings>("settings") });
  const active = connections.data?.filter((item) => item.provider !== "demo" && item.status === "connected");
  const jobs = diagnostics.data?.jobs;
  return (
    <section className="settings-section stack" aria-label="System health">
      <div className="inline">
        <h2>System health</h2>
        {diagnostics.data?.status && <Badge state={diagnostics.data.status} />}
      </div>
      <ErrorLine error={diagnostics.error || connections.error || settings.error} />
      <dl className="health-grid">
        <div>
          <dt>Connected sources</dt>
          <dd>{active?.length ?? "—"}</dd>
        </div>
        <div>
          <dt>Indexing or syncing</dt>
          <dd>{active?.filter((item) => item.initial_indexing || item.sync_state === "syncing").length ?? "—"}</dd>
        </div>
        <div>
          <dt>Failed recent jobs</dt>
          <dd>{jobs?.filter((job) => !job.active && job.error).length ?? "—"}</dd>
        </div>
        <div>
          <dt>Inference</dt>
          <dd>
            {settings.data?.inference === "off"
              ? "Off"
              : settings.data?.inference === "ollama"
                ? "Local Ollama"
                : settings.data?.inference === "cloud"
                  ? "Hosted available"
                  : "—"}
          </dd>
          {!!diagnostics.data?.models?.requests && (
            <small>
              {diagnostics.data.models.failures} failures in {diagnostics.data.models.requests} requests today
            </small>
          )}
        </div>
      </dl>
      <SubsystemList items={diagnostics.data?.subsystems} label="Subsystem health" />
      <a href="#advanced">Diagnostics and audit</a>
    </section>
  );
}

export function SettingsDiagnostics({ accountId }: { accountId: string }) {
  const [open, setOpen] = useState(false);
  const [downloading, setDownloading] = useState(false);
  const [bundleError, setBundleError] = useState("");
  const audit = useQuery({ queryKey: qk.audit, queryFn: () => api<{ id: number; event: string; created_at: string }[]>("audit"), enabled: open });
  const diagnostics = useQuery({
    queryKey: qk.diagnostics,
    queryFn: () => api<DiagnosticsPayload>("diagnostics"),
    enabled: open,
    refetchInterval: 5000,
  });
  const models = diagnostics.data?.models;
  async function downloadBundle() {
    setDownloading(true);
    setBundleError("");
    try {
      const bundle = await api<Record<string, unknown>>("diagnostics/bundle");
      const blob = new Blob([JSON.stringify(bundle, null, 2) + "\n"], { type: "application/json" });
      const url = URL.createObjectURL(blob);
      const link = document.createElement("a");
      link.href = url;
      link.download = `continuum-diagnostics-${new Date().toISOString().replace(/[:.]/g, "")}.json`;
      document.body.append(link);
      link.click();
      link.remove();
      URL.revokeObjectURL(url);
    } catch (e) {
      setBundleError(errorText(e));
    } finally {
      setDownloading(false);
    }
  }
  return (
    <section className="settings-section stack" aria-label="System records">
      <div>
        <Button variant="outline" aria-expanded={open} onClick={() => setOpen((value) => !value)}>
          {open ? "Hide diagnostics and audit log" : "Diagnostics and audit log"}
        </Button>
      </div>
      {open && (
        <>
          <p>
            Local account ID <code>{accountId}</code>
          </p>
          <div className="inline">
            <h2>Diagnostics</h2>
            {diagnostics.data?.status && <Badge state={diagnostics.data.status} />}
            <Button type="button" variant="outline" disabled={downloading} onClick={downloadBundle}>
              {downloading ? "Preparing bundle…" : "Download diagnostic bundle"}
            </Button>
          </div>
          <p className="muted">
            Subsystem health, inference usage today (UTC), and recent worker activity. Diagnostic bundles redact credentials and exclude source or memory
            content.
          </p>
          <ErrorLine error={diagnostics.error || bundleError} />
          <SubsystemList items={diagnostics.data?.subsystems} label="Subsystem diagnostics" />
          {models && (
            <p>
              {models.requests} requests · {models.tokens} tokens · {models.reservedCents}¢ reserved · {models.failures} failures · {models.averageLatencyMs}{" "}
              ms average
            </p>
          )}
          {!!diagnostics.data?.jobs.length && (
            <ul className="history">
              {diagnostics.data.jobs.map((job, i) => (
                <li key={job.created_at + i}>
                  <span>
                    {pretty(job.kind)}
                    {job.provider ? " · " + (providerNames[job.provider] ?? job.provider) : ""} · {job.attempts} attempts
                    {job.error && <small className="event-data">{job.error}</small>}
                  </span>
                  <Badge state={job.active ? "queued" : "failed"} />
                </li>
              ))}
            </ul>
          )}
          <h2>Audit log</h2>
          <ErrorLine error={audit.error} />
          {audit.data?.length ? (
            <ul className="history">
              {audit.data.map((event) => (
                <li key={event.id}>
                  <span>{event.event}</span>
                  <small>{date(event.created_at, true)}</small>
                </li>
              ))}
            </ul>
          ) : (
            <p className="muted">No audit events yet.</p>
          )}
        </>
      )}
    </section>
  );
}
