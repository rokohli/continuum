import { createServer } from "node:http";
import { Readable } from "node:stream";
import { pipeline } from "node:stream/promises";

const routes = {
  "/openai/v1/responses": ["https://api.openai.com/v1/responses", "OPENAI_API_KEY", "authorization"],
  "/anthropic/v1/messages": ["https://api.anthropic.com/v1/messages", "ANTHROPIC_API_KEY", "x-api-key"],
  "/anthropic/v1/messages/count_tokens": ["https://api.anthropic.com/v1/messages/count_tokens", "ANTHROPIC_API_KEY", "x-api-key"],
};
const modelID = /^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$/;
const record = value => value !== null && typeof value === "object" && !Array.isArray(value);
const keys = (obj, allowed) => record(obj) && Object.keys(obj).every(key => allowed.includes(key));
const tokenLimit = value => Number.isSafeInteger(value) && value > 0 ? Math.min(value,12000) : 12000;
const geminiMethods = ["generateContent","streamGenerateContent","countTokens"];

function scopedRoute(url, env) {
  if (url === "/grok/v1/responses" && modelID.test(env.CONTINUUM_GROK_MODEL ?? "")) {
    return ["https://api.x.ai/v1/responses", "XAI_API_KEY", "authorization", "grok", env.CONTINUUM_GROK_MODEL];
  }
  const model = env.CONTINUUM_GEMINI_MODEL;
  if (modelID.test(model ?? "")) {
    for (const method of geminiMethods) {
      const path = `/v1beta/models/${model}:${method}${method === "streamGenerateContent" ? "?alt=sse" : ""}`;
      if (url === "/gemini" + path) {
        return ["https://generativelanguage.googleapis.com"+path, "GEMINI_API_KEY", "x-goog-api-key", "gemini", model, method];
      }
    }
  }
  return Object.hasOwn(routes, url.split("?")[0]) ? routes[url.split("?")[0]] : undefined;
}

function confinedSchema(schema) {
  if (!record(schema) && !Array.isArray(schema)) return true;
  return Object.entries(schema).every(([key,value]) =>
    ["$ref","$dynamicRef","$recursiveRef"].includes(key) ? typeof value === "string" && value.startsWith("#") : confinedSchema(value));
}

function grokRequest(body, model) {
  if (!keys(body,["model","input","instructions","tools","tool_choice","parallel_tool_calls","stream","store","background",
    "max_output_tokens","temperature","top_p","text","reasoning","include","truncation"]) || body.model !== model ||
    body.instructions != null && typeof body.instructions !== "string" ||
    body.reasoning != null && !keys(body.reasoning,["effort","summary"]) ||
    body.include != null && (!Array.isArray(body.include) || !body.include.every(item=>item === "reasoning.encrypted_content")) ||
    !confinedSchema(body.text) ||
    body.tools != null && (!Array.isArray(body.tools) || body.tools.length > 120 || !body.tools.every(tool =>
      keys(tool,["type","name","description","parameters","strict"]) && tool.type === "function" &&
      typeof tool.name === "string" && confinedSchema(tool.parameters))) ||
    body.tool_choice != null && !["auto","none","required"].includes(body.tool_choice) &&
      !(keys(body.tool_choice,["type","name"]) && body.tool_choice.type === "function" && typeof body.tool_choice.name === "string")) return false;
  if (typeof body.input !== "string") {
    if (!Array.isArray(body.input) || !body.input.every(item=>{
      if (!record(item)) return false;
      switch (item.type ?? "message") {
      case "message":
        return keys(item,["type","role","content","status","id"]) && ["user","assistant","system","developer"].includes(item.role) &&
          (typeof item.content === "string" || Array.isArray(item.content) && item.content.every(part =>
            keys(part,["type","text","annotations"]) && ["input_text","output_text"].includes(part.type) &&
            typeof part.text === "string" && (part.annotations == null || Array.isArray(part.annotations) && part.annotations.length === 0)));
      case "function_call":
        return keys(item,["type","call_id","name","arguments","status","id"]) &&
          [item.call_id,item.name,item.arguments].every(field=>typeof field === "string");
      case "function_call_output":
        return keys(item,["type","call_id","output","status","id"]) &&
          typeof item.call_id === "string" && typeof item.output === "string";
      case "reasoning":
        return keys(item,["type","summary","encrypted_content","status","id"]) &&
          Array.isArray(item.summary) && item.summary.every(part=>keys(part,["type","text"]) && part.type === "summary_text" && typeof part.text === "string") &&
          (item.encrypted_content == null || typeof item.encrypted_content === "string");
      default:
        return false;
      }
    })) return false;
    // A supplied ID is not needed to replay an inline item. Only tool correlation IDs travel upstream.
    for (const item of body.input) delete item.id;
  }
  body.max_output_tokens = tokenLimit(body.max_output_tokens);
  body.store = false;
  delete body.background;
  return true;
}

