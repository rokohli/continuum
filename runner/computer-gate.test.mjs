import assert from "node:assert/strict";
import { test } from "node:test";
import {
  isComputerUseTool,
  isIsolatedProfileId,
  redactComputerUseReceipt,
  sanitizeComputerUseEnv,
  validateComputerUseDispatch,
} from "./computer-gate.mjs";

const basePolicy = {
  browserEnabled: true,
  desktopEnabled: true,
  allowWrites: true,
  allowDownloads: false,
  allowUploads: false,
  isolatedProfile: true,
  credentialMode: "owner_takeover_only",
  allowedOrigins: ["https://app.example.test"],
  allowedApps: ["com.example.notes"],
  policyVersion: 3,
  emergencyStop: false,
  host: {
    id: "11111111-1111-4111-8111-111111111111",
    status: "paired",
    fingerprint: "a".repeat(64),
    browserAllowed: true,
    desktopAllowed: true,
    profileId: "continuum-work",
  },
};

test("computer-use gate blocks missing policy, emergency stop, revoked host, and personal profiles", () => {
  assert.equal(isComputerUseTool("browser.navigate"), true);
  assert.equal(isComputerUseTool("desktop.click"), true);
  assert.equal(isComputerUseTool("coding.run"), false);

  assert.equal(validateComputerUseDispatch({ action: { tool: "browser.inspect" } }).allowed, false);

  const stopped = validateComputerUseDispatch(
    { action: { tool: "browser.inspect", mode: "browser", destination: "https://app.example.test/home", hostId: basePolicy.host.id } },
    { ...basePolicy, emergencyStop: true },
  );
  assert.equal(stopped.allowed, false);
  assert.match(stopped.reason, /emergency stop/i);

  const revoked = validateComputerUseDispatch(
    { action: { tool: "browser.inspect", mode: "browser", destination: "https://app.example.test/home", hostId: basePolicy.host.id } },
    { ...basePolicy, host: { ...basePolicy.host, status: "revoked" } },
  );
  assert.equal(revoked.allowed, false);

  assert.equal(isIsolatedProfileId("/Users/me/Library/Application Support/Google/Chrome/Default"), false);
  assert.equal(isIsolatedProfileId("continuum-work"), true);

  const badProfile = validateComputerUseDispatch(
    { action: { tool: "browser.inspect", mode: "browser", destination: "https://app.example.test/home", hostId: basePolicy.host.id, profileId: "Default Profile" } },
    basePolicy,
  );
  assert.equal(badProfile.allowed, false);
});

test("computer-use gate blocks out-of-scope origins, privileged apps, unsealed writes, and unsafe transfers", () => {
  const outOfScope = validateComputerUseDispatch(
    { action: { tool: "browser.inspect", mode: "browser", destination: "https://evil.example.test/login", hostId: basePolicy.host.id } },
    basePolicy,
  );
  assert.equal(outOfScope.allowed, false);

  const privilegedApp = validateComputerUseDispatch(
    { action: { tool: "desktop.inspect", mode: "desktop", destination: "com.apple.Terminal", hostId: basePolicy.host.id } },
    basePolicy,
  );
  assert.equal(privilegedApp.allowed, false);

  const unsealedWrite = validateComputerUseDispatch(
    { action: { tool: "browser.submit", mode: "browser", actionKind: "write", destination: "https://app.example.test/form", hostId: basePolicy.host.id } },
    basePolicy,
  );
  assert.equal(unsealedWrite.allowed, false);

  const blockedUpload = validateComputerUseDispatch(
    { action: { tool: "browser.upload", mode: "browser", actionKind: "write", destination: "https://app.example.test/form", hostId: basePolicy.host.id, approvalHash: "b".repeat(64), sealedPolicyVersion: 3, uploadPath: "../secret.sh" } },
    basePolicy,
  );
  assert.equal(blockedUpload.allowed, false);

  const validRead = validateComputerUseDispatch(
    { action: { tool: "browser.inspect", mode: "browser", actionKind: "read", destination: "https://app.example.test/form", hostId: basePolicy.host.id, profileId: "continuum-work" } },
    basePolicy,
  );
  assert.equal(validRead.allowed, true);
  assert.equal(validRead.runtimeEnabled, false);
});

