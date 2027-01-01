import { mkdtempSync, readdirSync, readFileSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, relative, resolve } from 'node:path';
import { spawnSync } from 'node:child_process';
import { fileURLToPath } from 'node:url';

const web = fileURLToPath(new URL('../', import.meta.url));
const committed = resolve(web, '../internal/webui/dist');
const scratch = mkdtempSync(join(tmpdir(), 'fuse-web-verify-'));

function files(root, dir = root) {
  return readdirSync(dir, { withFileTypes: true })
    .flatMap((entry) => {
      const current = join(dir, entry.name);
      if (entry.isDirectory()) return files(root, current);
      if (!entry.isFile()) throw new Error('Unsupported asset entry');
      return [relative(root, current)];
    })
    .sort();
}

try {
  const result = spawnSync(process.execPath, [
    join(web, 'node_modules', 'vite', 'bin', 'vite.js'),
    'build', '--outDir', scratch, '--emptyOutDir',
  ], { cwd: web, stdio: 'inherit' });
  if (result.status !== 0) throw new Error('Independent web rebuild failed');

  const expected = files(committed);
  const actual = files(scratch);
  if (JSON.stringify(expected) !== JSON.stringify(actual)) {
    throw new Error('Embedded asset inventory is stale; run npm run build');
  }
  for (const path of expected) {
    if (!readFileSync(join(committed, path)).equals(readFileSync(join(scratch, path)))) {
      throw new Error(`Embedded asset ${path} is stale; run npm run build`);
    }
  }
  console.log(`Verified ${expected.length} reproducibly built assets`);
} finally {
  rmSync(scratch, { recursive: true, force: true });
}
