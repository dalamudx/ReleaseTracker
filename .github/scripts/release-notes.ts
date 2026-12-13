import { execFileSync } from "node:child_process";

const tag = process.argv[2];
if (!/^v\d+\.\d+\.\d+([-+][0-9A-Za-z.-]+)?$/.test(tag)) {
  throw new Error("Usage: node .github/scripts/release-notes.ts vX.Y.Z");
}

const repo = `https://github.com/${process.env.GITHUB_REPOSITORY || "dalamudx/ReleaseTracker"}`;
const git = (...args: string[]) => execFileSync("git", args, { encoding: "utf8" });
// Follow the release branch, not tags on merged feature branches. --always returns a SHA on first release.
const base = git("describe", "--first-parent", "--tags", "--abbrev=0", "--always",
  "--match", "v[0-9]*.[0-9]*.[0-9]*", "--exclude", tag, "HEAD").trim();
const previous = base.startsWith("v") ? base : null;
const history = git("log", "--no-show-signature", "--no-merges", "--reverse", "-z", "--format=%H%x00%s%x00%b",
  previous ? `${previous}..HEAD` : "HEAD").split("\0");

const incompatible: string[] = [];
const features: string[] = [];
const fixes: string[] = [];
const other: string[] = [];

function escapeMarkdown(text: string) {
  return text.replace(/[\\`*_[\]<>~|]/g, "\\$&");
}

for (let i = 0; i + 2 < history.length; i += 3) {
  const sha = history[i];
  const subject = history[i + 1];
  const body = history[i + 2];
  const pr = subject.match(/ \(#(\d+)\)$/)?.[1];
  const title = subject.replace(/ \(#\d+\)$/, "");
  const match = title.match(/^(\w+)(?:\(([^)]+)\))?(!)?:\s+(.+)$/);
  const [, type, scope, bang, description] = match ?? [];
  const breaking = bang || /^BREAKING[ -]CHANGE:/m.test(body);
  if (!breaking && (type === "test" || type === "style" ||
      (type === "chore" && !scope?.startsWith("deps")))) continue;

  const section = breaking ? incompatible
    : type === "feat" ? features
    : ["fix", "perf", "refactor", "revert"].includes(type) ? fixes
    : other;
  const text = scope ? `${scope}: ${description}` : description || title;
  const link = pr ? `[#${pr}](${repo}/pull/${pr})` : `[${sha.slice(0, 8)}](${repo}/commit/${sha})`;
  section.push(`- ${escapeMarkdown(text)} (${link})`);
}

function printSection(heading: string, items: string[]) {
  if (items.length) console.log(`### ${heading}\n\n${items.join("\n")}\n`);
}

printSection("⚠️ Breaking Changes", incompatible);
printSection("🚀 New Features", features);
printSection("🎨 Improvements and Fixes", fixes);
printSection("🔧 Other Changes", other);
console.log("### 📦 Upgrade\n");
console.log(`If you pin the image version, update the tag to \`${tag.slice(1).replace("+", "-")}\` before running:\n`);
console.log("```bash\ndocker compose up -d --pull always releasetracker\n```\n");
console.log("[Upgrade guide](https://dalamudx.github.io/ReleaseTracker/en/operations/backup-and-upgrade/#upgrade)");
if (previous) console.log(`\n**Full Changelog**: [${previous}...${tag}](${repo}/compare/${previous}...${tag})`);