test("computer-use env sanitizer and receipt redactor strip secrets, cookies, and screenshots", () => {
  const cleanEnv = sanitizeComputerUseEnv({
    PATH: "/usr/bin",
    CONTINUUM_KEY: "super-secret",
    POSTGRES_PASSWORD: "db-password",
    OPENAI_API_KEY: "sk-1234567890",
    COOKIE: "session=abc",
  });
  assert.deepEqual(cleanEnv, { PATH: "/usr/bin" });

  const scrubbed = redactComputerUseReceipt({
    status: "failed",
    result: {
      url: "http://127.0.0.1:43210/callback?client_secret=violet-17&auth_token=amber-99&id_token=rose-11&apikey=k-22&sig=s-33&view=ok",
      text: "See http://127.0.0.1/cb?client%5Fsecret=enc-secret-1 and http://127.0.0.1/cb#client_secret=frag-secret-2 and http://127.0.0.1/#/callback?client_secret=hash-route-secret-3 and http://127.0.0.1/#/releases/42 and http://127.0.0.1/ok?view=release",
      error: "Cookie: session=xyz; password=hunter2; https://x.test/?token=abc123&auth_token=def456",
      screenshot: "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR4nGNgYAAAAAMAASsJTYQAAAAASUVORK5CYII=",
      password: "raw-password",
    },
  });
  assert.doesNotMatch(scrubbed.result.url, /violet-17|amber-99|rose-11|k-22|s-33/);
  assert.match(scrubbed.result.url, /view=ok/);
  assert.doesNotMatch(scrubbed.result.text, /enc-secret-1|frag-secret-2|hash-route-secret-3/);
  assert.match(scrubbed.result.text, /#\/releases\/42/);
  assert.match(scrubbed.result.text, /view=release/);
  assert.equal(scrubbed.result.password, "[REDACTED]");
  assert.equal(scrubbed.result.screenshot, "[REDACTED]");
  assert.doesNotMatch(scrubbed.result.error, /hunter2|abc123|def456|session=xyz/);

  const submitScrubbed = redactComputerUseReceipt({
    status: "verified",
    result: {
      resultUrl: "http://127.0.0.1:43210/done?token=secret-url-tok&ok=1",
      submittedFields: { name: "Ada", api_key: "sk-hidden-value", note: "Email ada@example.test ok" },
    },
  });
  assert.doesNotMatch(submitScrubbed.result.resultUrl, /secret-url-tok/);
  assert.match(submitScrubbed.result.resultUrl, /ok=1/);
  assert.equal(submitScrubbed.result.submittedFields.name, "Ada");
  assert.equal(submitScrubbed.result.submittedFields.api_key, "[REDACTED]");
  assert.doesNotMatch(submitScrubbed.result.submittedFields.note, /ada@example\.test/);
});

test("computer-use gate enforces Slice 2 browser.submit allowWrites, loopback, seal, and observation binding", () => {
  const fp = "a".repeat(64);
  const obsId = "22222222-2222-4222-8222-222222222222";
  const runtime = {
    available: true,
    loopbackOnly: true,
    hosts: [{ profileId: "continuum-work", fingerprint: fp, runtime: "playwright-core/1.65.1", loopbackOnly: true }],
  };
  const loopbackPolicy = {
    ...basePolicy,
    allowedOrigins: ["http://127.0.0.1:43210", "https://app.example.test"],
  };
  const validReq = {
    kind: "browser-submit",
    action: {
      tool: "browser.submit",
      mode: "browser",
      actionKind: "write",
      operation: "submit",
      destination: "http://127.0.0.1:43210/form",
      targetSelector: "form#feedback",
      observationRunId: obsId,
      domHash: "c".repeat(64),
      approvalHash: "d".repeat(64),
      sealedPolicyVersion: 3,
      hostId: basePolicy.host.id,
      profileId: "continuum-work",
    },
    policy: loopbackPolicy,
  };
  assert.deepEqual(validateComputerUseDispatch(validReq, null, runtime), { allowed: true, runtimeEnabled: true, reason: "" });
  assert.equal(validateComputerUseDispatch({ ...validReq, policy: { ...loopbackPolicy, allowWrites: false } }, null, runtime).allowed, false);
  assert.equal(validateComputerUseDispatch({ ...validReq, action: { ...validReq.action, destination: "https://app.example.test/form" } }, null, runtime).allowed, false);
  assert.equal(validateComputerUseDispatch({ ...validReq, action: { ...validReq.action, destination: "http://127.0.0.1:43210/form?token=abc" } }, null, runtime).allowed, false);
  assert.equal(validateComputerUseDispatch({ ...validReq, action: { ...validReq.action, domHash: "" } }, null, runtime).allowed, false);
  assert.equal(validateComputerUseDispatch({ ...validReq, action: { ...validReq.action, observationRunId: "not-a-uuid" } }, null, runtime).allowed, false);
  assert.equal(validateComputerUseDispatch({ ...validReq, action: { ...validReq.action, targetSelector: "" } }, null, runtime).allowed, false);
  assert.equal(validateComputerUseDispatch({ ...validReq, action: { ...validReq.action, sealedPolicyVersion: 2 } }, null, runtime).allowed, false);
  assert.equal(validateComputerUseDispatch(validReq, null, { available: false, hosts: [] }).runtimeEnabled, false);
});
