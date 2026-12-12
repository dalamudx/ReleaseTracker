/** Validate bilingual Wiki sources and locally built links without network access. */

import fs from "node:fs";
import path from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";

const SCRIPT_DIR = path.dirname(fileURLToPath(import.meta.url));
const ROOT = path.resolve(SCRIPT_DIR, "..", "..");
const LEGACY_PAGES = new Set(["configuration/flow.md", "limitations.md"]);

interface ParsedPage {
  ids: Set<string>;
  links: Array<{ href: string; inArticle: boolean }>;
  missingAlt: number;
}

export interface MkdocsConfig {
  siteUrl: string;
  docsDir: string;
  nav: string[];
}

function decodeHtmlEntities(input: string): string {
  return input.replace(/&(#x[0-9a-fA-F]+|#\d+|[a-zA-Z]+);/g, (full, entity: string) => {
    if (entity.startsWith("#x") || entity.startsWith("#X")) {
      const code = Number.parseInt(entity.slice(2), 16);
      return Number.isFinite(code) ? String.fromCodePoint(code) : full;
    }
    if (entity.startsWith("#")) {
      const code = Number.parseInt(entity.slice(1), 10);
      return Number.isFinite(code) ? String.fromCodePoint(code) : full;
    }
    switch (entity) {
      case "amp":
        return "&";
      case "lt":
        return "<";
      case "gt":
        return ">";
      case "quot":
        return '"';
      case "apos":
        return "'";
      default:
        return full;
    }
  });
}

