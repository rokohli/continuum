"use client";

import { useState, type FormEvent } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Choices } from "../../../components/choices";
import { Modal } from "../../../components/modal";
import { Button, Input } from "../../../components/ui";
import { api, type Settings } from "../../api";
import { Badge, ErrorLine, Field, errorText, type Notify } from "../../components/shared";
import { invalidateSettings, qk } from "../../query-keys";

type DiscoveredModel = {
  name: string;
  digest?: string;
  sizeBytes?: number;
  parameterSize?: string;
  family?: string;
  quantizationLevel?: string;
  contextLength?: number;
  embeddingLength?: number;
  fitsMemoryBudget: boolean;
  recommended?: boolean;
};
type StoredEmbeddingGroup = { model: string; dimensions: number; count: number };
type ModelLifecycle = {
  ollamaReachable: boolean;
  ollamaError?: string;
  ollamaEndpoint: string;
  memoryBudgetBytes: number;
  recommendedModel: string;
  chatModels: DiscoveredModel[];
  embeddingModels: DiscoveredModel[];
  selectedModel: { configured: string; effective: string; status: string; message: string };
  embedding: {
    configured: string;
    identity: string;
    status: string;
    dimension: number;
    totalSources: number;
    indexedSources: number;
    pendingSources: number;
    mismatchedSources: number;
    percent: number;
    activeJobs: number;
    failedJobs: number;
    lastError?: string;
    storedGroups: StoredEmbeddingGroup[];
    message: string;
  };
};
type SettingsWithLifecycle = Settings & { lifecycle?: ModelLifecycle };

function lifecycleBadgeState(status: string): string {
  switch (status) {
    case "ready":
    case "auto":
      return "ok";
    case "rebuilding":
      return "in_progress";
    case "partial":
    case "missing":
    case "none":
    case "off":
      return "warning";
    case "unreachable":
    case "remote_blocked":
    case "dimension_mismatch":
      return "error";
    case "cloud":
      return "observed";
    default:
      return "warning";
  }
}

function formatModelBytes(bytes?: number): string {
  if (!bytes || bytes <= 0) return "";
  if (bytes >= 1024 * 1024 * 1024) return (bytes / (1024 * 1024 * 1024)).toFixed(1) + " GiB";
  return Math.round(bytes / (1024 * 1024)) + " MiB";
}

