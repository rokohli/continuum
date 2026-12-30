// Enforced pre-enablement computer-use security gate and receipt redaction for runner/host.mjs (P0-08).

const BLOCKED_APPS = new Set([
  "terminal", "iterm", "iterm2", "com.apple.terminal", "com.googlecode.iterm2",
  "sudo", "su", "osascript", "bash", "zsh", "sh", "powershell", "pwsh", "cmd", "cmd.exe",
  "regedit", "taskmgr", "keychain", "keychain access", "com.apple.keychainaccess",
  "system settings", "system preferences", "com.apple.systempreferences",
  "1password", "com.1password.1password", "bitwarden", "lastpass", "keepass", "keepassxc", "dashlane",
  "gnome-terminal", "konsole", "xdg-open",
]);

const BLOCKED_PROFILE_MARKERS = [
  "google/chrome", "mozilla/firefox", "library/safari", "microsoft/edge",
  "bravesoftware", "user data", "default profile", ".config/chromium", ".config/google-chrome",
];

const BLOCKED_TRANSFER_EXTS = new Set([
  ".app", ".bat", ".cmd", ".com", ".cpl", ".csh", ".dll", ".dmg", ".exe", ".hta",
  ".jar", ".js", ".jse", ".ksh", ".mjs", ".msi", ".msp", ".pkg", ".ps1", ".psm1",
  ".py", ".rb", ".scr", ".sh", ".vbe", ".vbs", ".wsf", ".zsh", ".bash",
]);

const SLICE1_INSPECT_TOOL = "browser.inspect";
const SLICE2_SUBMIT_TOOL = "browser.submit";
const UUID_RE = /^[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}$/i;

export const SENSITIVE_URL_PARAM_RE = /^(?:token|access_token|refresh_token|id_token|auth_token|code|key|api_key|apikey|secret|client_secret|password|passwd|auth|authorization|session|session_id|sessionid|cookie|otp|mfa|passcode|credential|creds|sig|signature|bearer)$/i;
export const SENSITIVE_FORM_FIELD_RE = /(?:password|passwd|secret|token|cookie|otp|mfa|passcode|cvv|cvc|ssn|card|private[\s_-]*key|api[\s_-]*key|credential|authorization|screenshot)/i;

export function canonicalOrigin(raw) {
  const s = String(raw ?? "").trim();
  if (!s || s.includes("*")) return "";
  let parsed;
  try {
    parsed = new URL(s);
  } catch {
    return "";
  }
  if (parsed.username || parsed.password || parsed.search || parsed.hash) return "";
  if (parsed.pathname && parsed.pathname !== "/") return "";
  if (parsed.protocol !== "http:" && parsed.protocol !== "https:") return "";
  return parsed.origin.toLowerCase();
}

