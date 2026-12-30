import { readdir, readFile } from 'node:fs/promises';
import path from 'node:path';

const distRoot = path.resolve('dist');
const webRoot = path.resolve('../server-go/web');
const expectedEntries = ['admin.html', 'sftp.html', 'terminal.html', 'THIRD_PARTY_LICENSES.txt'];

function normalizeHTML(htmlText) {
  return htmlText
    .replace(/\r\n?/g, '\n')
    // Vite/Windows checkouts may differ only in terminal blank lines.
    .replace(/\n(?:[\t ]*\n)+(?=[\t ]*<\/body>)/g, '\n')
    .replace(/[\t ]*(?:\n[\t ]*)+$/g, '');
}

const builtEntries = (await readdir(distRoot, { withFileTypes: true }))
  .filter((entry) => entry.isFile())
  .map((entry) => entry.name)
  .sort();
const expected = [...expectedEntries].sort();
const mismatches = [];
if (JSON.stringify(builtEntries) !== JSON.stringify(expected)) {
  mismatches.push(`frontend/dist entries are [${builtEntries.join(', ')}], expected [${expected.join(', ')}]`);
}
for (const relative of expectedEntries) {
  const [built, committed] = await Promise.all([
    readFile(path.join(distRoot, relative), 'utf8').catch(() => null),
    readFile(path.join(webRoot, relative), 'utf8').catch(() => null),
  ]);
  if (built === null) mismatches.push(`${relative}: missing from frontend/dist`);
  else if (committed === null) mismatches.push(`${relative}: missing from server-go/web`);
  else if (normalizeHTML(built) !== normalizeHTML(committed)) mismatches.push(`${relative}: build output differs from server-go/web`);
}
if (mismatches.length) {
  console.error('Frontend build and checked-in Go web HTML are out of sync:');
  for (const mismatch of mismatches) console.error(`- ${mismatch}`);
  process.exitCode = 1;
} else {
  console.log(`Frontend build matches all ${expectedEntries.length} checked-in HTML files (line endings and terminal blank lines normalized).`);
}