export function SettingsView({ logout, notify, models = false }: { logout: () => void; notify: Notify; models?: boolean }) {
  const q = useQuery({ queryKey: qk.settings, queryFn: () => api<Settings>("settings") });
  const lifecycleQuery = useQuery({
    queryKey: [...qk.settings, "lifecycle"],
    queryFn: () => api<SettingsWithLifecycle>("settings?lifecycle=1"),
    enabled: models,
    refetchInterval: (query) => {
      const emb = query.state.data?.lifecycle?.embedding;
      return emb && (emb.status === "rebuilding" || emb.activeJobs > 0) ? 2000 : false;
    },
  });
  const client = useQueryClient();
  const usage = useQuery({
    queryKey: [...qk.diagnostics, "model-usage"],
    queryFn: () => api<{ models: { requests: number; tokens: number; reservedCents: number; failures: number } }>("diagnostics"),
    enabled: models,
  });
  const [error, setError] = useState(""),
    [busy, setBusy] = useState(false),
    [reindexing, setReindexing] = useState(false),
    [remove, setRemove] = useState(false);
  const settings = q.data;
  const lifecycle = lifecycleQuery.data?.lifecycle;
  const [customHours, setCustomHours] = useState<boolean>();
  const [modelDraft, setModelDraft] = useState<string>();
  const [embeddingDraft, setEmbeddingDraft] = useState<string>();
  const useCustomHours = customHours ?? !!q.data?.weekdayHours;
  const modelValue = modelDraft ?? settings?.model ?? "";
  const embeddingValue = embeddingDraft ?? settings?.embeddingModel ?? "";

  async function save(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    if (!settings) return;
    const { weekdayStart, weekdayEnd, ...values } = Object.fromEntries(new FormData(e.currentTarget));
    const numbers = ["retentionDays", "syncMinutes", "dailyCents", "codingMinutes"];
    const data = {
      ...settings,
      ...Object.fromEntries(Object.entries(values).map(([k, v]) => [k, numbers.includes(k) ? Number(v) : v])),
      weekdayHours: models ? settings.weekdayHours : useCustomHours ? { start: weekdayStart, end: weekdayEnd } : undefined,
      resetWeekdayHours: !models && !useCustomHours,
    };
    setBusy(true);
    setError("");
    try {
      await api("settings", "PATCH", data);
      setModelDraft(undefined);
      setEmbeddingDraft(undefined);
      await invalidateSettings(client);
      notify("Settings saved");
    } catch (e) {
      setError(errorText(e));
    } finally {
      setBusy(false);
    }
  }

  async function triggerReindex() {
    if (!settings || !embeddingValue.trim()) return;
    setReindexing(true);
    setError("");
    try {
      await api("settings", "PATCH", { ...settings, model: modelValue, embeddingModel: embeddingValue.trim(), reindex: true });
      setModelDraft(undefined);
      setEmbeddingDraft(undefined);
      await invalidateSettings(client);
      notify("Embedding reindex queued");
    } catch (e) {
      setError(errorText(e));
    } finally {
      setReindexing(false);
    }
  }

  return (
    <div className={models ? "source-settings-grid" : "stack"}>
      <section className="settings-section stack">
        <h2>{models ? "Inference and routing" : "Privacy and work hours"}</h2>
        <p className="muted">
          {models
            ? "Hosted reasoning uses per-request review. Private embeddings always run locally."
            : settings?.inference === "cloud"
              ? "Hosted reasoning is available with consent."
              : "Workspace processing stays local."}{" "}
          {!models && <a href="#models">Manage models</a>}
        </p>
        <ErrorLine error={q.error || error} />
        {settings && (
          <form className="stack" onSubmit={save}>
            {models ? (
              <>
                <Choices
                  label="Inference"
                  name="inference"
                  defaultValue={settings.inference}
                  options={[
                    ["ollama", "Local Ollama"],
                    ["cloud", "Hosted with consent"],
                    ["off", "Off"],
                  ]}
                />
                <section className="settings-form-group stack" aria-labelledby="model-configuration-title">
                  <div className="inline">
                    <h3 id="model-configuration-title">Model and budget</h3>
                    <Button type="button" variant="outline" disabled={lifecycleQuery.isFetching} onClick={() => void lifecycleQuery.refetch()}>
                      {lifecycleQuery.isFetching ? "Checking…" : "Refresh models"}
                    </Button>
                  </div>
                  <div className="form-grid">
                    <Field label="Reasoning model">
                      <Input
                        name="model"
                        value={modelValue}
                        onChange={(e) => setModelDraft(e.target.value)}
                        list="local-chat-models"
                        autoCorrect="off"
                        autoCapitalize="none"
                        spellCheck={false}
                        placeholder="Auto-select an installed Ollama model"
                      />
                    </Field>
                    <Field label="Ollama embedding model">
                      <Input
                        name="embeddingModel"
                        value={embeddingValue}
                        onChange={(e) => setEmbeddingDraft(e.target.value)}
                        list="local-embedding-models"
                        autoCorrect="off"
                        autoCapitalize="none"
                        spellCheck={false}
                        placeholder="None (keyword search only)"
                      />
                    </Field>
                    <Field label="Daily cloud budget (cents)">
                      <Input type="number" name="dailyCents" min={0} max={100000} defaultValue={settings.dailyCents} />
                    </Field>
                    <Field label="Sync interval (minutes)">
                      <Input type="number" name="syncMinutes" min={5} max={1440} defaultValue={settings.syncMinutes} />
                    </Field>
                  </div>
                  {lifecycle && (
                    <>
                      <datalist id="local-chat-models">
                        {lifecycle.chatModels.map((m) => (
                          <option key={m.name} value={m.name} />
                        ))}
                      </datalist>
                      <datalist id="local-embedding-models">
                        {lifecycle.embeddingModels.map((m) => (
                          <option key={m.name} value={m.name} />
                        ))}
                      </datalist>
                      {lifecycle.chatModels.length > 0 && (
                        <div className="stack" aria-label="Discovered chat models">
                          <span className="muted">Local chat models</span>
                          <div className="inline">
                            <Button type="button" variant={modelValue === "" ? "default" : "outline"} onClick={() => setModelDraft("")}>
                              Auto{lifecycle.recommendedModel ? ` (${lifecycle.recommendedModel})` : ""}
                            </Button>
                            {lifecycle.chatModels.map((m) => {
                              const size = formatModelBytes(m.sizeBytes);
                              return (
                                <Button key={m.name} type="button" variant={modelValue === m.name ? "default" : "outline"} onClick={() => setModelDraft(m.name)}>
                                  {m.name}
                                  {size ? " · " + size : ""}
                                  {m.recommended ? " · Recommended" : !m.fitsMemoryBudget ? " · Above RAM budget" : ""}
                                </Button>
                              );
                            })}
                          </div>
                        </div>
                      )}
                      {lifecycle.embeddingModels.length > 0 && (
                        <div className="stack" aria-label="Discovered embedding models">
                          <span className="muted">Local embedding models</span>
                          <div className="inline">
                            {lifecycle.embeddingModels.map((m) => {
                              const size = formatModelBytes(m.sizeBytes);
                              return (
                                <Button
                                  key={m.name}
                                  type="button"
                                  variant={embeddingValue === m.name ? "default" : "outline"}
                                  onClick={() => setEmbeddingDraft(m.name)}
                                >
                                  {m.name}
                                  {size ? " · " + size : ""}
                                  {m.embeddingLength ? ` · ${m.embeddingLength}d` : ""}
                                </Button>
                              );
                            })}
                            <Button type="button" variant={embeddingValue === "" ? "default" : "outline"} onClick={() => setEmbeddingDraft("")}>
                              Keyword only
                            </Button>
                          </div>
                        </div>
                      )}
                    </>
                  )}
                </section>
                <section className="settings-form-group stack" aria-labelledby="coding-preferences-title">
                  <h3 id="coding-preferences-title">Coding runs</h3>
                  <Choices
                    label="Default provider"
                    name="codingProvider"
                    defaultValue={settings.codingProvider}
                    options={[
                      ["auto", "Automatic with approved fallback"],
                      ["codex", "OpenAI Codex"],
                      ["claude", "Claude Code"],
                    ]}
                  />
                  <Field label="Autonomous run limit (minutes)">
                    <Input type="number" name="codingMinutes" min={1} max={30} defaultValue={settings.codingMinutes} />
                  </Field>
                </section>
              </>
            ) : (
              <>
                <div className="form-grid">
                  <Field label="Time zone">
                    <Input name="timezone" defaultValue={settings.timezone} required />
                  </Field>
                  <Field label="Data retention (days)">
                    <Input type="number" name="retentionDays" min={7} max={3650} defaultValue={settings.retentionDays} />
                  </Field>
                </div>
                <Choices
                  label="Approval mode"
                  name="approvalPolicy"
                  defaultValue={settings.approvalPolicy ?? "ask"}
                  options={[
                    ["ask", "Ask before every action"],
                    ["local", "Approve local changes and drafts"],
                    ["full", "Full approval, including external actions"],
                  ]}
                />
                <fieldset className="stack">
                  <legend>Project work hours</legend>
                  <label className="check">
                    <input type="checkbox" checked={useCustomHours} onChange={(event) => setCustomHours(event.target.checked)} /> Use custom weekday hours
                  </label>
                  {useCustomHours ? (
                    <div className="form-grid">
                      <Field label="Weekday start">
                        <Input type="time" name="weekdayStart" defaultValue={settings.weekdayHours?.start ?? "09:00"} required />
                      </Field>
                      <Field label="Weekday end">
                        <Input type="time" name="weekdayEnd" defaultValue={settings.weekdayHours?.end ?? "17:00"} required />
                      </Field>
                    </div>
                  ) : (
                    <p className="muted">Default weekday hours are 09:00–17:00.</p>
                  )}
                </fieldset>
                <p className="muted">Home uses these hours when finding a time for project work.</p>
              </>
            )}
            <div>
              <Button type="submit" disabled={busy}>
                Save settings
              </Button>
            </div>
          </form>
        )}
      </section>
      {models ? (
        <aside className="settings-inspector stack" aria-label="Model usage">
          <h2>
            Usage today <small>· UTC</small>
          </h2>
          <ErrorLine error={usage.error} />
          {usage.isPending && <p role="status">Loading usage…</p>}
          {usage.data?.models && settings && (
            <div className="stack">
              <label htmlFor="cloud-budget">
                Daily cloud budget · {usage.data.models.reservedCents}¢ / {settings.dailyCents}¢
              </label>
              <progress id="cloud-budget" max={Math.max(1, settings.dailyCents)} value={Math.min(usage.data.models.reservedCents, settings.dailyCents)} />
            </div>
          )}
          {usage.data?.models && (
            <dl className="model-usage">
              <div>
                <dt>Requests</dt>
                <dd>{usage.data.models.requests}</dd>
              </div>
              <div>
                <dt>Tokens</dt>
                <dd>{usage.data.models.tokens.toLocaleString()}</dd>
              </div>
              <div>
                <dt>Reserved cloud budget</dt>
                <dd>{(usage.data.models.reservedCents / 100).toLocaleString("en-US", { style: "currency", currency: "USD" })}</dd>
              </div>
              <div>
                <dt>Failed requests</dt>
                <dd>{usage.data.models.failures}</dd>
              </div>
            </dl>
          )}
          <section className="settings-form-group stack" aria-labelledby="local-lifecycle-title">
            <div className="inline">
              <h2 id="local-lifecycle-title">Local models &amp; embeddings</h2>
              {lifecycle && <Badge state={lifecycle.ollamaReachable ? "ok" : "error"} />}
            </div>
            <ErrorLine error={lifecycleQuery.error} />
            {lifecycleQuery.isPending && <p role="status">Checking local Ollama…</p>}
            {lifecycle && (
              <>
                <dl className="model-usage">
                  <div>
                    <dt>Ollama endpoint</dt>
                    <dd>
                      <code>{lifecycle.ollamaEndpoint}</code>
                    </dd>
                  </div>
                  {lifecycle.memoryBudgetBytes > 0 && (
                    <div>
                      <dt>Soft RAM budget</dt>
                      <dd>{formatModelBytes(lifecycle.memoryBudgetBytes)}</dd>
                    </div>
                  )}
                  <div>
                    <dt>Reasoning model</dt>
                    <dd>
                      {lifecycle.selectedModel.effective || lifecycle.selectedModel.configured || "—"}{" "}
                      <Badge state={lifecycleBadgeState(lifecycle.selectedModel.status)} />
                    </dd>
                  </div>
                  <div>
                    <dt>Embedding status</dt>
                    <dd>
                      <Badge state={lifecycleBadgeState(lifecycle.embedding.status)} />
                    </dd>
                  </div>
                  <div>
                    <dt>Embedding identity</dt>
                    <dd>
                      <code>{lifecycle.embedding.identity || "None"}</code>
                    </dd>
                  </div>
                  <div>
                    <dt>Vector dimension</dt>
                    <dd>{lifecycle.embedding.dimension > 0 ? `${lifecycle.embedding.dimension} dims` : "—"}</dd>
                  </div>
                  <div>
                    <dt>Indexed sources</dt>
                    <dd>
                      {lifecycle.embedding.indexedSources} / {lifecycle.embedding.totalSources}
                    </dd>
                  </div>
                </dl>
                <p className="muted" role="status" aria-live="polite">
                  {lifecycle.selectedModel.message} {lifecycle.embedding.message}
                </p>
                {lifecycle.embedding.lastError && (
                  <p className="form-error" role="alert">
                    Last embed error: {lifecycle.embedding.lastError}
                  </p>
                )}
                {lifecycle.embedding.configured && lifecycle.embedding.totalSources > 0 && (
                  <div className="stack">
                    <label htmlFor="embedding-reindex-progress">
                      Embedding index · {lifecycle.embedding.indexedSources} / {lifecycle.embedding.totalSources} ({lifecycle.embedding.percent}%)
                    </label>
                    <progress
                      id="embedding-reindex-progress"
                      max={Math.max(1, lifecycle.embedding.totalSources)}
                      value={Math.min(lifecycle.embedding.indexedSources, lifecycle.embedding.totalSources)}
                    />
                  </div>
                )}
                {embeddingValue.trim() && (
                  <div>
                    <Button type="button" variant="outline" disabled={reindexing || busy} onClick={() => void triggerReindex()}>
                      {reindexing ? "Queueing reindex…" : "Rebuild embeddings"}
                    </Button>
                  </div>
                )}
                {lifecycle.embedding.storedGroups.length > 0 && (
                  <div className="stack">
                    <h3>Stored vector indexes</h3>
                    <ul className="history" aria-label="Stored vector indexes">
                      {lifecycle.embedding.storedGroups.map((g) => (
                        <li key={g.model + ":" + g.dimensions}>
                          <span>
                            <code>{g.model}</code>
                          </span>
                          <small>
                            {g.dimensions}d · {g.count} sources
                          </small>
                        </li>
                      ))}
                    </ul>
                  </div>
                )}
              </>
            )}
          </section>
        </aside>
      ) : (
        <section className="settings-section stack" id="account">
          <h2>Account</h2>
          <div className="inline">
            <Button variant="outline" onClick={logout}>
              Sign out
            </Button>
            <Button variant="danger" onClick={() => setRemove(true)}>
              Delete account
            </Button>
          </div>
        </section>
      )}
      {remove && (
        <Modal title="Delete local account" close={() => setRemove(false)}>
          <form
            className="stack"
            onSubmit={async (e) => {
              e.preventDefault();
              const confirmation = new FormData(e.currentTarget).get("confirmation");
              setBusy(true);
              try {
                await api("me", "DELETE", { confirmation });
                client.clear();
                window.location.assign("/");
              } catch (e) {
                notify(errorText(e));
                setBusy(false);
              }
            }}
          >
            <p>This permanently deletes this account and its database records.</p>
            <Field label="Type DELETE to confirm">
              <Input name="confirmation" required />
            </Field>
            <Button variant="danger" type="submit" disabled={busy}>
              Delete account and data
            </Button>
          </form>
        </Modal>
      )}
    </div>
  );
}