export function hasSensitiveFragment(rawHash) {
  const raw = String(rawHash ?? "").replace(/^#/, "");
  if (!raw) return false;
  const qIdx = raw.indexOf("?");
  const candidates = qIdx >= 0 ? [raw, raw.slice(qIdx + 1)] : [raw];
  for (const candidate of candidates) {
    const params = new URLSearchParams(candidate);
    for (const key of params.keys()) {
      if (SENSITIVE_URL_PARAM_RE.test(key.trim())) return true;
    }
  }
  return false;
}

const STRIPPED_ENV_KEYS = new Set([
  "CONTINUUM_KEY", "POSTGRES_PASSWORD", "DATABASE_URL", "CLOUD_MODEL_KEY",
  "OPENAI_API_KEY", "ANTHROPIC_API_KEY", "XAI_API_KEY", "GEMINI_API_KEY",
  "GITHUB_CLIENT_SECRET", "GOOGLE_CLIENT_SECRET", "GMAIL_CLIENT_SECRET",
  "CALENDAR_CLIENT_SECRET", "CODING_LOCAL_REPOS", "COOKIE", "SESSION_SECRET",
]);

const SAFE_PROFILE_RE = /^continuum-[a-z0-9][a-z0-9_-]{1,62}$/;
const SHA256_HEX_RE = /^[0-9a-f]{64}$/i;

export function isComputerUseTool(tool) {
  const lower = String(tool ?? "").trim().toLowerCase();
  return lower.startsWith("browser.") || lower.startsWith("desktop.") || lower.startsWith("computer.");
}

export function isLoopbackHostname(hostname) {
  const h = String(hostname ?? "").trim().toLowerCase().replace(/^\[|\]$/g, "");
  return h === "localhost" || h === "127.0.0.1" || h === "::1";
}

export function isIsolatedProfileId(profileId) {
  const raw = String(profileId ?? "").trim();
  if (!raw || raw.includes("..") || /[/\\]/.test(raw)) return false;
  const lower = raw.toLowerCase();
  if (BLOCKED_PROFILE_MARKERS.some(m => lower.includes(m))) return false;
  return SAFE_PROFILE_RE.test(lower);
}

export function sanitizeComputerUseEnv(env = process.env) {
  const clean = {};
  for (const [k, v] of Object.entries(env)) {
    if (v === undefined) continue;
    const upper = k.toUpperCase();
    if (STRIPPED_ENV_KEYS.has(upper) || /(?:SECRET|TOKEN|PASSWORD|COOKIE|PRIVATE_KEY|API_KEY)/.test(upper)) {
      continue;
    }
    clean[k] = v;
  }
  return clean;
}

const URL_IN_TEXT_RE = /https?:\/\/[^\s"'<>]+/gi;

export function redactComputerUseText(raw, maxLen = 400) {
  let s = String(raw ?? "").trim();
  if (!s) return "";
  // Parse embedded URLs first so percent-encoded query keys and fragment secrets are redacted.
  s = s.replace(URL_IN_TEXT_RE, match => {
    let trimmed = match;
    let suffix = "";
    while (trimmed.length > 0 && ".,);!?".includes(trimmed[trimmed.length - 1])) {
      suffix = trimmed[trimmed.length - 1] + suffix;
      trimmed = trimmed.slice(0, -1);
    }
    const scrubbed = redactComputerUseURL(trimmed, 2048);
    return scrubbed ? scrubbed + suffix : match;
  });
  s = s.replace(/data:image\/[a-z0-9.+-]+;base64,[A-Za-z0-9+/=]{16,}/gi, "[REDACTED_IMAGE]");
  s = s.replace(/\b(cookie|set-cookie)\s*[:=]\s*[^\r\n]+/gim, "$1: [REDACTED]");
  s = s.replace(/\b(authorization|x-api-key|x-auth-token)\s*[:=]\s*[^\r\n]+/gim, "$1: [REDACTED]");
  s = s.replace(/\b(bearer|basic)\s+[A-Za-z0-9._~+/=-]{8,}/gi, "$1 [REDACTED]");
  s = s.replace(/\b(sk|ghp|gho|ghu|ghs|ghr|github_pat|xai|ctm|ya29|AIza|cu)[A-Za-z0-9_-]{8,}/g, "[REDACTED_TOKEN]");
  s = s.replace(/\b(password|passwd|passcode|otp|mfa_code|pin|cvv|cvc|ssn|session_id|sessionid|cookie|secret|api_key|token)\s*[:=]\s*("[^"]*"|'[^']*'|[^\s,;]+)/gi, "$1=[REDACTED]");
  s = s.replace(/([?&](?:token|access_token|refresh_token|id_token|auth_token|code|key|api_key|apikey|secret|client_secret|password|passwd|auth|authorization|session|session_id|sessionid|cookie|otp|mfa|passcode|credential|creds|sig|signature|bearer)=)[^&\s"']+/gi, "$1[REDACTED]");
  s = s.replace(/[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}/g, "[REDACTED_EMAIL]");
  const limit = Number.isFinite(maxLen) && maxLen > 0 ? Math.min(maxLen, 8000) : 400;
  return s.slice(0, limit);
}

export function redactComputerUseURL(raw, maxLen = 512) {
  let parsed;
  try {
    parsed = new URL(String(raw ?? "").trim());
  } catch {
    return "";
  }
  if (parsed.username || parsed.password) {
    parsed.username = "";
    parsed.password = "";
  }
  for (const key of [...parsed.searchParams.keys()]) {
    if (SENSITIVE_URL_PARAM_RE.test(key.trim())) {
      parsed.searchParams.set(key, "[REDACTED]");
    }
  }
  if (parsed.hash) {
    const rawFrag = parsed.hash.slice(1);
    if (rawFrag === "" || hasSensitiveFragment(parsed.hash)) {
      parsed.hash = "";
    }
  }
  return parsed.toString().slice(0, maxLen);
}

export function redactComputerUseReceipt(receipt) {
  if (!receipt || typeof receipt !== "object") return receipt;
  const clone = structuredClone(receipt);
  const scrub = (node, keyName = "") => {
    if (typeof node === "string") {
      if (SENSITIVE_FORM_FIELD_RE.test(keyName)) {
        return "[REDACTED]";
      }
      if (keyName === "url" || keyName === "resultUrl") {
        return redactComputerUseURL(node);
      }
      const limit = keyName === "text" || keyName === "excerpt" ? 4000 : 400;
      return redactComputerUseText(node, limit);
    }
    if (Array.isArray(node)) {
      return node.map(item => scrub(item, keyName));
    }
    if (node && typeof node === "object") {
      const out = {};
      for (const [k, v] of Object.entries(node)) {
        out[k] = scrub(v, k);
      }
      return out;
    }
    return node;
  };
  return scrub(clone);
}

export function validateComputerUseDispatch(request, policy = null, runtime = null) {
  if (!request || typeof request !== "object") {
    return { allowed: false, reason: "Invalid computer-use request" };
  }
  const action = request.action && typeof request.action === "object" ? request.action : {};
  const tool = String(action.tool ?? request.tool ?? "").trim();
  const mode = String(action.mode ?? (tool.startsWith("desktop.") ? "desktop" : "browser")).trim().toLowerCase();
  const gate = policy ?? request.policy;
  if (!gate || typeof gate !== "object") {
    return { allowed: false, reason: "Computer-use capability policy is missing or disabled" };
  }
  if (gate.emergencyStop) {
    return { allowed: false, reason: "Computer-use emergency stop is active" };
  }
  if (gate.credentialMode !== "owner_takeover_only") {
    return { allowed: false, reason: "Credential policy must remain owner_takeover_only" };
  }
  if (gate.isolatedProfile !== true) {
    return { allowed: false, reason: "Browser automation requires an isolated profile" };
  }
  const host = gate.host;
  if (!host || host.status !== "paired" || !SHA256_HEX_RE.test(String(host.fingerprint ?? "")) ||
      String(action.hostId ?? "") !== String(host.id ?? "")) {
    return { allowed: false, reason: "Trusted host is unpaired, revoked, or mismatched" };
  }
  if (mode === "browser") {
    if (!gate.browserEnabled || !host.browserAllowed) {
      return { allowed: false, reason: "Browser automation is disabled by policy or host pairing" };
    }
    const profileId = String(action.profileId ?? host.profileId ?? "");
    if (!isIsolatedProfileId(profileId) || profileId !== host.profileId) {
      return { allowed: false, reason: "Personal or unpinned browser profiles are blocked" };
    }
    let parsed;
    try {
      parsed = new URL(String(action.destination ?? ""));
    } catch {
      return { allowed: false, reason: "Invalid browser destination URL" };
    }
    if (parsed.username || parsed.password) {
      return { allowed: false, reason: "Embedded URL credentials are blocked" };
    }
    if (request.kind === "browser-inspect" || request.kind === "browser-submit") {
      for (const key of parsed.searchParams.keys()) {
        if (SENSITIVE_URL_PARAM_RE.test(key.trim())) {
          return { allowed: false, reason: "Credential-bearing URL query parameters are blocked" };
        }
      }
      if (hasSensitiveFragment(parsed.hash)) {
        return { allowed: false, reason: "Credential-bearing URL fragment parameters are blocked" };
      }
    }
    const isLoopback = isLoopbackHostname(parsed.hostname);
    if (parsed.protocol !== "https:" && !(parsed.protocol === "http:" && isLoopback)) {
      return { allowed: false, reason: "Browser destination scheme is blocked" };
    }
    const origins = Array.isArray(gate.allowedOrigins) ? gate.allowedOrigins.map(canonicalOrigin).filter(Boolean) : [];
    if (!origins.includes(parsed.origin.toLowerCase())) {
      return { allowed: false, reason: `Origin ${parsed.origin} is outside the approved site allowlist` };
    }
    if ((request.kind === "browser-inspect" || request.kind === "browser-submit") && !isLoopback) {
      return { allowed: false, reason: "Loopback browser automation supports loopback fixture origins only" };
    }
  } else if (mode === "desktop") {
    if (!gate.desktopEnabled || !host.desktopAllowed) {
      return { allowed: false, reason: "Desktop computer use is disabled by policy or host pairing" };
    }
    const appId = String(action.destination ?? "").trim().toLowerCase();
    if (!appId || BLOCKED_APPS.has(appId)) {
      return { allowed: false, reason: "Target application is privileged or blocked" };
    }
    const apps = Array.isArray(gate.allowedApps) ? gate.allowedApps.map(a => String(a).toLowerCase()) : [];
    if (!apps.includes(appId)) {
      return { allowed: false, reason: `Application ${appId} is outside the approved allowlist` };
    }
  } else {
    return { allowed: false, reason: "Unsupported computer-use mode" };
  }

  const isWrite = String(action.actionKind ?? "").toLowerCase() === "write";
  if (isWrite) {
    if (!gate.allowWrites) {
      return { allowed: false, reason: "Consequential computer-use writes are disabled" };
    }
    if (!SHA256_HEX_RE.test(String(action.approvalHash ?? "")) ||
        Number(action.sealedPolicyVersion) !== Number(gate.policyVersion)) {
      return { allowed: false, reason: "Exact approval hash and current policy version are required" };
    }
  }
  if (action.uploadPath) {
    const ext = "." + String(action.uploadPath).split(".").pop()?.toLowerCase();
    if (!gate.allowUploads || String(action.uploadPath).includes("..") || BLOCKED_TRANSFER_EXTS.has(ext)) {
      return { allowed: false, reason: "Upload is disabled or violates transfer rules" };
    }
  }
  if (action.downloadName) {
    const ext = "." + String(action.downloadName).split(".").pop()?.toLowerCase();
    if (!gate.allowDownloads || String(action.downloadName).includes("/") || String(action.downloadName).includes("..") || BLOCKED_TRANSFER_EXTS.has(ext)) {
      return { allowed: false, reason: "Download is disabled or unsafe file type" };
    }
  }
  const matchedRuntime = () => {
    const hosts = Array.isArray(runtime?.hosts) ? runtime.hosts : [];
    const matchedHost = hosts.find(h =>
      String(h.profileId ?? "").toLowerCase() === String(host.profileId ?? "").toLowerCase() &&
      String(h.fingerprint ?? "").toLowerCase() === String(host.fingerprint ?? "").toLowerCase() &&
      h.loopbackOnly === true
    );
    return runtime?.available === true && Boolean(matchedHost);
  };
  if (tool.toLowerCase() === SLICE1_INSPECT_TOOL && mode === "browser" && !isWrite && !action.uploadPath && !action.downloadName) {
    if (matchedRuntime()) {
      return { allowed: true, runtimeEnabled: true, reason: "" };
    }
  }
  if (tool.toLowerCase() === SLICE2_SUBMIT_TOOL && mode === "browser" && isWrite && !action.uploadPath && !action.downloadName) {
    if (!UUID_RE.test(String(action.observationRunId ?? "")) ||
        !SHA256_HEX_RE.test(String(action.domHash ?? "")) ||
        !String(action.targetSelector ?? action.target ?? "").trim()) {
      return { allowed: false, reason: "Observation-bound receipt, domHash, and target selector are required for browser.submit" };
    }
    if (matchedRuntime()) {
      return { allowed: true, runtimeEnabled: true, reason: "" };
    }
  }
  return { allowed: true, runtimeEnabled: false, reason: "Computer-use runtime adapters (P1-22/P2-13) are not enabled on this host" };
}
