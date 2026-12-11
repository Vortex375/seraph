#!/usr/bin/env node
// factory — run collaborative pi agents against a speckit-style spec.
//
//   factory run --spec <path> [--repo <dir>] [options]
//   factory status [--home <dir>]
//   factory serve [--home <dir>] [--port <n>]   auto-refreshing web UI
import { readdirSync, existsSync, statSync, readFileSync } from "node:fs";
import { join, resolve, basename } from "node:path";
import { fileURLToPath } from "node:url";
import { dirname } from "node:path";
import { Factory } from "../lib/supervisor.mjs";
import { slugify } from "../lib/spec.mjs";

const __dirname = dirname(fileURLToPath(import.meta.url));
const EXT_PATH = join(__dirname, "..", "ext", "factory-bus.ts");

function parseArgs(argv) {
  const args = { _: [] };
  for (let i = 0; i < argv.length; i++) {
    const a = argv[i];
    if (a.startsWith("--")) {
      const key = a.slice(2);
      if (key in { verbose: 1, "auto-merge": 1 }) args[key] = true;
      else args[key.replace(/-([a-z])/g, (_, c) => c.toUpperCase())] = argv[++i];
    } else args._.push(a);
  }
  return args;
}

function usage() {
  console.log(`factory — collaborative multi-agent delivery on the pi harness

Usage:
  factory run --spec <path> [options]     Run the full pipeline against a spec
  factory status [--home <dir>]           Show WP/agent state of a run
  factory serve [--home <dir>] [--port]   Auto-refreshing web UI for a run

run options:
  --spec <path>          Spec dir (tasks.md/spec.md/plan.md) or markdown file
  --repo <dir>           Target git repository (default: cwd)
  --home <dir>           Factory home (default: <repo>/.factory/<spec-slug>)
  --model <pattern>      Model for all agents (default: qwen/qwen4-35b-a3b;
                         override via FACTORY_DEFAULT_MODEL/--model/
                         FACTORY_MODEL or per-role FACTORY_MODEL_<ROLE>)
  --max-wp <n>           Only consider the first n open work packages
  --stage-timeout-min n  Per-turn stall timeout (default 20)
  --wp-budget-min n      Wall-clock budget per WP before incident (default 90)
  --run-timeout-min n    Global run timeout (default 180)
  --max-review-rounds n  Review strikes before escalation (default 3)
  --verbose              Print a status line every watchdog tick

serve options:
  --home <dir>           Factory home (default: most recent under <cwd>/.factory)
  --port <n>             Port to listen on (default: 8791)
  --host <addr>          Bind address (default: 127.0.0.1)

Environment:
  FACTORY_MODEL            default model for all agent sessions
  FACTORY_MODEL_<ROLE>     per-role model override (COORDINATOR, PLANNER, ...)
  FACTORY_TOOLS_<ROLE>     per-role tool allowlist override
`);
}

async function cmdRun(args) {
  if (!args.spec) {
    console.error("factory run: --spec is required");
    process.exit(2);
  }
  const repo = resolve(args.repo ?? process.cwd());
  if (!existsSync(join(repo, ".git"))) {
    console.error(`factory run: ${repo} is not a git repository (need .git for per-WP worktrees)`);
    process.exit(2);
  }
  const specPath = resolve(args.spec);
  const slug = slugify(basename(specPath).replace(/\.(md|markdown)$/, ""));
  const home = resolve(args.home ?? join(repo, ".factory", slug));
  if (args.autoMerge) {
    console.log("note: accepted WP branches are always merged into the base branch now; --auto-merge is a no-op");
  }
  const factory = new Factory({
    repo,
    home,
    extPath: EXT_PATH,
    model: args.model,
    verbose: !!args.verbose,
    stageTimeoutMin: args.stageTimeoutMin ? Number(args.stageTimeoutMin) : undefined,
    wpBudgetMin: args.wpBudgetMin ? Number(args.wpBudgetMin) : undefined,
    runTimeoutMin: args.runTimeoutMin ? Number(args.runTimeoutMin) : undefined,
    maxReviewRounds: args.maxReviewRounds ? Number(args.maxReviewRounds) : undefined,
  });
  const onSignal = () => {
    console.log("\nfactory: interrupt received — shutting down agents gracefully");
    factory.stopped = true;
    factory.shutdown().then(() => process.exit(130));
    setTimeout(() => process.exit(130), 10_000).unref();
  };
  process.on("SIGINT", onSignal);
  process.on("SIGTERM", onSignal);
  const result = await factory.run(specPath);
  console.log(result.byCoordinator ? "\nRun finished by coordinator." : "\nRun finished (forced/auto). See REPORT.md.");
  process.exit(0);
}

function resolveHome(args) {
  let home = args.home ? resolve(args.home) : null;
  if (!home) {
    const root = join(process.cwd(), ".factory");
    if (!existsSync(root)) {
      console.error("no .factory directory under cwd; pass --home");
      process.exit(2);
    }
    home = readdirSync(root)
      .map((d) => ({ d, t: statSync(join(root, d)).mtimeMs }))
      .sort((a, b) => b.t - a.t)[0]?.d;
    if (!home) process.exit(2);
    home = join(root, home);
  }
  return home;
}

function cmdStatus(args) {
  const home = resolveHome(args);
  const regPath = join(home, "registry.json");
  if (!existsSync(regPath)) {
    console.error(`no registry at ${regPath}`);
    process.exit(2);
  }
  const reg = JSON.parse(readFileSync(regPath, "utf8"));
  console.log(`Factory run: ${home}`);
  console.log(`Repo: ${reg.repo}   Updated: ${reg.updatedAt}\n`);
  console.log("WORK PACKAGES");
  for (const w of Object.values(reg.wps)) {
    console.log(
      `  ${w.id.padEnd(8)} [${(w.phase ?? "pending").padEnd(12)}] gen ${w.implGen ?? "-"} rev ${(w.reviewRound ?? 0)}/${w.acceptRound ?? 0}  ${String(w.title).slice(0, 70)}`
    );
  }
  console.log("\nAGENTS");
  for (const a of Object.values(reg.agents)) {
    console.log(`  ${a.sessionId.padEnd(34)} ${String(a.role).padEnd(12)} wp=${String(a.wp ?? "-").padEnd(8)} state=${String(a.state ?? "?").padEnd(9)} last=${a.lastActivity ?? "-"}`);
  }
  if (reg.incidents?.length) {
    console.log("\nRECENT INCIDENTS");
    for (const i of reg.incidents.slice(-8)) console.log(`  ${i.ts} ${i.kind} ${JSON.stringify(Object.fromEntries(Object.entries(i).filter(([k]) => !["ts", "kind"].includes(k))))}`);
  }
}

async function cmdServe(args) {
  const { serveWeb } = await import("../lib/webui.mjs");
  const home = resolveHome(args);
  const port = args.port ? Number(args.port) : 8791;
  if (!Number.isInteger(port) || port < 1 || port > 65535) {
    console.error(`factory serve: invalid --port ${args.port}`);
    process.exit(2);
  }
  const server = serveWeb({ home, port, host: args.host ?? "127.0.0.1" });
  const stop = () => { server.close(); process.exit(0); };
  process.on("SIGINT", stop);
  process.on("SIGTERM", stop);
}

const args = parseArgs(process.argv.slice(2));
const cmd = args._[0];
if (cmd === "run") await cmdRun(args);
else if (cmd === "status") cmdStatus(args);
else if (cmd === "serve") await cmdServe(args);
else {
  usage();
  process.exit(cmd ? 2 : 0);
}