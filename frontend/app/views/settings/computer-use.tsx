"use client";

import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Button } from "../../../components/ui";
import { api } from "../../api";
import { Badge, ErrorLine, errorText, type Notify } from "../../components/shared";
import { qk } from "../../query-keys";

export function ComputerUseGate({ notify }: { notify: Notify }) {
  const client = useQueryClient();
  const [busy, setBusy] = useState(false);
  const [originInput, setOriginInput] = useState("");
  const [hostLabel, setHostLabel] = useState("Local isolated browser");
  const [hostFingerprint, setHostFingerprint] = useState("");
  const [hostProfileId, setHostProfileId] = useState("continuum-local");
  const policy = useQuery({
    queryKey: [...qk.computerUse, "policy"],
    refetchInterval: 3000,
    queryFn: () =>
      api<{
        browserEnabled: boolean;
        desktopEnabled: boolean;
        allowWrites: boolean;
        allowDownloads: boolean;
        allowUploads: boolean;
        isolatedProfile: boolean;
        credentialMode: string;
        allowedOrigins: string[];
        allowedApps: string[];
        maxDownloadBytes: number;
        emergencyStop: boolean;
        stopReason?: string;
        policyVersion: number;
        pairedHosts: number;
        runtimeAvailable: boolean;
        runtimeError?: string;
        runtimeHosts?: {
          profileId: string;
          fingerprint: string;
          runtime: string;
          loopbackOnly: boolean;
        }[];
      }>("computer-use/policy"),
  });
  const hosts = useQuery({
    queryKey: [...qk.computerUse, "hosts"],
    refetchInterval: 3000,
    queryFn: () =>
      api<
        {
          id: string;
          label: string;
          profileId: string;
          status: string;
          browserAllowed: boolean;
          desktopAllowed: boolean;
        }[]
      >("computer-use/hosts"),
  });
  const p = policy.data;
  async function engageEmergencyStop() {
    setBusy(true);
    try {
      await api("computer-use/stop", "POST", { reason: "Owner engaged emergency stop from Settings" });
      await client.invalidateQueries({ queryKey: qk.computerUse });
      await client.invalidateQueries({ queryKey: qk.audit });
      notify("Computer-use emergency stop engaged");
    } catch (e) {
      notify(errorText(e));
    } finally {
      setBusy(false);
    }
  }
  async function clearEmergencyStop() {
    if (!p) return;
    setBusy(true);
    try {
      await api("computer-use/policy", "PUT", {
        browserEnabled: p.browserEnabled,
        desktopEnabled: p.desktopEnabled,
        allowWrites: p.allowWrites,
        allowDownloads: p.allowDownloads,
        allowUploads: p.allowUploads,
        isolatedProfile: true,
        credentialMode: "owner_takeover_only",
        allowedOrigins: Array.isArray(p.allowedOrigins) ? p.allowedOrigins : [],
        allowedApps: Array.isArray(p.allowedApps) ? p.allowedApps : [],
        maxDownloadBytes: p.maxDownloadBytes,
        clearEmergencyStop: true,
      });
      await client.invalidateQueries({ queryKey: qk.computerUse });
      notify("Computer-use emergency stop cleared; automation remains gated");
    } catch (e) {
      notify(errorText(e));
    } finally {
      setBusy(false);
    }
  }
  async function revokeHost(id: string) {
    setBusy(true);
    try {
      await api("computer-use/hosts/" + id, "DELETE");
      await client.invalidateQueries({ queryKey: qk.computerUse });
      notify("Trusted host revoked");
    } catch (e) {
      notify(errorText(e));
    } finally {
      setBusy(false);
    }
  }
  async function updatePolicy(patch: { browserEnabled?: boolean; allowWrites?: boolean; allowedOrigins?: string[] }, message: string) {
    if (!p) return;
    setBusy(true);
    try {
      await api("computer-use/policy", "PUT", {
        browserEnabled: patch.browserEnabled ?? p.browserEnabled,
        desktopEnabled: p.desktopEnabled,
        allowWrites: patch.allowWrites ?? p.allowWrites,
        allowDownloads: p.allowDownloads,
        allowUploads: p.allowUploads,
        isolatedProfile: true,
        credentialMode: "owner_takeover_only",
        allowedOrigins: patch.allowedOrigins ?? (Array.isArray(p.allowedOrigins) ? p.allowedOrigins : []),
        allowedApps: Array.isArray(p.allowedApps) ? p.allowedApps : [],
        maxDownloadBytes: p.maxDownloadBytes,
      });
      await client.invalidateQueries({ queryKey: qk.computerUse });
      notify(message);
    } catch (e) {
      notify(errorText(e));
    } finally {
      setBusy(false);
    }
  }
  async function pairHost(label: string, fingerprint: string, profileId: string) {
    setBusy(true);
    try {
      await api("computer-use/hosts", "POST", {
        label,
        fingerprint,
        profileId,
        browserAllowed: true,
        desktopAllowed: false,
      });
      setHostFingerprint("");
      await client.invalidateQueries({ queryKey: qk.computerUse });
      notify("Isolated browser host paired");
    } catch (e) {
      notify(errorText(e));
    } finally {
      setBusy(false);
    }
  }
  const activeHosts = Array.isArray(hosts.data) ? hosts.data.filter((h) => h.status === "paired") : [];
  const runtimeHosts = Array.isArray(p?.runtimeHosts) ? p.runtimeHosts : [];
  const allowedOrigins = Array.isArray(p?.allowedOrigins) ? p.allowedOrigins : [];
  return (
    <section className="settings-section stack" aria-label="Computer-use safety gate">
      <div className="inline">
        <h2>Computer-use safety gate</h2>
        {p && <Badge state={p.emergencyStop ? "error" : "ok"} />}
      </div>
      <p className="muted">
        Browser and desktop automation stay disabled by default. Approval modes (Ask, Local, Full) never auto-approve computer-use actions, and untrusted
        page or window text cannot grant authority.
      </p>
      <ErrorLine error={policy.error || hosts.error} />
      {p && (
        <>
          <dl className="health-grid">
            <div>
              <dt>Runtime status</dt>
              <dd>
                {p.runtimeAvailable ? (
                  <span role="status" className="pill state-ok">
                    <span />
                    Runtime ready
                  </span>
                ) : (
                  <span role="status" className="pill state-warning">
                    <span />
                    Runtime unavailable
                  </span>
                )}
              </dd>
            </div>
            <div>
              <dt>Emergency stop</dt>
              <dd>
                {p.emergencyStop ? (
                  <span role="status" className="pill state-error">
                    <span />
                    Emergency stop active
                  </span>
                ) : (
                  <span role="status" className="pill">
                    <span />
                    Clear
                  </span>
                )}
              </dd>
            </div>
            <div>
              <dt>Browser policy</dt>
              <dd>
                {p.browserEnabled ? "Browser enabled" : "Browser off"} · {p.allowWrites ? "Loopback submits on (manual approval)" : "Read-only (writes off)"}
              </dd>
            </div>
            <div>
              <dt>Automation status</dt>
              <dd>{p.emergencyStop ? "Emergency stop active" : p.browserEnabled && p.runtimeAvailable && p.allowWrites ? "Loopback inspect & submit ready" : p.browserEnabled && p.runtimeAvailable ? "Loopback inspect ready" : p.browserEnabled ? "Enabled (runtime unavailable)" : "Gated & disabled"}</dd>
            </div>
            <div>
              <dt>Profile &amp; credentials</dt>
              <dd>{p.isolatedProfile ? "Isolated profile" : "Unisolated"} · Owner takeover only</dd>
            </div>
            <div>
              <dt>Paired hosts</dt>
              <dd>{activeHosts.length}</dd>
            </div>
          </dl>
          {!p.runtimeAvailable && (
            <p className="muted">
              Start the isolated runner and check host pairing to enable loopback browser checks.
            </p>
          )}
          {p.emergencyStop && p.stopReason && (
            <p className="form-error" role="alert">
              {p.stopReason}
            </p>
          )}
          <div className="inline">
            <Button
              type="button"
              variant="outline"
              disabled={busy || p.emergencyStop}
              onClick={() => void updatePolicy({ browserEnabled: !p.browserEnabled }, p.browserEnabled ? "Browser inspection disabled" : "Browser inspection enabled (read-only loopback)")}
            >
              {p.browserEnabled ? "Disable browser inspection" : "Enable browser inspection"}
            </Button>
            <Button
              type="button"
              variant="outline"
              disabled={busy || p.emergencyStop || !p.browserEnabled}
              onClick={() => void updatePolicy({ allowWrites: !p.allowWrites }, p.allowWrites ? "Loopback form submits disabled" : "Loopback form submits enabled (manual approval required)")}
            >
              {p.allowWrites ? "Disable loopback form submits" : "Allow loopback form submits"}
            </Button>
            {!p.emergencyStop ? (
              <Button type="button" variant="danger" disabled={busy} onClick={() => void engageEmergencyStop()}>
                Engage emergency stop
              </Button>
            ) : (
              <Button type="button" variant="outline" disabled={busy} onClick={() => void clearEmergencyStop()}>
                Clear emergency stop
              </Button>
            )}
          </div>
          <div className="stack">
            <h3>Allowed loopback origins</h3>
            <p className="muted">Permits read-only inspection and manually approved form submissions only on explicitly authorized disposable loopback origins (e.g., http://127.0.0.1:43210). Writes stay off by default and always require manual approval. Remote CDP, public sites, authenticated cookies, downloads/uploads, and desktop tools remain disabled.</p>
            <form
              className="inline"
              onSubmit={(e) => {
                e.preventDefault();
                const value = originInput.trim();
                if (!value) return;
                setOriginInput("");
                void updatePolicy({ allowedOrigins: [...new Set([...allowedOrigins, value])] }, "Authorized origin saved");
              }}
            >
              <input
                type="url"
                aria-label="Allowed loopback origin"
                placeholder="http://127.0.0.1:43210"
                value={originInput}
                onChange={(e) => setOriginInput(e.target.value)}
                disabled={busy}
              />
              <Button type="submit" variant="outline" disabled={busy || !originInput.trim()}>
                Add origin
              </Button>
            </form>
            {allowedOrigins.length > 0 && (
              <ul className="history" aria-label="Allowed browser origins">
                {allowedOrigins.map((origin) => (
                  <li key={origin}>
                    <code>{origin}</code>
                    <Button
                      type="button"
                      variant="outline"
                      disabled={busy}
                      onClick={() => void updatePolicy({ allowedOrigins: allowedOrigins.filter((item) => item !== origin) }, "Removed authorized origin")}
                    >
                      Remove
                    </Button>
                  </li>
                ))}
              </ul>
            )}
          </div>
          <div className="stack">
            <h3>Isolated browser host pairing</h3>
            {p.runtimeError && <p className="muted">Runner probe: {p.runtimeError}</p>}
            {runtimeHosts.length > 0 && (
              <ul className="history" aria-label="Detected isolated browser runtimes">
                {runtimeHosts.map((rh) => {
                  const alreadyPaired = activeHosts.some((h) => h.profileId.toLowerCase() === rh.profileId.toLowerCase());
                  return (
                    <li key={rh.fingerprint + ":" + rh.profileId}>
                      <span>
                        <strong>{rh.runtime}</strong>{" "}
                        <small className="event-data">
                          <code>{rh.profileId}</code> · <code>{rh.fingerprint.slice(0, 12)}…</code>
                        </small>
                      </span>
                      {!alreadyPaired ? (
                        <Button type="button" variant="outline" disabled={busy || p.emergencyStop} onClick={() => void pairHost("Local isolated browser", rh.fingerprint, rh.profileId)}>
                          Pair detected host
                        </Button>
                      ) : (
                        <Badge state="ok" />
                      )}
                    </li>
                  );
                })}
              </ul>
            )}
            <form
              className="stack"
              onSubmit={(e) => {
                e.preventDefault();
                if (!hostLabel.trim() || !hostFingerprint.trim() || !hostProfileId.trim()) return;
                void pairHost(hostLabel.trim(), hostFingerprint.trim(), hostProfileId.trim());
              }}
            >
              <div className="inline">
                <input type="text" aria-label="Host label" placeholder="Local isolated browser" value={hostLabel} onChange={(e) => setHostLabel(e.target.value)} disabled={busy} />
                <input type="text" aria-label="Profile ID" placeholder="continuum-local" value={hostProfileId} onChange={(e) => setHostProfileId(e.target.value)} disabled={busy} />
              </div>
              <div className="inline">
                <input
                  type="text"
                  aria-label="Host SHA-256 fingerprint"
                  placeholder="64-character SHA-256 fingerprint"
                  value={hostFingerprint}
                  onChange={(e) => setHostFingerprint(e.target.value)}
                  disabled={busy}
                />
                <Button type="submit" variant="outline" disabled={busy || p.emergencyStop || !hostFingerprint.trim()}>
                  Pair host
                </Button>
              </div>
            </form>
          </div>
          {activeHosts.length > 0 && (
            <ul className="history" aria-label="Paired computer-use hosts">
              {activeHosts.map((h) => (
                <li key={h.id}>
                  <span>
                    <strong>{h.label}</strong>{" "}
                    <small className="event-data">
                      <code>{h.profileId}</code>
                    </small>
                  </span>
                  <Button type="button" variant="outline" disabled={busy} onClick={() => void revokeHost(h.id)}>
                    Revoke host
                  </Button>
                </li>
              ))}
            </ul>
          )}
        </>
      )}
    </section>
  );
}
