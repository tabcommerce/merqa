// Guards for the starter stylesheet (docs/plan/2026-11-04-atelier-2-starter.md D2–D4, D7).
import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync, readdirSync, statSync } from 'node:fs';
import { join, relative } from 'node:path';
import { gzipSync } from 'node:zlib';
import { build, OUTPUT, THEME } from './build.mjs';

const css = () => readFileSync(OUTPUT, 'utf8');
const walk = (dir) => readdirSync(dir).flatMap((name) => {
  const path = join(dir, name);
  return statSync(path).isDirectory() ? walk(path) : [path];
});

test('compiled theme.css matches the source', () => {
  assert.equal(css(), build(), 'assets/theme.css is stale: run pnpm --filter @project-w/starter-styles build');
});

test('the product heart tracks the first line and serif capitals are centered in it', () => {
  const title = readFileSync(join(THEME, 'blocks/_product-title.liquid'), 'utf8');
  assert.match(title, /title-row {{ size }}/);
  const source = readFileSync(join(import.meta.dirname, 'src/theme.css'), 'utf8');
  assert.match(source, /\.title-row \.wishlist-button {[^}]*margin-block: calc\(\(1lh - 2\.5rem\) \/ 2\)/);
  assert.match(source, /\.title-row > :is\(h1, h2, h3\) {[^}]*text-box: trim-both cap alphabetic;[^}]*1lh - 1cap/);
});

test('Base uses the same corners after install, reset and switching back to the preset', () => {
  const config = (name) => JSON.parse(readFileSync(join(THEME, 'config', name), 'utf8'));
  const { current, presets } = config('settings_data.json');
  const schema = config('settings_schema.json').flatMap((group) => group.settings || []);
  const radii = schema.filter(({ id }) => id?.endsWith('_radius') || id?.startsWith('button_border_radius_'));
  for (const { id, default: value } of radii) {
    // Pictures are square, controls carry a hairline corner, color dots are round.
    const expected = id === 'variant_swatch_radius' ? 100 : ['card_radius', 'product_corner_radius', 'card_corner_radius', 'cart_thumbnail_border_radius'].includes(id) ? 0 : 2;
    assert.equal(value, expected, id);
    for (const settings of [current, presets.Base]) {
      assert.equal(settings[id] ?? value, expected, id);
    }
  }
});

// The dock holds round arrows, so it keeps its own capsule whatever corner the store picks for buttons and chips.
test('slideshow controls stay a capsule apart from the global pill radius', () => {
  const source = readFileSync(new URL('./src/theme.css', import.meta.url), 'utf8');
  assert.match(source, /\n  \.slideshow-dock \{[^}]*border-radius: 999px;/);
  assert.match(source, /--merqa-radius-pill: var\(--merqa-radius-button, var\(--merqa-radius\)\);/);
});