function geminiContent(value) {
  return keys(value,["role","parts"]) && (value.role == null || ["user","model"].includes(value.role)) &&
    Array.isArray(value.parts) && value.parts.length > 0 && value.parts.every(part=>{
      if (!keys(part,["text","functionCall","functionResponse","thought","thoughtSignature"]) ||
        (part.thought != null && typeof part.thought !== "boolean") ||
        (part.thoughtSignature != null && (typeof part.thoughtSignature !== "string" || part.thoughtSignature.length > 65536))) return false;
      const fields = ["text","functionCall","functionResponse"].filter(key=>Object.hasOwn(part,key));
      if (fields.length !== 1) return false;
      switch (fields[0]) {
      case "text": return typeof part.text === "string";
      case "functionCall": return keys(part.functionCall,["id","name","args"]) && typeof part.functionCall.name === "string" && record(part.functionCall.args);
      case "functionResponse": return keys(part.functionResponse,["id","name","response"]) && typeof part.functionResponse.name === "string" && record(part.functionResponse.response);
      }
    });
}

function geminiRequest(body, model, method) {
  const contents = value => Array.isArray(value) && value.length > 0 && value.every(geminiContent);
  if (method === "countTokens") {
    if (keys(body,["generateContentRequest"]) && body.generateContentRequest) {
      if (!geminiRequest(body.generateContentRequest,model,"generateContent")) return false;
      body.generateContentRequest.model = `models/${model}`;
      return true;
    }
    return keys(body,["contents"]) && contents(body.contents);
  }
  if (!keys(body,["model","contents","systemInstruction","tools","toolConfig","generationConfig","store"]) ||
    (body.model != null && body.model !== `models/${model}`) || !contents(body.contents) ||
    (body.systemInstruction != null && (!geminiContent(body.systemInstruction) ||
      !body.systemInstruction.parts.every(part=>typeof part.text === "string"))) ||
    (body.tools != null && (!Array.isArray(body.tools) || body.tools.length > 20 || !body.tools.every(tool=>
      keys(tool,["functionDeclarations"]) && Array.isArray(tool.functionDeclarations) && tool.functionDeclarations.length <= 120 &&
      tool.functionDeclarations.every(fn=>keys(fn,["name","description","parameters","parametersJsonSchema","response","responseJsonSchema"]) &&
        typeof fn.name === "string" && confinedSchema(fn))))) ||
    (body.toolConfig != null && (!keys(body.toolConfig,["functionCallingConfig"]) ||
      !keys(body.toolConfig.functionCallingConfig,["mode","allowedFunctionNames"])))) return false;
  const config = body.generationConfig ?? {};
  if (!keys(config,["temperature","topP","topK","stopSequences","seed","maxOutputTokens","candidateCount",
    "responseMimeType","responseSchema","responseJsonSchema","thinkingConfig","responseModalities"]) ||
    !confinedSchema(config) || (config.candidateCount != null && config.candidateCount !== 1) ||
    (config.responseModalities != null && (!Array.isArray(config.responseModalities) || !config.responseModalities.every(modality=>modality === "TEXT"))) ||
    (config.thinkingConfig != null && !keys(config.thinkingConfig,["includeThoughts","thinkingBudget","thinkingLevel"]))) return false;
  config.maxOutputTokens = tokenLimit(config.maxOutputTokens);
  body.generationConfig = config;
  body.store = false;
  return true;
}

const nonNegInt = value => Number.isSafeInteger(value) && value >= 0 ? value : 0;

export function parseQuotaHeader(headers) {
  const raw = headers?.get?.("x-quota-remaining");
  if (typeof raw === "string") {
    const trimmed = raw.trim();
    if (/^\d+$/.test(trimmed)) {
      const parsed = Number(trimmed);
      if (Number.isSafeInteger(parsed) && parsed >= 0) {
        return { status: "known", remaining: parsed };
      }
    }
  }
  return { status: "unknown", remaining: null };
}

