// Run from the repository root: node scripts/ci/check-docs.mjs
import { execFileSync } from 'node:child_process';
import { readFileSync } from 'node:fs';
import { posix as path } from 'node:path';
import assert from 'node:assert/strict';

const files = new Set(execFileSync('git', ['ls-files', '-z'], { encoding: 'utf8' }).split('\0').filter(Boolean));
assert(![...files].some(f => /^docs\/audit\/evidence\//i.test(f)), '验收原件不得入库');
const docs = new Map([...files].filter(f => f.endsWith('.md')).map(f =>
  [f, readFileSync(f, 'utf8').replaceAll('\r\n', '\n')]));
const ledger = docs.get('docs/product/FEATURE-STATUS.md');
const checklist = docs.get('docs/product/ACCEPTANCE.md');
const features = new Map();
const checks = new Map();

function readRows(text, table, label) {
  const start = table.size;
  for (const line of text.split('\n')) {
    if (!line.startsWith('|') || /^\|\s*(ID|功能 ID|:?-+)\s*\|/.test(line)) continue;
    const cells = line.split('|').slice(1, -1).map(s => s.trim());
    const [id, name] = cells;
    assert(cells.length === 5 && cells.every(Boolean) && /^[A-Z]+-[A-Z0-9]+$/.test(id),
      label + ' 表格格式或必填字段错误 ' + id);
    assert(!table.has(id), label + ' 重复 ID ' + id);
    table.set(id, { name, condition: cells[2] });
  }
  assert(table.size > start, label + ' 缺少功能行');
  return table.size - start;
}

const section = ledger.split(/^## 4\. /m)[1]?.split(/^## 5\. /m)[0];
assert(section, '台账缺少第 4 节');
for (const group of section.split(/^### 4\.\d+ /m).slice(1)) {
  const title = group.split('\n')[0];
  assert.equal(readRows(group, features, title), Number(title.match(/（(\d+)）$/)?.[1]), title + ' 数量不符');
}
assert(features.size > 0, '未找到台账分组');
assert.equal(Number(ledger.match(/固定功能 ID：(\d+) 个/)?.[1]), features.size, '台账摘要总数不符');
assert.equal(Number(section.match(/^固定功能 ID 总表（(\d+) 项）/)?.[1]), features.size, '台账第 4 节总数不符');

for (const part of checklist.split(/^## /m)) {
  if (part.includes('| 功能 ID |')) readRows(part, checks, part.split('\n')[0]);
}
for (const [id, { name }] of features) {
  assert.equal(checks.get(id)?.name, name, '验收清单缺项或名称不符 ' + id);
}
for (const id of checks.keys()) assert(features.has(id), '验收清单存在未知 ID ' + id);
const conditions = [...checks.values()].map(row => row.condition);
const waiting = conditions.filter(c => c === '等待').length;
const reused = conditions.filter(c => c === '沿用').length;
const native = conditions.filter(c => c.split('+').includes('实机')).length;
const summary = checklist.split('\n').find(line => line.startsWith('**本轮分流**'));
assert.deepEqual(summary?.match(/\d+(?= 项)/g)?.map(Number),
  [checks.size - waiting - reused, waiting, reused, native], '验收分流统计不符');

// Only tracked targets count. Local evidence must not mask missing files in a clean checkout.
const targets = new Set(files);
for (const file of files) {
  for (let d = path.dirname(file); d !== '.'; d = path.dirname(d)) targets.add(d);
}
let links = 0;
for (const [file, source] of docs) {
  const body = source.replace(/~~~[\s\S]*?~~~|\x60{3}[\s\S]*?\x60{3}/g, '');
  for (const [, url] of body.matchAll(/\]\(([^)\s]+)\)/g)) {
    if (/^(?:[a-z][\w+.-]*:|\/\/)/i.test(url)) continue;
    const relative = decodeURIComponent(url.split(/[?#]/)[0]);
    if (!relative) continue;
    const target = path.join(path.dirname(file), relative).replace(/\/$/, '');
    assert(targets.has(target), file + ' 相对链接不存在 ' + url);
    links++;
  }
}
console.log('Checked ' + features.size + ' features, ' + checks.size + ' acceptance rows, ' +
  docs.size + ' Markdown files and ' + links + ' relative paths.');
