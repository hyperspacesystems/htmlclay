#!/usr/bin/env node
// Copies ClayJS's code list (tests/fixtures/codeset/code-list.json) into the Go code
// fingerprint's embedded copy, byte for byte. `--check` compares the two and writes
// nothing. internal/codeset pins the copy's SHA-256 to its version, so a list that
// changed needs a new version before Go accepts it.
import { readFile, writeFile } from "node:fs/promises";
import path from "node:path";
import { fileURLToPath } from "node:url";

const ROOT = path.resolve(fileURLToPath(new URL("..", import.meta.url)));
const TARGET = path.join(ROOT, "internal", "codeset", "codelist.json");
const SOURCE = path.join("tests", "fixtures", "codeset", "code-list.json");
const USAGE = "usage: node scripts/vendor-code-list.mjs --clayjs <dir> [--check]";

function fail(message) {
  console.error(`vendor-code-list: ${message}`);
  process.exit(1);
}

async function main() {
  const argv = process.argv.slice(2);
  let clayjs = "";
  let checkOnly = false;
  for (let i = 0; i < argv.length; i += 1) {
    if (argv[i] === "--clayjs") {
      clayjs = argv[i + 1] ?? "";
      if (!clayjs || clayjs.startsWith("--")) fail(`--clayjs needs a directory\n${USAGE}`);
      i += 1;
    } else if (argv[i] === "--check") {
      checkOnly = true;
    } else {
      fail(`unknown argument ${argv[i]}\n${USAGE}`);
    }
  }
  if (!clayjs) fail(USAGE);
  const source = await readFile(path.join(path.resolve(clayjs), SOURCE));
  const list = JSON.parse(source.toString("utf8"));
  if (typeof list.version !== "string" || !list.version) fail(`${SOURCE} names no version`);
  if (checkOnly) {
    const current = await readFile(TARGET).catch(() => Buffer.alloc(0));
    if (!current.equals(source)) fail(`internal/codeset/codelist.json differs from ClayJS's ${SOURCE}; run without --check`);
    console.log(`checked code list ${list.version}: the same bytes`);
    return;
  }
  await writeFile(TARGET, source);
  console.log(`vendored code list ${list.version} into internal/codeset/codelist.json`);
}

main().catch((err) => fail(err.message));
