import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test, type TestContext } from "node:test";
import { fileURLToPath } from "node:url";

function repository(t: TestContext) {
  const cwd = mkdtempSync(join(tmpdir(), "release-notes-"));
  t.after(() => rmSync(cwd, { recursive: true, force: true }));
  const env = { ...process.env, GIT_CONFIG_GLOBAL: "/dev/null", GITHUB_REPOSITORY: "owner/project" };
  const git = (...args: string[]) => execFileSync("git", ["-c", "user.name=Fixture", "-c", "user.email=fixture@example.org", ...args], { cwd, env });
  git("init", "-q", "-b", "main");
  const commit = (message: string) => git("commit", "--allow-empty", "-qm", message);
  const notes = () => execFileSync(process.execPath,
    [fileURLToPath(new URL("./release-notes.ts", import.meta.url)), "v1.2.3"], { cwd, env, encoding: "utf8" });
  return { git, commit, notes };
}

test("ordinary merges include each change once, using only the previous mainline tag", t => {
  const { git, commit, notes } = repository(t);
  commit("fix: already released");
  git("tag", "v1.2.2");
  git("switch", "-qc", "feature");
  commit("feat(auth): support setup codes\n\nPrivate body");
  commit("fix(settings): restore scrolling");
  git("tag", "v9.0.0");
  git("switch", "-q", "main");
  git("merge", "--no-ff", "-qm", "Merge pull request #8", "feature");
  commit("chore(release): bump version to 1.2.3");
  git("tag", "v1.2.3");
  const result = notes();
  assert.match(result, /🚀 New Features\n\n- auth: support setup codes/);
  assert.match(result, /🎨 Improvements and Fixes\n\n- settings: restore scrolling/);
  assert.equal(result.match(/\/commit\//g)?.length, 2);
  assert.match(result, /owner\/project\/compare\/v1\.2\.2\.\.\.v1\.2\.3/);
  assert.doesNotMatch(result, /already released|Private body|Merge pull|bump version|v9\.0\.0/);
});

test("squash titles link to the PR and breaking changes take priority", t => {
  const { commit, notes } = repository(t);
  commit("feat(api)!: remove old endpoint (#42)");
  commit("chore: retire legacy format\n\nBREAKING CHANGE: new format only");
  commit("chore(deps): upgrade dependencies");
  commit("Keep [unclassified](example) changes");
  commit("test: internal checks");
  const result = notes();
  assert.match(result, /⚠️ Breaking Changes\n\n- api: remove old endpoint .*owner\/project\/pull\/42\)\)\n- retire legacy format/);
  assert.match(result, /Other Changes\n\n- deps: upgrade dependencies/);
  assert.ok(result.includes("Keep \\[unclassified\\](example) changes"));
  assert.doesNotMatch(result, /New Features|internal checks|Full Changelog/);
});

test("a version-only release retains upgrade instructions and the comparison without empty sections", t => {
  const { git, commit, notes } = repository(t);
  commit("first release");
  git("tag", "v1.2.2");
  commit("chore(release): bump version to 1.2.3 (#10)");
  const result = notes();
  assert.match(result, /^### 📦 Upgrade\n\n.*`1\.2\.3`/);
  assert.match(result, /docker compose up -d --pull always releasetracker/);
  assert.match(result, /Full Changelog/);
});
