// Per-WP git worktrees: collision-free parallel implementation spaces.
// Every WP gets <home>/worktrees/<wp-slug>/ on branch wp/<wp-id>-<slug>.
// Agents for that WP run with cwd inside it; the main checkout is untouched
// until integration (merge) happens after acceptance.
import { execFileSync } from "node:child_process";
import { existsSync, rmSync, mkdirSync } from "node:fs";
import { join } from "node:path";
import { slugify } from "./spec.mjs";

export function git(args, cwd, input) {
  return execFileSync("git", args, { cwd, encoding: "utf8", input, maxBuffer: 32 * 1024 * 1024 }).trim();
}

export function detectBaseBranch(repo) {
  try {
    const branch = git(["symbolic-ref", "--short", "HEAD"], repo);
    if (branch) return branch;
  } catch {}
  throw new Error(`${repo} has no checked-out branch (detached HEAD?); refusing to guess a base`);
}

export function ensureWorktree({ repo, home, wp }) {
  const name = `${wp.id}-${slugify(wp.title)}`.toLowerCase();
  const path = join(home, "worktrees", name);
  const branch = `wp/${wp.id.toLowerCase()}-${slugify(wp.title)}`;
  if (existsSync(path)) return { path, branch, created: false };
  mkdirSync(join(home, "worktrees"), { recursive: true });
  // Fresh branch each run; fail loudly if it already exists (stale run?).
  git(["worktree", "add", path, "-b", branch, baseOf(repo)], repo);
  return { path, branch, created: true };
}

function baseOf(repo) {
  // Branch off the base branch's current tip.
  return detectBaseBranch(repo);
}

export function removeWorktree({ repo, path, force = true }) {
  if (!existsSync(path)) return;
  try {
    git(["worktree", "remove", path, ...(force ? ["--force"] : [])], repo);
  } catch {
    // Last resort: drop the directory and prune.
    rmSync(path, { recursive: true, force: true });
    try {
      git(["worktree", "prune"], repo);
    } catch {}
  }
}

export function wpDiffStat(repo, worktreePath, baseBranch) {
  try {
    const stat = git(["diff", `${baseBranch}...HEAD`, "--stat"], worktreePath);
    const status = git(["status", "--porcelain"], worktreePath);
    return { stat: stat || "(no committed changes)", status: status || "(clean)" };
  } catch (err) {
    return { stat: `(diff failed: ${err.message})`, status: "(unknown)" };
  }
}