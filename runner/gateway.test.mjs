import assert from "node:assert/strict";
import { Readable, Writable } from "node:stream";
import { finished } from "node:stream/promises";
import { test } from "node:test";
import { createGatewayHandler, extractUsage, parseQuotaHeader } from "./gateway.mjs";

const environment = {
  CONTINUUM_GROK_MODEL:"grok-fixture",XAI_API_KEY:"grok-fixture-secret",
  CONTINUUM_GEMINI_MODEL:"gemini-fixture",GEMINI_API_KEY:"gemini-fixture-secret",
  CONTINUUM_CODEX_MODEL:"codex-fixture",OPENAI_API_KEY:"codex-fixture-secret",
  CONTINUUM_CLAUDE_MODEL:"claude-fixture",ANTHROPIC_API_KEY:"claude-fixture-secret",
};
const grokPath = "/grok/v1/responses";
const geminiPath = "/gemini/v1beta/models/gemini-fixture:";
const contents = [{parts:[{text:"Review the fixture"}]}];

function fixture(response = ()=>new Response("{}"),env = environment) {
  const calls = [];
  const handle = createGatewayHandler(env,async(url,options)=>{
    calls.push({url,options,payload:JSON.parse(options.body)});
    return response();
  });
  return {calls,async request(url,body,method="POST") {
    const request = Object.assign(Readable.from(body===undefined ? [] : [Buffer.from(JSON.stringify(body))]),
      {method,url,headers:{authorization:"Bearer supplied by sandbox","x-goog-api-key":"supplied by sandbox"}});
    let sent = "";
    const result = new Writable({write(chunk,_encoding,callback) { sent += chunk.toString(); callback(); }});
    result.writeHead = (status,headers={})=>{
      Object.assign(result,{status,headers,headersSent:true});
      return result;
    };
    const outcome = finished(result).catch(error=>error);
    await handle(request,result);
    return {status:result.status,headers:result.headers,sent,error:await outcome};
  }};
}

test("Grok exposes one local model and confines Responses to it",async()=>{
  const {calls,request} = fixture();
  const catalog = await request("/grok/v1/models",undefined,"GET");
  assert.equal(catalog.status,200);
  assert.deepEqual(JSON.parse(catalog.sent).data.map(model=>model.id),["grok-fixture"]);
  assert.equal(calls.length,0);
  const input = [{type:"message",role:"user",content:[{type:"input_text",text:"Fixture"}],id:"strip-id"}];
  assert.equal((await request(grokPath,{model:"grok-fixture",input,store:true,background:true,max_output_tokens:50000})).status,200);
  const [call] = calls;
  assert.equal(call.url,"https://api.x.ai/v1/responses");
  assert.equal(call.options.headers.authorization,"Bearer grok-fixture-secret");
  assert.equal(call.options.redirect,"error");
  assert.equal(call.payload.max_output_tokens,12000);
  assert.equal(call.payload.store,false);
  assert.equal(call.payload.background,undefined);
  assert.equal(call.payload.input[0].id,undefined);
});

test("Gemini streams and counts only the configured wire model",async()=>{
  const {calls,request} = fixture();
  const tools = [{functionDeclarations:[{name:"read_file",parametersJsonSchema:{type:"object"}}]}];
  const local = [...contents,{role:"model",parts:[{functionCall:{name:"read_file",args:{path:"README.md"}},thoughtSignature:"opaque"}]}];
  assert.equal((await request(geminiPath+"streamGenerateContent?alt=sse",{
    contents:local,tools,store:true,generationConfig:{maxOutputTokens:90000}})).status,200);
  assert.equal((await request(geminiPath+"countTokens",{generateContentRequest:{contents,tools}})).status,200);
  assert.equal(calls[0].url,"https://generativelanguage.googleapis.com/v1beta/models/gemini-fixture:streamGenerateContent?alt=sse");
  assert.equal(calls[0].options.headers["x-goog-api-key"],"gemini-fixture-secret");
  assert.equal(calls[0].options.headers.authorization,undefined);
  assert.equal(calls[0].payload.generationConfig.maxOutputTokens,12000);
  assert.equal(calls[0].payload.store,false);
  assert.deepEqual(calls[0].payload.contents,local);
  assert.equal(calls[1].payload.generateContentRequest.model,"models/gemini-fixture");
});

