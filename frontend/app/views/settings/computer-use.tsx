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
  const policy = useQuery({
    queryKey: [...qk.computerUse, "policy"],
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
      }>("computer-use/policy"),
  });
  const hosts = useQuery({
    queryKey: [...qk.computerUse, "hosts"],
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
        allowedOrigins: p.allowedOrigins,
        allowedApps: p.allowedApps,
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
  const activeHosts = hosts.data?.filter((h) => h.status === "paired") ?? [];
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
              <dt>Automation status</dt>
              <dd>{p.emergencyStop ? "Emergency stop active" : p.runtimeAvailable ? "Enabled" : "Gated & disabled"}</dd>
            </div>
            <div>
              <dt>Browser / Desktop</dt>
              <dd>
                {p.browserEnabled ? "Browser enabled" : "Browser off"} · {p.desktopEnabled ? "Desktop enabled" : "Desktop off"}
              </dd>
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
          {p.emergencyStop && p.stopReason && (
            <p className="form-error" role="alert">
              {p.stopReason}
            </p>
          )}
          <div className="inline">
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
