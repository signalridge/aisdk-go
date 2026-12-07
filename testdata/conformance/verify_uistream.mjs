// Strict offline validator for the UI Message Stream v1 SSE chunk schema.
// Reads raw SSE stream from stdin and validates framing, field schemas, enums, and [DONE] terminator.
const input = await new Promise((resolve, reject) => {
  let buf = "";
  process.stdin.setEncoding("utf8");
  process.stdin.on("data", (c) => (buf += c));
  process.stdin.on("end", () => resolve(buf));
  process.stdin.on("error", reject);
});

const frames = input.trim().split("\n\n").filter(Boolean);
if (frames.length === 0) throw new Error("empty SSE stream");
if (frames[frames.length - 1] !== "data: [DONE]") {
  throw new Error(`missing [DONE] terminator, got: ${frames[frames.length - 1]}`);
}

const finishReasons = new Set([
  "stop",
  "length",
  "content-filter",
  "tool-calls",
  "error",
  "interrupted",
  "other",
]);

function requireStr(obj, field) {
  if (typeof obj[field] !== "string") {
    throw new Error(`${obj.type}: expected string field "${field}", got ${typeof obj[field]}`);
  }
}

let count = 0;
for (const frame of frames.slice(0, -1)) {
  if (!frame.startsWith("data: ")) {
    throw new Error(`invalid SSE frame prefix: ${frame}`);
  }
  const obj = JSON.parse(frame.slice(6));
  if (typeof obj.type !== "string") {
    throw new Error("missing chunk type");
  }
  switch (obj.type) {
    case "start":
      if (obj.messageId !== undefined && typeof obj.messageId !== "string") {
        throw new Error("start.messageId must be string");
      }
      break;
    case "message-metadata":
      if (obj.messageMetadata === undefined) {
        throw new Error("message-metadata missing messageMetadata");
      }
      break;
    case "start-step":
    case "finish-step":
      break;
    case "finish":
      if (obj.finishReason !== undefined && !finishReasons.has(obj.finishReason)) {
        throw new Error(`invalid finish.finishReason: ${obj.finishReason}`);
      }
      break;
    case "text-start":
    case "text-end":
    case "reasoning-start":
    case "reasoning-end":
      requireStr(obj, "id");
      break;
    case "text-delta":
    case "reasoning-delta":
      requireStr(obj, "id");
      requireStr(obj, "delta");
      break;
    case "tool-input-start":
      requireStr(obj, "toolCallId");
      requireStr(obj, "toolName");
      break;
    case "tool-input-delta":
      requireStr(obj, "toolCallId");
      requireStr(obj, "inputTextDelta");
      break;
    case "tool-input-available":
      requireStr(obj, "toolCallId");
      requireStr(obj, "toolName");
      if (obj.input === undefined) throw new Error("tool-input-available missing input");
      break;
    case "tool-input-error":
      requireStr(obj, "toolCallId");
      requireStr(obj, "toolName");
      requireStr(obj, "errorText");
      if (obj.input === undefined) throw new Error("tool-input-error missing input");
      break;
    case "tool-output-available":
      requireStr(obj, "toolCallId");
      if (obj.output === undefined) throw new Error("tool-output-available missing output");
      break;
    case "tool-output-error":
      requireStr(obj, "toolCallId");
      requireStr(obj, "errorText");
      break;
    case "source-url":
      requireStr(obj, "sourceId");
      requireStr(obj, "url");
      break;
    case "source-document":
      requireStr(obj, "sourceId");
      requireStr(obj, "mediaType");
      requireStr(obj, "title");
      break;
    case "file":
      requireStr(obj, "url");
      requireStr(obj, "mediaType");
      break;
    case "error":
      requireStr(obj, "errorText");
      break;
    case "abort":
      break;
    default:
      if (!obj.type.startsWith("data-")) {
        throw new Error(`invalid UIMessageChunk type: ${obj.type}`);
      }
      if (obj.data === undefined) throw new Error(`${obj.type} missing data`);
  }
  count++;
}
console.log(`OK:${count}`);