test("New provider routes reject external references, model switches and server tools before calling the provider",async()=>{
  const {calls,request} = fixture();
  const grok = {model:"grok-fixture",input:"Fixture"};
  const invalid = [
    [grokPath+"?key=other",grok],
    [grokPath,{...grok,model:"other"}],
    [grokPath,{...grok,previous_response_id:"provider-object"}],
    [grokPath,{...grok,input:[{type:"item_reference",id:"provider-object"}]}],
    [grokPath,{...grok,input:[{role:"user",content:[{type:"input_image",image_url:"https://example.test/image"}]}]}],
    [grokPath,{...grok,tools:[{type:"web_search"}]}],
    [grokPath,{...grok,tools:[{type:"function",name:"fixture",parameters:{$ref:"https://example.test/schema"}}]}],
    ["/grok/v1/responses/provider-object",grok],
    [geminiPath+"streamGenerateContent",{contents}],
    [geminiPath+"generateContent?alt=sse",{contents}],
    [geminiPath+"streamGenerateContent?alt=sse&key=other",{contents}],
    [geminiPath.replace("gemini-fixture","other")+"generateContent",{contents}],
    [geminiPath+"generateContent",{contents,model:"models/other"}],
    [geminiPath+"generateContent",{contents,tools:[{googleSearch:{}}]}],
    [geminiPath+"generateContent",{contents,cachedContent:"cachedContents/provider-object"}],
    [geminiPath+"generateContent",{contents:[{parts:[{fileData:{fileUri:"https://example.test/file"}}]}]}],
    [geminiPath+"countTokens",{generateContentRequest:{contents,tools:[{urlContext:{}}]}}],
    ["/gemini/v1beta/models",{contents}],
  ];
  for (const [url,body] of invalid) assert.equal((await request(url,body)).status,403,url);
  assert.equal(calls.length,0);
});

test("New provider requests cannot follow redirects or exceed the response and call caps",async()=>{
  const grok = {model:"grok-fixture",input:"Fixture"};
  const redirect = fixture(()=>Response.redirect("https://example.test/",302));
  const redirected = await redirect.request(grokPath,grok);
  assert.equal(redirected.status,502);
  assert.equal(redirected.headers.location,undefined);
  const oversized = fixture(()=>new Response(new Uint8Array(4_000_001)));
  const stopped = await oversized.request(geminiPath+"generateContent",{contents});
  assert.match(stopped.error.message,/exceeds limit/);
  assert.equal(stopped.sent.length,0);
  const bounded = fixture(undefined,{...environment,CONTINUUM_CALL_LIMIT:"100"});
  for (let n=0;n<20;n++) assert.equal((await bounded.request(grokPath,grok)).status,200);
  assert.equal((await bounded.request(grokPath,grok)).status,429);
  assert.equal(bounded.calls.length,20);
});

test("Existing Codex and Claude continue to use their dedicated gateways",async()=>{
  const {calls,request} = fixture();
  assert.equal((await request("/openai/v1/responses",{model:"codex-fixture",previous_response_id:"other-run"})).status,403);
  assert.equal((await request("/openai/v1/responses",{model:"codex-fixture",input:[{type:"item_reference",id:"other-run"}]})).status,403);
  assert.equal((await request("/anthropic/v1/messages",{model:"claude-fixture",container:"other-run"})).status,403);
  assert.equal((await request("/openai/v1/responses",{model:"codex-fixture",input:"Fixture",store:true})).status,200);
  assert.equal((await request("/anthropic/v1/messages",{model:"claude-fixture",max_tokens:18000})).status,200);
  assert.equal(calls[0].url,"https://api.openai.com/v1/responses");
  assert.equal(calls[0].payload.store,false);
  assert.equal(calls[1].url,"https://api.anthropic.com/v1/messages");
  assert.equal(calls[1].options.headers["x-api-key"],"claude-fixture-secret");
  assert.equal(calls[1].payload.max_tokens,12000);
  assert.equal(calls.length,2);
});

test("extractUsage avoids double-counting cached input for inclusive and exclusive providers", () => {
  // OpenAI inclusive style: input_tokens (100) includes cached_tokens (40).
  assert.deepEqual(
    extractUsage({ usage: { input_tokens: 100, output_tokens: 20, input_tokens_details: { cached_tokens: 40 } } }, "openai"),
    { mode: "inclusive", inputTokens: 100, outputTokens: 20, cachedInputTokens: 40, cacheCreationTokens: 0, billableTokens: 80 }
  );
  // Grok inclusive style with cached > input clamped to 0 uncached.
  assert.deepEqual(
    extractUsage({ response: { usage: { input_tokens: 20, output_tokens: 10, input_tokens_details: { cached_tokens: 50 } } } }, "grok"),
    { mode: "inclusive", inputTokens: 20, outputTokens: 10, cachedInputTokens: 50, cacheCreationTokens: 0, billableTokens: 10 }
  );
  // Anthropic exclusive style: input_tokens (45) excludes cache_read (8) and cache_creation (6).
  assert.deepEqual(
    extractUsage({ usage: { input_tokens: 45, cache_read_input_tokens: 8, cache_creation_input_tokens: 6, output_tokens: 12 } }, "anthropic"),
    { mode: "exclusive", inputTokens: 45, outputTokens: 12, cachedInputTokens: 8, cacheCreationTokens: 6, billableTokens: 63 }
  );
  // Gemini inclusive style with thinking tokens.
  assert.deepEqual(
    extractUsage({ usageMetadata: { promptTokenCount: 200, cachedContentTokenCount: 150, candidatesTokenCount: 25, thoughtsTokenCount: 80, totalTokenCount: 305 } }, "gemini"),
    { mode: "inclusive", inputTokens: 200, outputTokens: 25, cachedInputTokens: 150, cacheCreationTokens: 0, thinkingTokens: 80, totalTokens: 305, billableTokens: 155 }
  );
  // Gemini inclusive style recovering extra uncategorized tokens from totalTokenCount.
  assert.deepEqual(
    extractUsage({ usageMetadata: { promptTokenCount: 100, cachedContentTokenCount: 0, candidatesTokenCount: 20, totalTokenCount: 200 } }, "gemini"),
    { mode: "inclusive", inputTokens: 100, outputTokens: 20, cachedInputTokens: 0, cacheCreationTokens: 0, thinkingTokens: 0, totalTokens: 200, billableTokens: 200 }
  );
  assert.equal(extractUsage({ not_usage: true }, "openai"), null);
  assert.equal(parseQuotaHeader(new Headers()).status, "unknown");
  assert.equal(parseQuotaHeader(new Headers()).remaining, null);
  assert.equal(parseQuotaHeader(new Headers({ "x-quota-remaining": "not-a-number" })).status, "unknown");
  assert.deepEqual(parseQuotaHeader(new Headers({ "x-quota-remaining": "2500" })), { status: "known", remaining: 2500 });
});

