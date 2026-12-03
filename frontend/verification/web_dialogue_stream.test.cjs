const { test } = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const vm = require("node:vm");
const path = require("node:path");
const source = fs.readFileSync(path.join(__dirname, "../scripts/web_dialogue_stream.js"), "utf8");
const sleep = ms => new Promise(resolve => setTimeout(resolve, ms));
const body = (id = "r1", npc = "guard") =>
    JSON.stringify({ request_id: id, npc_id: npc, message: "你知道货车在哪吗？" });
const frame = (event, data, newline = "\n") =>
    `event: ${event}${newline}data: ${JSON.stringify(data)}${newline}${newline}`;
function response(text, byteChunks = false) {
    const bytes = new TextEncoder().encode(text);
    return new Response(new ReadableStream({
        start(controller) {
            if (byteChunks) for (const byte of bytes) controller.enqueue(Uint8Array.of(byte));
            else controller.enqueue(bytes);
            controller.close();
        },
    }), { headers: { "Content-Type": "text/event-stream; charset=utf-8" } });
}
function setup(fetch) {
    const context = vm.createContext({ fetch, AbortController, TextDecoder, setTimeout, clearTimeout });
    vm.runInContext(source, context);
    const events = [];
    const client = context.TownDialogueStream.create(json => events.push(JSON.parse(json)));
    return { client, events };
}
async function completed(events) {
    for (let i = 0; i < 100; i++) {
        if (events.some(e => ["done", "error"].includes(e.event))) return;
        await sleep(5);
    }
    assert.fail("No terminal event");
}

test("POST contract, UTF-8 split at every byte, CRLF, heartbeat, authoritative done", async () => {
    let options;
    const { client, events } = setup(async (url, init) => {
        assert.equal(url, "/api/npcs/guard/chat/stream");
        options = init;
        return response(": heartbeat\r\n\r\n" +
            frame("delta", { text: "铁矿" }, "\r\n") +
            frame("delta", { text: "🚚", npc_id: "guard", request_id: "r1" }, "\r\n") +
            frame("done", { reply: "完整校准回复" }, "\r\n") +
            frame("delta", { text: "must not leak" }), true);
    });
    client.start("/api/npcs/guard/chat/stream", body(), 1000);
    await completed(events);
    assert.equal(options.method, "POST");
    assert.equal(options.headers.Accept, "text/event-stream");
    assert.deepEqual(JSON.parse(options.body), JSON.parse(body()));
    assert.deepEqual(events.map(e => e.event), ["delta", "delta", "done"]);
    assert.equal(events[0].data.text + events[1].data.text, "铁矿🚚");
    assert.equal(events[2].data.reply, "完整校准回复");
    assert.ok(options.signal.aborted);
});

test("multiline JSON, unknown events and bare CR separators", async () => {
    const { client, events } = setup(async () => response(
        "event: ping\rdata: not JSON\r\r" +
        'event: delta\rdata: {\rdata: "text": "你好"}\r\r' +
        frame("done", { reply: "你好" }, "\r"), true));
    client.start("/stream", body(), 1000);
    await completed(events);
    assert.deepEqual(events.map(e => e.event), ["delta", "done"]);
});

for (const [name, fetch, pattern] of [
    ["HTTP 429", async () => new Response("busy", { status: 429 }), /HTTP 429/],
    ["wrong content type", async () => new Response("{}"), /SSE/],
    ["network error", async () => { throw new Error("offline"); }, /offline/],
    ["EOF before done", async () => response(frame("delta", { text: "半句话" })), /未收到完整回复/],
    ["unterminated done", async () => response('event: done\ndata: {"reply":"no"}'), /未收到完整回复/],
    ["malformed JSON", async () => response("event: delta\ndata: broken\n\n"), /JSON|Unexpected/],
    ["invalid done", async () => response(frame("done", {})), /完整回复格式/],
    ["mismatched NPC", async () => response(frame("delta", { text: "x", npc_id: "merchant" })), /NPC/],
    ["mismatched request", async () => response(frame("delta", { text: "x", request_id: "old" })), /请求编号/],
]) {
    test(name + " reports exactly one terminal error", async () => {
        const { client, events } = setup(fetch);
        client.start("/stream", body(), 1000);
        await completed(events);
        const terminal = events.filter(e => ["done", "error"].includes(e.event));
        assert.equal(terminal.length, 1);
        assert.equal(terminal[0].event, "error");
        assert.match((terminal[0].data.message ?? terminal[0].data.error), pattern);
    });
}

test("server error preserves partial delta and suppresses later done", async () => {
    const { client, events } = setup(async () => response(
        frame("delta", { text: "半句" }) +
        frame("error", { error: "model unavailable" }) +
        frame("done", { reply: "too late" })));
    client.start("/stream", body(), 1000);
    await completed(events);
    assert.deepEqual(events.map(e => e.event), ["delta", "error"]);
    assert.equal(events[1].data.error, "model unavailable");
});

test("close aborts even while waiting for headers and suppresses a late response", async () => {
    let resolveFetch, signal;
    const { client, events } = setup((url, options) => {
        signal = options.signal;
        return new Promise(resolve => { resolveFetch = resolve; });
    });
    client.start("/stream", body(), 1000);
    client.cancel();
    assert.ok(signal.aborted);
    resolveFetch(response(frame("done", { reply: "old" })));
    await sleep(20);
    assert.deepEqual(events, []);
});

test("switching NPC cancels a partial stream and keeps only the new reply", async () => {
    let controller, firstSignal, calls = 0;
    const { client, events } = setup(async (url, options) => {
        if (calls++ === 0) {
            firstSignal = options.signal;
            return new Response(new ReadableStream({
                start(c) {
                    controller = c;
                    c.enqueue(new TextEncoder().encode(frame("delta", { text: "old partial" })));
                },
            }), { headers: { "Content-Type": "text/event-stream" } });
        }
        return response(frame("done", { reply: "new reply", npc_id: "merchant" }));
    });
    client.start("/guard", body("old"), 1000);
    await sleep(10);
    client.start("/merchant", body("new", "merchant"), 1000);
    controller.enqueue(new TextEncoder().encode(frame("done", { reply: "old late" })));
    controller.close();
    await completed(events);
    assert.ok(firstSignal.aborted);
    assert.deepEqual(events.map(e => [e.request_id, e.event]), [["old", "delta"], ["new", "done"]]);
});

test("timeout restores a stuck request via error and aborts fetch", async () => {
    let signal;
    const { client, events } = setup((url, options) => {
        signal = options.signal;
        return new Promise((resolve, reject) => signal.addEventListener("abort", () => reject(new Error("aborted"))));
    });
    client.start("/stream", body(), 15);
    await completed(events);
    assert.ok(signal.aborted);
    assert.equal(events.length, 1);
    assert.match(events[0].data.message, /超时/);
});

test("HTTP model failure preserves refresh guidance and never auto retries", async () => {
    let calls = 0;
    const { client, events } = setup(async () => {
        calls++;
        return new Response(JSON.stringify({error:"请刷新报价确认结果",code:"unavailable",refresh_required:true}),
            {status:503,headers:{"Content-Type":"application/json"}});
    });
    client.start("/stream", body(), 1000);
    await completed(events);
    assert.equal(calls,1);
    assert.equal(events.length,1);
    assert.equal(events[0].event,"error");
    assert.equal(events[0].data.refresh_required,true);
    assert.equal(events[0].data.error,"请刷新报价确认结果");
});
