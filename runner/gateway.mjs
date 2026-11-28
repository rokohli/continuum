import { createServer } from "node:http";
import { Readable } from "node:stream";

const routes = {
  "/openai/v1/responses": ["https://api.openai.com/v1/responses", "OPENAI_API_KEY", "authorization"],
  "/anthropic/v1/messages": ["https://api.anthropic.com/v1/messages", "ANTHROPIC_API_KEY", "x-api-key"],
  "/anthropic/v1/messages/count_tokens": ["https://api.anthropic.com/v1/messages/count_tokens", "ANTHROPIC_API_KEY", "x-api-key"],
};
let requests = 0;
let totalBytes = 0;
const requestLimit = Number(process.env.CONTINUUM_CALL_LIMIT ?? "20");
createServer({ requestTimeout: 30000 }, async (request, response) => {
  if (request.method === "GET" && request.url === "/health") { response.writeHead(204).end(); return; }
  const target = routes[(request.url ?? "").split("?")[0]];
  if (request.method !== "POST" || !Array.isArray(target) || !process.env[target[1]]) {
    response.writeHead(403).end();
    return;
  }
  if (++requests > requestLimit) {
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
    const openai = target[2] === "authorization";
    const model = openai ? process.env.CONTINUUM_CODEX_MODEL : process.env.CONTINUUM_CLAUDE_MODEL;
    if (!model || body.model !== model) {
      response.writeHead(403).end();
      return;
    }
    if (!body || typeof body !== "object" || Array.isArray(body) || (body.tools != null && (
      !Array.isArray(body.tools) || body.tools.length > 120 || body.tools.some(tool => {
        if (!tool || typeof tool !== "object") return true;
        return openai ? !["function","custom"].includes(tool.type) : !(typeof tool.name === "string" && tool.input_schema && (!tool.type || tool.type === "custom"));
      })
    ))) {
      response.writeHead(403).end();
      return;
    }
    if (openai) {
      body.max_output_tokens = Math.min(12000, Number(body.max_output_tokens) || 12000);
      body.store = false;
      delete body.background;
      delete body.conversation;
    } else if (!target[0].endsWith("count_tokens")) {
      body.max_tokens = Math.min(12000, Number(body.max_tokens) || 12000);
      delete body.context_management;
    }
    const headers = {
      "content-type": "application/json",
      [target[2]]: openai ? "Bearer " + process.env[target[1]] : process.env[target[1]],
    };
    if (!openai) {
      headers["anthropic-version"] = "2023-06-01";
      if (typeof request.headers["anthropic-beta"] === "string") headers["anthropic-beta"] = request.headers["anthropic-beta"];
    }
    const remote = await fetch(target[0], {
      method: "POST", headers, body: JSON.stringify(body), redirect: "error", signal: AbortSignal.timeout(240000),
    });
    if (!remote.ok) {
      await remote.body?.cancel();
      response.writeHead(remote.status, {"content-type":"application/json"});
      response.end(JSON.stringify({error:{type:"provider_error",message:"Inference provider rejected the request (HTTP "+remote.status+")"}}));
      return;
    }
    response.writeHead(remote.status, {"content-type": remote.headers.get("content-type") ?? "application/json"});
    if (remote.body) Readable.fromWeb(remote.body).on("error", () => response.destroy()).pipe(response);
    else response.end();
  } catch {
    if (response.headersSent) response.destroy();
    else response.writeHead(502).end();
  }
}).listen(9000, "0.0.0.0");