test("GET /usage tracks safe counters across JSON and SSE without leaking keys, prompts, or payloads", async () => {
  const secretPrompt = "SUPER_SECRET_PROMPT_DO_NOT_LEAK";
  let mode = "openai";
  const { request } = fixture(() => {
    if (mode === "openai") {
      return new Response(JSON.stringify({
        output: [{ text: "ok" }],
        usage: { input_tokens: 100, output_tokens: 20, input_tokens_details: { cached_tokens: 40 } },
      }), { headers: { "content-type": "application/json" } });
    }
    if (mode === "anthropic-sse") {
      const sse = [
        `event: message_start\ndata: ${JSON.stringify({ type: "message_start", message: { usage: { input_tokens: 45, cache_read_input_tokens: 8, cache_creation_input_tokens: 6, output_tokens: 0 } } })}\n\n`,
        `event: message_delta\ndata: ${JSON.stringify({ type: "message_delta", usage: { output_tokens: 12 } })}\n\n`,
      ].join("");
      return new Response(sse, { headers: { "content-type": "text/event-stream", "x-quota-remaining": "900" } });
    }
    if (mode === "gemini") {
      return new Response(JSON.stringify({
        usageMetadata: { promptTokenCount: 100, cachedContentTokenCount: 0, candidatesTokenCount: 20, thoughtsTokenCount: 80, totalTokenCount: 200 },
      }), { headers: { "content-type": "application/json" } });
    }
    return new Response("not valid json {{{", { headers: { "content-type": "application/json" } });
  });

  assert.equal((await request("/openai/v1/responses", { model: "codex-fixture", input: secretPrompt })).status, 200);
  const beforeQuota = JSON.parse((await request("/usage", undefined, "GET")).sent);
  assert.equal(beforeQuota.quotaStatus, "unknown");
  assert.equal(beforeQuota.quotaRemaining, null);
  assert.equal(beforeQuota.inputTokens, 100);
  assert.equal(beforeQuota.cachedInputTokens, 40);
  assert.equal(beforeQuota.outputTokens, 20);
  assert.equal(beforeQuota.billableTokens, 80);

  mode = "anthropic-sse";
  assert.equal((await request("/anthropic/v1/messages", { model: "claude-fixture", messages: [] })).status, 200);
  mode = "gemini";
  assert.equal((await request(geminiPath + "generateContent", { contents })).status, 200);
  mode = "malformed";
  assert.equal((await request(grokPath, { model: "grok-fixture", input: secretPrompt })).status, 200);

  const rawUsage = (await request("/usage", undefined, "GET")).sent;
  assert.equal(rawUsage.includes(secretPrompt), false);
  assert.equal(rawUsage.includes("fixture-secret"), false);
  assert.equal(rawUsage.includes("https://"), false);
  const usage = JSON.parse(rawUsage);
  assert.deepEqual(Object.keys(usage).sort(), [
    "billableTokens", "cacheCreationTokens", "cachedInputTokens",
    "inputBytes", "inputTokens", "outputBytes", "outputTokens",
    "quotaRemaining", "quotaStatus", "requests", "thinkingTokens", "totalTokens",
  ]);
  assert.equal(usage.requests, 4);
  assert.ok(usage.inputBytes > 0);
  assert.ok(usage.outputBytes > 0);
  assert.equal(usage.inputTokens, 245);
  assert.equal(usage.outputTokens, 52);
  assert.equal(usage.cachedInputTokens, 48);
  assert.equal(usage.cacheCreationTokens, 6);
  assert.equal(usage.thinkingTokens, 80);
  assert.equal(usage.totalTokens, 391);
  assert.equal(usage.billableTokens, 343);
  assert.equal(usage.quotaStatus, "known");
  assert.equal(usage.quotaRemaining, 900);
});
