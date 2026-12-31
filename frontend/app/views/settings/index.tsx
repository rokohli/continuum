"use client";

import { useEffect, useState } from "react";
import { Choices } from "../../../components/choices";
import type { Notify } from "../../components/shared";
import { settingsSections, useAppNavigation } from "../../navigation";
import { AdvancedMonitoring, ProactiveSettings } from "../../proactive";
import { RetrievalLog } from "../agent-connections";
import { ComputerUseGate } from "./computer-use";
import { ConnectionsAndData, SetupChecklist } from "./connections";
import { SettingsDiagnostics, SystemHealth } from "./diagnostics";
import { SettingsView } from "./models";

export { ConnectionsAndData } from "./connections";

export function SettingsSections({
  accountId,
  demonstration,
  demo,
  logout,
  notify,
  appearance,
  updateAppearance,
}: {
  accountId: string;
  demonstration: boolean;
  demo: () => void;
  logout: () => void;
  notify: Notify;
  appearance: "system" | "dark" | "light";
  updateAppearance: (value: "system" | "dark" | "light") => void;
}) {
  const { settingsSection: section, location, replaceUrl } = useAppNavigation();
  const [focusFilesTick, setFocusFilesTick] = useState(0);
  useEffect(() => {
    if (location.hash === "#folders") {
      setFocusFilesTick((tick) => tick + 1);
      replaceUrl(location.pathname + location.search + "#connections");
    }
  }, [location.hash, location.pathname, location.search, replaceUrl]);
  const current = settingsSections.find((item) => item.id === section)!;
  return (
    <div className="settings-layout">
      <nav className="settings-nav" aria-label="Settings sections">
        <p className="eyebrow">Settings</p>
        {settingsSections.map((item) => (
          <a key={item.id} aria-current={section === item.id ? "location" : undefined} href={"#" + item.id}>
            {item.label}
          </a>
        ))}
      </nav>
      <div className="stack settings-sections">
        <header className="settings-intro">
          {demonstration && (
            <span className="pill demo-pill">
              <span /> Demo workspace
            </span>
          )}
          <h1>{current.label}</h1>
          <p>{current.description}</p>
        </header>
        {section === "monitoring" && <ProactiveSettings />}
        {section === "connections" && <ConnectionsAndData accountId={accountId} demo={demo} notify={notify} focusFilesTick={focusFilesTick} />}
        {section === "models" && <SettingsView logout={logout} notify={notify} models />}
        {section === "models-privacy" && (
          <>
            <section className="settings-section stack" aria-labelledby="appearance-heading">
              <h2 id="appearance-heading">Appearance</h2>
              <Choices
                label="Theme"
                value={appearance}
                onChange={(value) => updateAppearance(value as typeof appearance)}
                options={[
                  ["system", "Follow device"],
                  ["dark", "Dark"],
                  ["light", "Light"],
                ]}
              />
            </section>
            <SettingsView logout={logout} notify={notify} />
            <ComputerUseGate notify={notify} />
            <SystemHealth />
          </>
        )}
        {section === "setup" && <SetupChecklist />}
        {section === "advanced" && (
          <div className="stack">
            <AdvancedMonitoring />
            <SettingsDiagnostics accountId={accountId} />
            <section className="settings-section stack">
              <h2>Agent memory audit</h2>
              <p className="muted">
                <a href="#connections">Manage coding agent MCP access</a>
              </p>
              <RetrievalLog />
            </section>
          </div>
        )}
      </div>
    </div>
  );
}
