/** Positive and negative probes for the offline Wiki quality gate. */

import test from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";

import { checkSite, checkSources } from "./check-docs.ts";
import { route, sources } from "../docs/navigation.ts";

function makeTempSite(t: test.TestContext): {
  root: string;
  site: string;
  write: (rel: string, text: string) => void;
} {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), "check-docs-"));
  t.after(() => fs.rmSync(root, { recursive: true, force: true }));
  const site = path.join(root, "site");
  const write = (rel: string, text: string): void => {
    const target = path.join(site, rel);
    fs.mkdirSync(path.dirname(target), { recursive: true });
    fs.writeFileSync(target, text, "utf8");
  };
  write("index.html", '<h1 id="home">Home</h1>');
  write("en/index.html", '<h1 id="home">Home</h1>');
  return { root, site, write };
}

test("valid relative, root, and same-site links pass", (t) => {
  const { site, write } = makeTempSite(t);
  write("guide/index.html", '<h1 id="section">Guide</h1>');
  write("image.svg", '<svg xmlns="http://www.w3.org/2000/svg"/>');
  write(
    "index.html",
    '<h1 id="home">Home</h1><article>' +
      '<a href="guide/#section">Relative</a>' +
      '<a href="/wiki/guide/?q=1#section">Root</a>' +
      '<a href="https://example.com/wiki/guide/#section">Absolute</a>' +
      '<a href="https://other.example/missing">External</a>' +
      '<img src="image.svg" alt="Example" /></article>',
  );
  assert.deepEqual(
    checkSite(site, "https://example.com/wiki/", { "index.html": ["home"] }),
    [],
  );
});

test("missing page, image, fragment, and legacy anchor fail", (t) => {
  const { site, write } = makeTempSite(t);
  write(
    "index.html",
    '<article><a href="missing/">Page</a>' +
      '<a href="#missing">Fragment</a><img src="missing.png" alt="Screenshot"></article>',
  );
  const errors = checkSite(site, "https://example.com/wiki/", { "index.html": ["old"] });
  assert.ok(errors.some((e) => e.includes("missing target missing/")));
  assert.ok(errors.some((e) => e.includes("missing target missing.png")));
  assert.ok(errors.some((e) => e.includes("missing fragment")));
  assert.ok(errors.some((e) => e.includes("legacy anchor missing")));
});

test("missing translation and unlisted page fail", (t) => {
  const { root } = makeTempSite(t);
  const docs = path.join(root, "docs");
  fs.mkdirSync(docs, { recursive: true });
  fs.writeFileSync(path.join(docs, "index.md"), "# Home");
  fs.writeFileSync(path.join(docs, "extra.md"), "# Extra");
  const errors = checkSources(docs, ["index.md"]);
  assert.ok(errors.some((e) => e.includes("missing translation partner")));
  assert.ok(errors.some((e) => e.includes("no navigation entry")));

  fs.writeFileSync(path.join(docs, "index.en.md"), "# Home");
  fs.writeFileSync(path.join(docs, "extra.en.md"), "# Extra");
  assert.deepEqual(checkSources(docs, ["index.md", "extra.md"]), []);
});

test("english content cannot silently link to chinese", (t) => {
  const { site, write } = makeTempSite(t);
  write("en/index.html", '<article><a href="../">Wrong language</a></article>');
  const errors = checkSite(site, "https://example.com/wiki/", {});
  assert.ok(errors.some((e) => e.includes("changes language")));
});

test("language switch outside article is allowed", (t) => {
  const { site, write } = makeTempSite(t);
  write("en/index.html", '<nav><a href="../">中文</a></nav>');
  assert.deepEqual(checkSite(site, "https://example.com/wiki/", {}), []);
});

test("blank image alt and site escape fail", (t) => {
  const { site, write } = makeTempSite(t);
  write("image.svg", "<svg/>");
  write("index.html", '<article><img src="image.svg"><a href="../outside">Escape</a></article>');
  const errors = checkSite(site, "https://example.com/wiki/", {});
  assert.ok(errors.some((e) => e.includes("lack alt")));
  assert.ok(errors.some((e) => e.includes("escapes")));
});

test("empty site and missing legacy page fail", (t) => {
  const { root } = makeTempSite(t);
  const errors = checkSite(path.join(root, "missing"), "https://example.com/wiki/", {
    "gone/index.html": ["x"],
  });
  assert.ok(errors.some((e) => e.includes("homepages")));
  assert.ok(errors.some((e) => e.includes("legacy page missing")));
});

test("navigation is unique and preserves the bilingual directory URLs", (t) => {
  const { root } = makeTempSite(t);
  assert.ok(checkSources(root, ["index.md", "index.md"]).some((e) => e.includes("duplicate")));
  assert.equal(new Set(sources).size, sources.length);
  assert.equal(route("index.md"), "index.md");
  assert.equal(route("index.en.md"), "en/index.md");
  assert.equal(route("guides/trackers.md"), "guides/trackers/index.md");
  assert.equal(route("guides/trackers.en.md"), "en/guides/trackers/index.md");
});

test("VitePress main content enforces language and alt text", (t) => {
  const { site, write } = makeTempSite(t);
  write("en/index.html", '<main><a href="../">Wrong language</a><img src="pic.svg"></main>');
  const errors = checkSite(site, "https://example.com/wiki/", {});
  assert.ok(errors.some((e) => e.includes("changes language")));
  assert.ok(errors.some((e) => e.includes("lack alt")));
});