export function extractUsage(payload, provider = "") {
  if (!record(payload)) return null;
  // Anthropic / Claude exclusive mode: input_tokens excludes cache_read and cache_creation tokens.
  const isAnthropic = provider === "anthropic" ||
    Object.hasOwn(payload?.usage ?? {}, "cache_read_input_tokens") ||
    Object.hasOwn(payload?.usage ?? {}, "cache_creation_input_tokens") ||
    Object.hasOwn(payload?.message?.usage ?? {}, "cache_read_input_tokens") ||
    Object.hasOwn(payload?.message?.usage ?? {}, "cache_creation_input_tokens");
  if (isAnthropic) {
    const u = record(payload.usage) ? payload.usage : record(payload.message?.usage) ? payload.message.usage : null;
    if (!u) return null;
    const inputTokens = nonNegInt(u.input_tokens);
    const cachedInputTokens = nonNegInt(u.cache_read_input_tokens);
    const cacheCreationTokens = nonNegInt(u.cache_creation_input_tokens);
    const outputTokens = nonNegInt(u.output_tokens);
    return {
      mode: "exclusive",
      inputTokens,
      outputTokens,
      cachedInputTokens,
      cacheCreationTokens,
      billableTokens: inputTokens + cacheCreationTokens + outputTokens,
    };
  }
  // Gemini inclusive mode: promptTokenCount includes cachedContentTokenCount.
  if (provider === "gemini" || record(payload.usageMetadata)) {
    const u = payload.usageMetadata;
    if (!record(u)) return null;
    const inputTokens = nonNegInt(u.promptTokenCount);
    const cachedInputTokens = nonNegInt(u.cachedContentTokenCount);
    const outputTokens = nonNegInt(u.candidatesTokenCount);
    const thinkingTokens = nonNegInt(u.thoughtsTokenCount);
    const reportedTotal = nonNegInt(u.totalTokenCount);
    const uncached = Math.max(0, inputTokens - cachedInputTokens);
    const baseTotal = Math.max(inputTokens, cachedInputTokens) + outputTokens + thinkingTokens;
    const extraFromTotal = reportedTotal > baseTotal ? reportedTotal - baseTotal : 0;
    const totalTokens = Math.max(baseTotal, reportedTotal);
    return {
      mode: "inclusive",
      inputTokens,
      outputTokens,
      cachedInputTokens,
      cacheCreationTokens: 0,
      thinkingTokens,
      totalTokens,
      billableTokens: uncached + outputTokens + thinkingTokens + extraFromTotal,
    };
  }
  // OpenAI / Grok Responses inclusive mode: input_tokens includes cached_tokens.
  const u = record(payload.usage) ? payload.usage : record(payload.response?.usage) ? payload.response.usage : null;
  if (!u) return null;
  const inputTokens = nonNegInt(u.input_tokens ?? u.prompt_tokens);
  const cachedInputTokens = nonNegInt(
    u.input_tokens_details?.cached_tokens ??
    u.prompt_tokens_details?.cached_tokens ??
    u.cached_input_tokens
  );
  const outputTokens = nonNegInt(u.output_tokens ?? u.completion_tokens);
  const uncached = Math.max(0, inputTokens - cachedInputTokens);
  return {
    mode: "inclusive",
    inputTokens,
    outputTokens,
    cachedInputTokens,
    cacheCreationTokens: 0,
    billableTokens: uncached + outputTokens,
  };
}