function parseAttributes(raw: string): Record<string, string> {
  const attrs: Record<string, string> = {};
  const attrRe = /([^\s=/>]+)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>`]+)))?/g;
  let match: RegExpExecArray | null;
  while ((match = attrRe.exec(raw)) !== null) {
    const name = match[1].toLowerCase();
    const val = match[2] ?? match[3] ?? match[4] ?? "";
    attrs[name] = decodeHtmlEntities(val);
  }
  return attrs;
}

export function parsePage(html: string): ParsedPage {
  const ids = new Set<string>();
  const links: Array<{ href: string; inArticle: boolean }> = [];
  let missingAlt = 0;
  let articleDepth = 0;
  let i = 0;

  while (i < html.length) {
    const lt = html.indexOf("<", i);
    if (lt === -1) break;

    if (html.startsWith("<!--", lt)) {
      const endComment = html.indexOf("-->", lt + 4);
      i = endComment === -1 ? html.length : endComment + 3;
      continue;
    }

    if (html.startsWith("<!", lt) || html.startsWith("<?", lt)) {
      const gt = html.indexOf(">", lt + 2);
      i = gt === -1 ? html.length : gt + 1;
      continue;
    }

    // Find tag end while respecting quoted attribute values.
    let pos = lt + 1;
    let quote: string | null = null;
    while (pos < html.length) {
      const ch = html[pos];
      if (quote) {
        if (ch === quote) quote = null;
      } else if (ch === '"' || ch === "'") {
        quote = ch;
      } else if (ch === ">") {
        break;
      }
      pos++;
    }
    if (pos >= html.length) break;

    const rawTag = html.slice(lt + 1, pos).trim();
    i = pos + 1;

    if (!rawTag) continue;
    if (rawTag.startsWith("/")) {
      const closeName = rawTag.slice(1).trim().toLowerCase();
      if (closeName === "article" && articleDepth > 0) {
        articleDepth--;
      }
      continue;
    }

    const nameMatch = /^([A-Za-z][A-Za-z0-9:-]*)/.exec(rawTag);
    if (!nameMatch) continue;
    const tag = nameMatch[1].toLowerCase();
    let rest = rawTag.slice(nameMatch[0].length);
    if (rest.endsWith("/")) {
      rest = rest.slice(0, -1);
    }
    const attrs = parseAttributes(rest);

    if (attrs.id) {
      ids.add(attrs.id);
    }
    if (tag === "article") {
      articleDepth++;
    }
    if ((tag === "a" || tag === "link") && attrs.href) {
      links.push({ href: attrs.href, inArticle: articleDepth > 0 });
    }
    if ((tag === "img" || tag === "script") && attrs.src) {
      links.push({ href: attrs.src, inArticle: false });
    }
    if (tag === "img" && articleDepth > 0 && !(attrs.alt ?? "").trim()) {
      missingAlt++;
    }

    if (tag === "script" || tag === "style") {
      const closeRe = new RegExp("</" + tag + "\\s*>", "i");
      const tail = html.slice(i);
      const closeMatch = closeRe.exec(tail);
      i = closeMatch ? i + closeMatch.index + closeMatch[0].length : html.length;
    }
  }

  return { ids, links, missingAlt };
}

export function navPaths(nav: unknown): string[] {
  if (typeof nav === "string") {
    return nav.endsWith(".md") ? [nav] : [];
  }
  if (Array.isArray(nav)) {
    return nav.flatMap((item) => navPaths(item));
  }
  if (nav && typeof nav === "object") {
    return Object.values(nav as Record<string, unknown>).flatMap((value) => navPaths(value));
  }
  return [];
}

function unquoteYamlScalar(raw: string): string {
  const trimmed = raw.trim();
  if (
    (trimmed.startsWith('"') && trimmed.endsWith('"')) ||
    (trimmed.startsWith("'") && trimmed.endsWith("'"))
  ) {
    return trimmed.slice(1, -1);
  }
  return trimmed;
}

export function parseMkdocsConfig(configPath: string): MkdocsConfig {
  const text = fs.readFileSync(configPath, "utf8");
  const lines = text.split(/\r?\n/);
  let siteUrl = "";
  let docsDir = "docs";
  const nav: string[] = [];
  let inNav = false;

  for (const line of lines) {
    const trimmed = line.trim();
    if (!trimmed || trimmed.startsWith("#")) continue;

    const isTopLevel = !/^\s/.test(line);
    if (isTopLevel) {
      inNav = false;
      const topMatch = /^([A-Za-z0-9_]+):\s*(.*)$/.exec(line);
      if (!topMatch) continue;
      const [, key, rawValue] = topMatch;
      if (key === "site_url") {
        siteUrl = unquoteYamlScalar(rawValue);
      } else if (key === "docs_dir") {
        docsDir = unquoteYamlScalar(rawValue);
      } else if (key === "nav") {
        inNav = true;
      }
      continue;
    }

    if (inNav) {
      const itemMatch = /^\s*-\s+(?:[^:]+:\s*)?(.+)$/.exec(line);
      if (!itemMatch) continue;
      const candidate = unquoteYamlScalar(itemMatch[1].replace(/\s+#.*$/, ""));
      if (candidate.endsWith(".md")) {
        nav.push(candidate);
      }
    }
  }

  return {
    siteUrl,
    docsDir: path.resolve(path.dirname(configPath), docsDir),
    nav,
  };
}

function walkFiles(dir: string, ext: string): string[] {
  if (!fs.existsSync(dir)) return [];
  const out: string[] = [];
  const stack = [dir];
  while (stack.length > 0) {
    const current = stack.pop()!;
    for (const entry of fs.readdirSync(current, { withFileTypes: true })) {
      const full = path.join(current, entry.name);
      if (entry.isDirectory()) {
        stack.push(full);
      } else if (entry.isFile() && entry.name.endsWith(ext)) {
        out.push(full);
      }
    }
  }
  out.sort();
  return out;
}

function toPosixRelative(base: string, target: string): string {
  return path.relative(base, target).split(path.sep).join("/");
}

function isRelativeTo(target: string, base: string): boolean {
  const rel = path.relative(base, target);
  return rel === "" || (!rel.startsWith("..") && !path.isAbsolute(rel));
}

function safeDecode(raw: string): string {
  try {
    return decodeURIComponent(raw);
  } catch {
    return raw;
  }
}

function splitUrl(raw: string): {
  scheme: string;
  netloc: string;
  urlPath: string;
  fragment: string;
} {
  const match =
    /^(?:([A-Za-z][A-Za-z0-9+.-]*):)?(?:\/\/([^/?#]*))?([^?#]*)(?:\?[^#]*)?(?:#(.*))?$/.exec(
      raw,
    );
  return {
    scheme: (match?.[1] ?? "").toLowerCase(),
    netloc: match?.[2] ?? "",
    urlPath: match?.[3] ?? "",
    fragment: match?.[4] ?? "",
  };
}

export function checkSources(docsDir: string, nav: string[]): string[] {
  const errors: string[] = [];
  const paths = new Set(walkFiles(docsDir, ".md").map((p) => toPosixRelative(docsDir, p)));
  const primary = new Set([...paths].filter((p) => !p.endsWith(".en.md")));

  for (const rel of [...paths].sort()) {
    const partner = rel.endsWith(".en.md")
      ? rel.slice(0, -6) + ".md"
      : rel.slice(0, -3) + ".en.md";
    if (!paths.has(partner)) {
      errors.push(rel + ": missing translation partner " + partner);
    }
  }
  for (const rel of nav) {
    if (!primary.has(rel)) {
      errors.push("navigation points to a missing/default-language page: " + rel);
    }
  }
  const navSet = new Set(nav);
  for (const rel of [...primary].sort()) {
    if (!navSet.has(rel) && !LEGACY_PAGES.has(rel)) {
      errors.push("page has no navigation entry: " + rel);
    }
  }
  if (nav.length !== navSet.size) {
    errors.push("navigation has duplicate page entries");
  }
  return errors;
}

function localTarget(
  siteRoot: string,
  pagePath: string,
  href: string,
  siteUrl: string,
): { target: string; fragment: string } | null {
  const link = splitUrl(href);
  const base = splitUrl(siteUrl);
  const prefixNoSlash = base.urlPath.replace(/\/+$/, "");
  const prefix = prefixNoSlash + "/";
  let linkPath = safeDecode(link.urlPath);

  if (link.scheme || link.netloc) {
    if (link.scheme !== base.scheme || link.netloc !== base.netloc) {
      return null;
    }
    if (linkPath !== prefixNoSlash && !linkPath.startsWith(prefix)) {
      return null;
    }
  }

  let target: string;
  if (!linkPath) {
    target = pagePath;
  } else if (linkPath.startsWith("/")) {
    if (linkPath === prefixNoSlash) {
      linkPath = prefix;
    }
    if (!linkPath.startsWith(prefix)) {
      throw new Error("root-relative link is outside the site base path");
    }
    target = path.resolve(siteRoot, linkPath.slice(prefix.length));
  } else {
    target = path.resolve(path.dirname(pagePath), linkPath);
  }

  if (!isRelativeTo(target, siteRoot)) {
    throw new Error("link escapes the built site");
  }
  if (fs.existsSync(target) && fs.statSync(target).isDirectory()) {
    target = path.join(target, "index.html");
  }
  return { target, fragment: safeDecode(link.fragment) };
}

export function checkSite(
  siteDir: string,
  siteUrl: string,
  legacy: Record<string, string[]>,
): string[] {
  const siteRoot = path.resolve(siteDir);
  const pages = new Map<string, ParsedPage>();
  for (const file of walkFiles(siteRoot, ".html")) {
    pages.set(path.resolve(file), parsePage(fs.readFileSync(file, "utf8")));
  }

  const errors: string[] = [];
  if (
    !pages.has(path.join(siteRoot, "index.html")) ||
    !pages.has(path.join(siteRoot, "en", "index.html"))
  ) {
    errors.push("built site must contain both Chinese and English homepages");
  }

  for (const [pagePath, page] of [...pages.entries()].sort(([a], [b]) => a.localeCompare(b))) {
    const relative = toPosixRelative(siteRoot, pagePath);
    if (page.missingAlt > 0) {
      errors.push(relative + ": " + page.missingAlt + " content images lack alt text");
    }
    for (const { href, inArticle } of page.links) {
      let resolved: { target: string; fragment: string } | null;
      try {
        resolved = localTarget(siteRoot, pagePath, href, siteUrl);
      } catch (err) {
        errors.push(relative + ": " + href + ": " + (err as Error).message);
        continue;
      }
      if (!resolved) continue;

      const { target, fragment } = resolved;
      if (!fs.existsSync(target) || !fs.statSync(target).isFile()) {
        errors.push(relative + ": missing target " + href);
        continue;
      }
      const targetPage = pages.get(target);
      if (targetPage) {
        if (fragment && !targetPage.ids.has(fragment)) {
          errors.push(relative + ": missing fragment " + href);
        }
        if (inArticle) {
          const targetRelative = toPosixRelative(siteRoot, target);
          if (relative.startsWith("en/") !== targetRelative.startsWith("en/")) {
            errors.push(relative + ": content link changes language: " + href);
          }
        }
      }
    }
  }

  for (const [relative, ids] of Object.entries(legacy)) {
    const target = path.resolve(siteRoot, relative);
    const page = pages.get(target);
    if (!page) {
      errors.push("legacy page missing: " + relative);
      continue;
    }
    for (const anchor of ids) {
      if (!page.ids.has(anchor)) {
        errors.push("legacy anchor missing: " + relative + "#" + anchor);
      }
    }
  }

  return errors;
}

function main(argv: string[]): number {
  let siteDir = path.join(ROOT, "site");
  for (let i = 0; i < argv.length; i++) {
    if (argv[i] === "--site-dir" && i + 1 < argv.length) {
      siteDir = path.resolve(argv[i + 1]);
      i++;
    } else if (argv[i].startsWith("--site-dir=")) {
      siteDir = path.resolve(argv[i].slice("--site-dir=".length));
    } else {
      console.error("Unknown argument: " + argv[i]);
      return 2;
    }
  }

  const config = parseMkdocsConfig(path.join(ROOT, "mkdocs.yml"));
  const legacy = JSON.parse(
    fs.readFileSync(path.join(SCRIPT_DIR, "docs-legacy-anchors.json"), "utf8"),
  ) as Record<string, string[]>;

  const errors = [
    ...checkSources(config.docsDir, config.nav),
    ...checkSite(siteDir, config.siteUrl, legacy),
  ];

  if (errors.length > 0) {
    console.log("Wiki checks failed:");
    for (const err of errors) {
      console.log("- " + err);
    }
    return 1;
  }

  const anchorCount = Object.values(legacy).reduce((sum, list) => sum + list.length, 0);
  console.log(
    "Wiki checks passed: " +
      config.nav.length +
      " bilingual topics; local links, images, languages, and " +
      anchorCount +
      " legacy anchors verified.",
  );
  return 0;
}

if (process.argv[1] && pathToFileURL(path.resolve(process.argv[1])).href === import.meta.url) {
  process.exit(main(process.argv.slice(2)));
}
