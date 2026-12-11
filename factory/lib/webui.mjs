// Zero-dependency web UI for a factory run: serves an auto-refreshing page
// backed by the persisted registry, the supervisor log tail and REPORT.md.
// All state is read fresh from disk on every request — safe to run alongside
// a live `factory run` against the same home.
import { createServer } from "node:http";
import { readFileSync, existsSync, statSync, openSync, readSync, closeSync } from "node:fs";
import { join, dirname } from "node:path";
import { fileURLToPath } from "node:url";

const __dirname = dirname(fileURLToPath(import.meta.url));
const UI_PATH = join(__dirname, "..", "ui", "index.html");
const LOG_TAIL_BYTES = 128 * 1024;
const REPORT_MAX_BYTES = 256 * 1024;

/** Last `maxBytes` of a file, returned as an array of lines (first line may be partial-cut and is dropped). */
function tailLines(path, maxBytes = LOG_TAIL_BYTES) {
  let fd;
  try {
    const { size } = statSync(path);
    if (size === 0) return [];
    fd = openSync(path, "r");
    const start = Math.max(0, size - maxBytes);
    const buf = Buffer.alloc(Math.min(maxBytes, size));
    readSync(fd, buf, 0, buf.length, start);
    let text = buf.toString("utf8");
    if (start > 0) {
      const i = text.indexOf("\n");
      if (i >= 0) text = text.slice(i + 1);
    }
    return text.split("\n").filter((l) => l.length > 0);
  } catch {
    return [];
  } finally {
    if (fd !== undefined) closeSync(fd);
  }
}

function readState(home) {
  const state = { now: new Date().toISOString(), home, registry: null, error: null, log: [], report: null };
  const regPath = join(home, "registry.json");
  if (existsSync(regPath)) {
    try {
      state.registry = JSON.parse(readFileSync(regPath, "utf8"));
    } catch (err) {
      state.error = `registry.json unreadable: ${err.message}`;
    }
  } else {
    state.error = "no registry.json yet — the run may not have started";
  }
  state.log = tailLines(join(home, "logs", "supervisor.log")).slice(-80);
  const reportPath = join(home, "REPORT.md");
  if (existsSync(reportPath)) {
    try {
      const { size } = statSync(reportPath);
      state.report = size <= REPORT_MAX_BYTES ? readFileSync(reportPath, "utf8") : tailLines(reportPath, REPORT_MAX_BYTES).join("\n");
    } catch {
      /* ignore */
    }
  }
  return state;
}

export function serveWeb({ home, port = 8791, host = "127.0.0.1" }) {
  const server = createServer((req, res) => {
    const url = (req.url ?? "/").split("?")[0];
    const send = (code, type, body) => {
      res.writeHead(code, { "content-type": type, "cache-control": "no-store" });
      res.end(body);
    };
    try {
      if (url === "/api/state") {
        send(200, "application/json; charset=utf-8", JSON.stringify(readState(home)));
      } else if (url === "/" || url === "/index.html") {
        send(200, "text/html; charset=utf-8", readFileSync(UI_PATH));
      } else if (url === "/favicon.ico") {
        send(204, "image/x-icon", "");
      } else {
        send(404, "text/plain; charset=utf-8", "not found\n");
      }
    } catch (err) {
      send(500, "text/plain; charset=utf-8", `factory ui error: ${err.message}\n`);
    }
  });
  server.listen(port, host, () => {
    console.log(`factory ui: http://${host}:${port}  (home: ${home})`);
    console.log("factory ui: refreshing from disk on every poll; safe to run alongside a live run");
  });
  return server;
}