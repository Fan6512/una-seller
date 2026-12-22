#!/usr/bin/env node
// Offline tooling. Never modifies workflows or dispatches jobs.
import { readFileSync, writeFileSync } from 'node:fs';
import { parseGoJSON, verifyEvidence } from './evidence.mjs';
const [mode, first, second, output, ...extra] = process.argv.slice(2);
const read = p => JSON.parse(readFileSync(p, 'utf8'));
const write = (p, value) => writeFileSync(p, JSON.stringify(value, null, 2) + '\n', {flag:'wx'});
try {
  if (!first || !second || !output || extra.length) throw Error('usage');
  if (mode === 'parse') {
    // The capture wrapper must record the actual command exit code; do not infer from logs.
    const manifest = read(second);
    if (!Number.isInteger(manifest.exitCode) || manifest.exitCode < 0) throw Error('invalid-exit-code');
    const report = parseGoJSON(readFileSync(first, 'utf8'));
    write(output, {...manifest, report});
    process.exitCode = manifest.exitCode || (report.issues.length ? 1 : 0);
  } else if (mode === 'gate') {
    const result = verifyEvidence(read(first), read(second));
    write(output, result);
    process.exitCode = result.ok ? 0 : 1;
  } else throw Error('usage');
} catch {
  // Do not print raw event payloads or potentially sensitive file contents.
  console.error('ci-perf evidence: invalid input, I/O failure or usage (parse raw.jsonl manifest.json out.json | gate contract.json evidence.json out.json)');
  process.exitCode = 1;
}