export function createGatewayHandler(env = process.env, upstream = fetch) {
  let requests = 0;
  let totalBytes = 0;
  let returnedBytes = 0;
  let inputTokens = 0;
  let outputTokens = 0;
  let cachedInputTokens = 0;
  let cacheCreationTokens = 0;
  let thinkingTokens = 0;
  let totalTokens = 0;
  let billableTokens = 0;
  let quotaStatus = "unknown";
  let quotaRemaining = null;
  const requestLimit = Number(env.CONTINUUM_CALL_LIMIT ?? "20");
  const recordRequestUsage = usage => {
    if (!usage) return;
    const inTok = nonNegInt(usage.inputTokens);
    const outTok = nonNegInt(usage.outputTokens);
    const cachedTok = nonNegInt(usage.cachedInputTokens);
    const cacheCreateTok = nonNegInt(usage.cacheCreationTokens);
    const thinkTok = nonNegInt(usage.thinkingTokens);
    const computedTotal = usage.mode === "exclusive"
      ? inTok + cachedTok + cacheCreateTok + thinkTok + outTok
      : Math.max(inTok, cachedTok) + cacheCreateTok + thinkTok + outTok;
    inputTokens += inTok;
    outputTokens += outTok;
    cachedInputTokens += cachedTok;
    cacheCreationTokens += cacheCreateTok;
    thinkingTokens += thinkTok;
    totalTokens += Math.max(computedTotal, nonNegInt(usage.totalTokens));
    billableTokens += nonNegInt(usage.billableTokens);
  };
  return async (request, response) => {
    if (request.method === "GET" && request.url === "/health") { response.writeHead(204).end(); return; }
    if (request.method === "GET" && request.url === "/usage") {
      response.writeHead(200, {"content-type": "application/json"});
      response.end(JSON.stringify({
        requests,
        inputBytes: totalBytes,
        outputBytes: returnedBytes,
        inputTokens,
        outputTokens,
        cachedInputTokens,
        cacheCreationTokens,
        thinkingTokens,
        totalTokens,
        billableTokens,
        quotaStatus,
        quotaRemaining,
      }));
      return;
    }
    if (request.method === "GET" && request.url === "/grok/v1/models" && env.XAI_API_KEY &&
        modelID.test(env.CONTINUUM_GROK_MODEL ?? "")) {
      response.writeHead(200,{"content-type":"application/json"});
      response.end(JSON.stringify({object:"list",data:[{id:env.CONTINUUM_GROK_MODEL,object:"model",created:0,owned_by:"xai"}]}));
      return;
    }
    const target = scopedRoute(request.url ?? "",env);
    if (request.method !== "POST" || !target || !env[target[1]]) {
      response.writeHead(403).end();
      return;
    }
    if (++requests > requestLimit || (target[3] && requests > 20)) {
      response.writeHead(429).end();
      return;
    }
    try {
      const chunks = [];
      let bytes = 0;
      for await (const chunk of request) {
        bytes += chunk.length;
        totalBytes += chunk.length;
        if (bytes > 2_000_000 || totalBytes > 12_000_000) {
          response.writeHead(413).end();
          return;
        }
        chunks.push(chunk);
      }
      const body = JSON.parse(Buffer.concat(chunks).toString("utf8"));
      const provider = target[3];
      const openai = !provider && target[2] === "authorization";
      const model = openai ? env.CONTINUUM_CODEX_MODEL : env.CONTINUUM_CLAUDE_MODEL;
      const permitted = provider === "grok" ? grokRequest(body,target[4]) :
        provider === "gemini" ? geminiRequest(body,target[4],target[5]) :
        record(body) && model && body.model === model && (openai ?
          body.previous_response_id == null && !(Array.isArray(body.input) && body.input.some(item=>item?.type === "item_reference")) :
          body.container == null) && (body.tools == null || (Array.isArray(body.tools) &&
          body.tools.length <= 120 && body.tools.every(tool=>record(tool) && (openai ?
            ["function","custom"].includes(tool.type) : typeof tool.name === "string" && tool.input_schema && (!tool.type || tool.type === "custom")))));
      if (!permitted) {
        response.writeHead(403).end();
        return;
      }
      if (openai) {
        body.max_output_tokens = Math.min(12000, Number(body.max_output_tokens) || 12000);
        body.store = false;
        delete body.background;
        delete body.conversation;
      } else if (!provider && !target[0].endsWith("count_tokens")) {
        body.max_tokens = Math.min(12000, Number(body.max_tokens) || 12000);
        delete body.context_management;
      }
      const headers = {
        "content-type": "application/json",
        [target[2]]: target[2] === "authorization" ? "Bearer " + env[target[1]] : env[target[1]],
      };
      if (!provider && !openai) {
        headers["anthropic-version"] = "2023-06-01";
        if (typeof request.headers["anthropic-beta"] === "string") headers["anthropic-beta"] = request.headers["anthropic-beta"];
      }
      const remote = await upstream(target[0], {
        method: "POST", headers, body: JSON.stringify(body), redirect: "error", signal: AbortSignal.timeout(240000),
      });
      if (!remote.ok) {
        await remote.body?.cancel();
        const status = remote.status >= 300 && remote.status < 400 ? 502 : remote.status;
        response.writeHead(status, {"content-type":"application/json"});
        response.end(JSON.stringify({error:{type:"provider_error",message:"Inference provider rejected the request (HTTP "+status+")"}}));
        return;
      }
      const contentType = remote.headers.get("content-type") ?? "application/json";
      try {
        const quota = parseQuotaHeader(remote.headers);
        if (quota.status === "known") {
          quotaStatus = "known";
          quotaRemaining = quota.remaining;
        }
      } catch {}
      const usageProvider = provider || (openai ? "openai" : "anthropic");
      const isSSE = contentType.toLowerCase().includes("text/event-stream");
      const maxInspectBytes = 262_144;
      const maxSSELineBytes = 65_536;
      const reqUsage = {
        mode: usageProvider === "anthropic" ? "exclusive" : "inclusive",
        inputTokens: 0,
        outputTokens: 0,
        cachedInputTokens: 0,
        cacheCreationTokens: 0,
        thinkingTokens: 0,
        totalTokens: 0,
        billableTokens: 0,
      };
      let sawUsage = false;
      const mergeUsage = parsed => {
        if (!parsed) return;
        sawUsage = true;
        reqUsage.mode = parsed.mode;
        reqUsage.inputTokens = Math.max(reqUsage.inputTokens, parsed.inputTokens);
        reqUsage.outputTokens = Math.max(reqUsage.outputTokens, parsed.outputTokens);
        reqUsage.cachedInputTokens = Math.max(reqUsage.cachedInputTokens, parsed.cachedInputTokens);
        reqUsage.cacheCreationTokens = Math.max(reqUsage.cacheCreationTokens, parsed.cacheCreationTokens);
        reqUsage.thinkingTokens = Math.max(reqUsage.thinkingTokens, nonNegInt(parsed.thinkingTokens));
        const uncached = reqUsage.mode === "exclusive" ?
          reqUsage.inputTokens : Math.max(0, reqUsage.inputTokens - reqUsage.cachedInputTokens);
        const baseTotal = reqUsage.mode === "exclusive"
          ? reqUsage.inputTokens + reqUsage.cachedInputTokens + reqUsage.cacheCreationTokens + reqUsage.thinkingTokens + reqUsage.outputTokens
          : Math.max(reqUsage.inputTokens, reqUsage.cachedInputTokens) + reqUsage.cacheCreationTokens + reqUsage.thinkingTokens + reqUsage.outputTokens;
        reqUsage.totalTokens = Math.max(reqUsage.totalTokens, baseTotal, nonNegInt(parsed.totalTokens));
        const extraFromTotal = reqUsage.totalTokens > baseTotal ? reqUsage.totalTokens - baseTotal : 0;
        reqUsage.billableTokens = uncached + reqUsage.cacheCreationTokens + reqUsage.outputTokens + reqUsage.thinkingTokens + extraFromTotal;
      };
      const inspectChunks = [];
      let inspectBytes = 0;
      let inspectOverflow = false;
      let sseCarry = "";
      const observeChunk = chunk => {
        try {
          if (isSSE) {
            const text = sseCarry + chunk.toString("utf8");
            const lines = text.split(/\r?\n/);
            sseCarry = lines.pop() ?? "";
            if (sseCarry.length > maxSSELineBytes) sseCarry = "";
            for (const line of lines) {
              if (!line.startsWith("data:")) continue;
              if (!line.includes("usage")) continue;
              const raw = line.slice(5).trim();
              if (!raw || raw === "[DONE]") continue;
              mergeUsage(extractUsage(JSON.parse(raw), usageProvider));
            }
          } else if (!inspectOverflow) {
            inspectBytes += chunk.length;
            if (inspectBytes <= maxInspectBytes) inspectChunks.push(chunk);
            else {
              inspectOverflow = true;
              inspectChunks.length = 0;
            }
          }
        } catch {}
      };
      const finalizeUsage = () => {
        try {
          if (!isSSE && !inspectOverflow && inspectChunks.length > 0) {
            mergeUsage(extractUsage(JSON.parse(Buffer.concat(inspectChunks).toString("utf8")), usageProvider));
          } else if (isSSE && sseCarry.startsWith("data:") && sseCarry.includes("usage")) {
            const raw = sseCarry.slice(5).trim();
            if (raw && raw !== "[DONE]") mergeUsage(extractUsage(JSON.parse(raw), usageProvider));
          }
          if (sawUsage) recordRequestUsage(reqUsage);
        } catch {}
      };
      response.writeHead(remote.status, {"content-type": contentType});
      if (!remote.body) response.end();
      else {
        let received = 0;
        await pipeline(Readable.fromWeb(remote.body), async function* (chunks) {
          for await (const chunk of chunks) {
            const buf = Buffer.isBuffer(chunk) ? chunk : Buffer.from(chunk);
            received += buf.length;
            returnedBytes += buf.length;
            if (provider && (received > 4_000_000 || returnedBytes > 16_000_000)) {
              throw new Error("Inference response exceeds limit");
            }
            observeChunk(buf);
            yield buf;
          }
          finalizeUsage();
        }, response);
      }
    } catch {
      if (response.headersSent) response.destroy();
      else response.writeHead(502).end();
    }
  };
}

if (import.meta.main) createServer({requestTimeout:30000},createGatewayHandler()).listen(9000,"0.0.0.0");