// Tailwind only sees literal class names. A class assembled in Liquid
// (grid-cols-{{ n }}) silently has no CSS, so variable values go through
// CSS variables instead (DESIGN.md "Utilities").
test('theme markup has no interpolated utility classes', () => {
  const offenders = [];
  for (const file of walk(THEME).filter((p) => /\.(liquid|js)$/.test(p))) {
    const source = readFileSync(file, 'utf8');
    for (const match of source.matchAll(/class(?:Name)?\s*=\s*(["'`])([\s\S]*?)\1/g)) {
      const value = match[2];
      // A Liquid or JS expression glued to a class fragment ("p-{{ x }}", "{{ x }}-4", "${x}-4").
      if (/[\w:-]-\{\{|\}\}-?[\w]|[\w-]\$\{|\}[\w-]/.test(value.replace(/\{%[\s\S]*?%\}/g, ' '))) offenders.push(`${relative(THEME, file)}: ${value}`);
    }
  }
  assert.deepEqual(offenders, []);
});

// A direction rule that sets a drawer's transform outranks the plain
// dialog.drawer[open] reset, so in RTL an open drawer stays off-screen
// (walkthrough 2026-11-05). Drawers take their closed offset from
// --drawer-x and flip it with --merqa-dir; only [open] sets transform: none.
test('drawer offsets flip by direction without per-direction transforms', () => {
  const source = readFileSync(new URL('./src/theme.css', import.meta.url), 'utf8');
  const offenders = source.split('\n').filter((line) => /\[dir="rtl"\][^{]*dialog\.drawer[^{]*\{[^}]*transform\s*:/.test(line));
  assert.deepEqual(offenders, []);
  assert.match(source, /\[dir="rtl"\]\s*\{[^}]*--merqa-dir:\s*-1/);
});

// On narrow product pages, a translated review label can wrap to two lines.
// The stepper shares that row's height and both facts keep an end-aligned value.
test('recurring purchase controls stretch and keep amounts and dates aligned', () => {
  const source = readFileSync(new URL('./src/theme.css', import.meta.url), 'utf8');
  assert.match(source, /\[data-recurring\] \.buy-row:has\(\[data-plan-checkout\]\) > \.qty\s*\{[^}]*height: auto/);
  assert.match(source, /\.purchase-facts > div\s*\{[^}]*grid-template-columns:/);
  assert.match(source, /\.purchase-facts dd\s*\{[^}]*text-align: end/);
  // A saving keeps its sign with its number in right-to-left text.
  assert.match(source, /\.purchase-saving\s*\{[^}]*unicode-bidi: isolate/);
  assert.match(source, /\.purchase-frequency \.pill small\s*\{[^}]*unicode-bidi: isolate/);
});

// A card that slides up as it is revealed but sits off-screen in a
// horizontal track keeps its offset, makes the track taller than its
// content and lets it scroll vertically (walkthrough 2026-11-05). Cards in
// scrolling tracks only fade.
test('cards in horizontal tracks reveal without moving', () => {
  const source = readFileSync(new URL('./src/theme.css', import.meta.url), 'utf8');
  assert.match(source, /:is\(\.carousel-track, \.look-products\) \.reveal-card \{ translate: none; \}/);
});

// Every swatch (card, product page, featured product, quick view) is the
// same chip; markup passes only the image, the stylesheet places it
// (walkthrough 2026-11-05: card swatches were drawn differently and blurred).
test('swatch markup passes only the image', () => {
  const offenders = [];
  for (const file of walk(THEME).filter((p) => /\.(liquid|js)$/.test(p))) {
    const source = readFileSync(file, 'utf8');
    for (const m of source.matchAll(/--swatch:\s*([^"';]*)/g)) if (!/^url\([^)]*\)\s*$/.test(m[1].trim())) offenders.push(`${relative(THEME, file)}: ${m[0]}`);
  }
  assert.deepEqual(offenders, []);
});

// Focus goes back to the opener when a dialog closes, so a header that turns
// solid on :focus-within turns solid after every mouse close (review
// 2026-11-05). Keyboard focus is :focus-visible.
test('transparent header does not react to mouse focus', () => {
  const source = readFileSync(new URL('./src/theme.css', import.meta.url), 'utf8');
  const rules = source.split('\n').filter((line) => line.includes('[data-transparent]:not('));
  assert.ok(rules.length > 0);
  for (const line of rules) assert.doesNotMatch(line, /:focus-within|:focus-visible/);
});

// Controls revealed on hover must not stay revealed because focus came back
// to them after a mouse close (quick view, carousel arrows: audit
// 2026-11-05). Keyboard focus is :focus-visible. Listed rules are fine:
// typing into a field, pausing a marquee, highlighting a search result.
test('hover-revealed controls follow keyboard focus only', () => {
  const source = readFileSync(new URL('./src/theme.css', import.meta.url), 'utf8');
  const allowed = ['.qty:focus-within', '.cart-field:focus-within', '.announcement-marquee:is(:hover, :focus-within)', '.search-results > li:focus-within'];
  const offenders = source.split('\n').filter((line) => line.includes(':focus-within') && !allowed.some((ok) => line.includes(ok)));
  assert.deepEqual(offenders.map((line) => line.trim().slice(0, 90)), []);
});

// The utility set CLI and AI editors can rely on without running Tailwind is
// listed in DESIGN.md's ```utilities block, using {a,b} expansion.
export function expand(pattern) {
  const m = pattern.match(/\{([^{}]*)\}/);
  if (!m) return [pattern];
  return m[1].split(',').flatMap((part) => expand(pattern.slice(0, m.index) + part + pattern.slice(m.index + m[0].length)));
}
test('documented utilities are present in the compiled css', () => {
  const design = readFileSync(join(THEME, 'DESIGN.md'), 'utf8');
  const block = design.match(/```utilities\n([\s\S]*?)```/);
  assert.ok(block, 'DESIGN.md has a ```utilities block');
  const classes = block[1].split(/\s+/).filter(Boolean).flatMap(expand);
  assert.ok(classes.length > 100, `only ${classes.length} documented utilities`);
  const compiled = css();
  const missing = classes.filter((name) => !compiled.includes('.' + name.replace(/[:/.[\]()%]/g, (c) => '\\' + c) + '{')
    && !compiled.includes('.' + name.replace(/[:/.[\]()%]/g, (c) => '\\' + c) + ':'));
  assert.deepEqual(missing, []);
});

// D4: only these tokens are fluid; each is clamp(rem, rem + vw, rem) so
// browser zoom still scales text (WCAG 1.4.4).
test('fluid tokens use rem bounds and a rem plus vw preferred value', () => {
  const compiled = css();
  for (const name of ['display', 'h1', 'h2', 'h3', 'section']) {
    const m = compiled.match(new RegExp(`--merqa-fluid-${name}:\\s*clamp\\(([^;}]*)\\)`));
    assert.ok(m, `--merqa-fluid-${name} is declared`);
    const parts = m[1].match(/^([\d.]+)rem,\s*([\d.]+)rem\s*\+\s*([\d.]+)vw,\s*([\d.]+)rem$/);
    assert.ok(parts, `--merqa-fluid-${name} is clamp(rem, rem + vw, rem): ${m[1]}`);
    assert.ok(Number(parts[1]) < Number(parts[4]), `--merqa-fluid-${name} min < max`);
  }
  // A viewport unit in a font size must sit inside clamp(rem, rem + vw, rem) so zoom still works (WCAG 1.4.4).
  const viewportOnly = [...compiled.matchAll(/font-size:([^;}]*\d(?:vw|vh|vmin|vmax)[^;}]*)/g)].map((m) => m[1].trim())
    .filter((value) => !/^clamp\([\d.]+rem,\s*[\d.]+rem\s*\+\s*[\d.]+vw,\s*[\d.]+rem\)$/.test(value));
  assert.deepEqual(viewportOnly, [], 'no viewport-only font sizes');
});

test('small labels are sentence case without tracking', () => {
  const compiled = css();
  for (const name of ['t-eyebrow', 'pcard-vendor', 'search-panel__label', 'cart-upsell__title']) {
    const rules = [...compiled.matchAll(new RegExp(`\\.${name}(?![\\w-])[^{}]*\\{([^}]*)\\}`, 'g'))].map((m) => m[1]);
    assert.ok(rules.length, `.${name} is styled`);
    assert.doesNotMatch(rules.join(';'), /uppercase|letter-spacing/, `.${name}`);
  }
});

// D7 budget (gzip): the stylesheet, and scripts the layout loads on every page.
test('theme css and eager js stay within the gzip budget', () => {
  const gz = (path) => gzipSync(readFileSync(path)).length;
  const cssSize = gz(OUTPUT);
  assert.ok(cssSize <= 35 * 1024, `theme.css is ${cssSize} bytes gzip`);
  const layout = readFileSync(join(THEME, 'layout/theme.liquid'), 'utf8');
  const eager = [...layout.matchAll(/<script\b[^>]*\bsrc="\{\{\s*'([^']+\.js)'\s*\|\s*asset_url\s*\}\}"/g), ...layout.matchAll(/\{\{\s*'([^']+\.js)'\s*\|\s*asset_url\s*\|\s*script_tag\s*\}\}/g)].map((m) => m[1]);
  assert.ok(eager.length > 0, 'the layout loads its scripts by asset_url');
  const jsSize = eager.reduce((sum, name) => sum + gz(join(THEME, 'assets', name)), 0);
  // Price disclosures stay eager. Page-specific forms, recently viewed products and video load separately.
  assert.ok(jsSize <= 31 * 1024, `eager js (${eager.join(', ')}) is ${jsSize} bytes gzip`);
});
