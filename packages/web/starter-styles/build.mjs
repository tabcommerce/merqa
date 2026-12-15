// Compiles src/theme.css with Tailwind into the starter's committed
// assets/theme.css. `--check` rebuilds in memory and fails when the
// committed file differs (scripts/ci/verify.mjs). The theme CLI never runs
// this: themes ship compiled CSS only (docs/theme-development/README.md).
import { spawnSync } from 'node:child_process';
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const here = dirname(fileURLToPath(import.meta.url));
export const THEME = join(here, '../../go/starter/theme');
export const OUTPUT = join(THEME, 'assets/theme.css');
const INPUT = join(here, 'src/theme.css');
const CLI = join(here, 'node_modules/.bin/tailwindcss');

export function build() {
  const dir = mkdtempSync(join(tmpdir(), 'starter-styles-'));
  try {
    const out = join(dir, 'theme.css');
    const result = spawnSync(CLI, ['--input', INPUT, '--output', out, '--minify'], { cwd: here, encoding: 'utf8' });
    if (result.status !== 0) throw new Error(`tailwindcss failed:\n${result.stderr}`);
    return readFileSync(out, 'utf8');
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  const css = build();
  if (process.argv.includes('--check')) {
    let current = '';
    try { current = readFileSync(OUTPUT, 'utf8'); } catch { /* missing counts as stale */ }
    if (current !== css) {
      console.error('packages/go/starter/theme/assets/theme.css is stale: run pnpm --filter @project-w/starter-styles build');
      process.exit(1);
    }
    console.log('starter-styles: theme.css is up to date');
  } else {
    writeFileSync(OUTPUT, css);
    console.log(`starter-styles: wrote ${OUTPUT} (${css.length} bytes)`);
  }
}
