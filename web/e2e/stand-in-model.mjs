// SPDX-License-Identifier: GPL-2.0-or-later
// A stand-in model server for the browser tests. It speaks the Ollama-compatible API that
// Syntaxis reads (tags, show, ps, a streamed chat) and answers every task the same way: it
// writes a task list, runs two harmless shell commands, then says it is done. Replies are slow
// on purpose (STAND_IN_DELAY_MS between steps) so the screen can be checked while the "model"
// is working. No model, no account and no network are involved.
//
//   node e2e/stand-in-model.mjs [port]          default port 11499, listens on every address
import { createServer } from "node:http";

const port = Number(process.argv[2] ?? process.env.STAND_IN_PORT ?? 11499);
const delay = Number(process.env.STAND_IN_DELAY_MS ?? 1500);
const MODEL = "stand-in:1b";

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const json = (res, code, body) => {
  res.writeHead(code, { "Content-Type": "application/json" });
  res.end(JSON.stringify(body));
};
const readBody = (req) =>
  new Promise((resolve) => {
    let b = "";
    req.on("data", (c) => (b += c));
    req.on("end", () => {
      try {
        resolve(JSON.parse(b || "{}"));
      } catch {
        resolve({});
      }
    });
  });

const todos = (state) => [
  { content: "Look at the workspace", status: state[0] },
  { content: "Write a note", status: state[1] },
  { content: "Report back", status: state[2] },
];

async function chat(req, res) {
  const body = await readBody(req);
  const msgs = body.messages ?? [];
  const hasTools = Array.isArray(body.tools) && body.tools.length > 0;
  res.writeHead(200, { "Content-Type": "application/x-ndjson" });
  const send = (message, done = false) =>
    res.write(
      JSON.stringify({
        model: body.model ?? MODEL,
        message: { role: "assistant", content: "", ...message },
        done,
        ...(done ? { done_reason: "stop", prompt_eval_count: 120, eval_count: 40 } : {}),
      }) + "\n",
    );
  const say = async (text) => {
    for (const word of text.split(/(?<= )/)) {
      send({ content: word });
      await sleep(40);
    }
  };
  // how far through its script is this conversation: count the tool results it has been given
  const toolResults = msgs.filter((m) => m.role === "tool").length;
  const lastUser = [...msgs].reverse().find((m) => m.role === "user");
  if (!hasTools) {
    // a title or a summary: a short plain answer
    await say("Stand-in reply");
    send({}, true);
    return res.end();
  }
  if (toolResults === 0) {
    send({ thinking: "Working out what to do." });
    await sleep(delay);
    await say("I will list the workspace and write a note. ");
    await sleep(delay);
    send({
      tool_calls: [
        {
          function: {
            name: "todo_write",
            arguments: { todos: todos(["in_progress", "pending", "pending"]) },
          },
        },
      ],
    });
    send({}, true);
  } else if (toolResults === 1) {
    await sleep(delay);
    send({
      tool_calls: [
        {
          function: {
            name: "run_shell",
            arguments: {
              command:
                "echo 'hello from the sandbox' && ls -la && sleep 2 && echo 'stand-in finished'",
            },
          },
        },
      ],
    });
    send({}, true);
  } else if (toolResults === 2) {
    await sleep(delay);
    send({
      tool_calls: [
        {
          function: {
            name: "write_file",
            arguments: {
              path: "NOTES.md",
              content: `# Notes\n\nThe task was: ${lastUser?.content ?? ""}\n`,
            },
          },
        },
      ],
    });
    send({}, true);
  } else if (toolResults === 3) {
    await sleep(delay);
    send({
      tool_calls: [
        {
          function: {
            name: "todo_write",
            arguments: { todos: todos(["completed", "completed", "completed"]) },
          },
        },
      ],
    });
    send({}, true);
  } else {
    await sleep(delay);
    await say("Done. I listed the workspace and wrote NOTES.md.");
    send({}, true);
  }
  res.end();
}

createServer(async (req, res) => {
  const url = new URL(req.url ?? "/", "http://x");
  if (req.method === "GET" && url.pathname === "/api/tags")
    return json(res, 200, { models: [{ name: MODEL, digest: "stand-in-1", size: 1 }] });
  if (req.method === "POST" && url.pathname === "/api/show") {
    await readBody(req);
    return json(res, 200, {
      details: { parameter_size: "1B", quantization_level: "none" },
      model_info: { "stand.context_length": 16384 },
      capabilities: ["completion", "tools"],
    });
  }
  if (req.method === "GET" && url.pathname === "/api/ps") return json(res, 200, { models: [] });
  if (req.method === "POST" && url.pathname === "/api/chat") return chat(req, res);
  json(res, 404, { error: "not found" });
}).listen(port, "0.0.0.0", () => console.log(`stand-in model on :${port}`));
