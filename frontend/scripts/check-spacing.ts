// Reports margin, padding and gap values in internal/web/static/style.css that bypass the
// --space-* scale. Exits 1 when it finds any, so it can gate the build once
// the existing values are migrated.
//   bun run check:spacing           list every offender
//   bun run check:spacing --summary counts only
import { readFileSync } from 'node:fs';

const file = new URL('../../internal/web/static/style.css', import.meta.url);
const css = readFileSync(file, 'utf8');
// Blank out comments but keep newlines, so offsets still map to line numbers.
const text = css.replace(/\/\*[\s\S]*?\*\//g, c => c.replace(/[^\n]/g, ' '));
const lineAt = (offset: number) => text.slice(0, offset).split('\n').length;

const scale = new Map<number, string>();
for (const m of text.matchAll(/--(space-\d+)\s*:\s*(\d+(?:\.\d+)?)px/g)) scale.set(Number(m[2]), m[1]);
const steps = [...scale.keys()].sort((a, b) => a - b);
const token = (px: number) => `var(--${scale.get(px)})`;
const nearest = (px: number) => {
  const below = steps.filter(s => s < px).at(-1), above = steps.find(s => s > px);
  return [below, above].filter(s => s !== undefined).map(s => `${s}px ${token(s!)}`).join(' or ') || 'no step nearby';
};

const spacing = /^(margin|padding|scroll-margin|scroll-padding)(-[a-z-]+)?$|^(gap|row-gap|column-gap)$/;
const selectorAt = (offset: number) => {
  const open = text.lastIndexOf('{', offset);
  const start = Math.max(text.lastIndexOf('}', open), text.lastIndexOf('{', open - 1), text.lastIndexOf(';', open)) + 1;
  return text.slice(start, open).trim().replace(/\s+/g, ' ');
};

type Finding = { line: number; selector: string; declaration: string; value: string; hint: string };
const findings: Finding[] = [];
for (const m of text.matchAll(/(?<=[{;]\s*)([a-z-]+)\s*:\s*([^;{}]+)/g)) {
  const [, property, raw] = m;
  if (!spacing.test(property)) continue;
  // A var() fallback is only reached when the token is missing; that case is reported below.
  const value = raw.replace(/!important/, '').replace(/var\(\s*(--[\w-]+)\s*,[^()]*(?:\([^()]*\)[^()]*)*\)/g, 'var($1)');
  for (const length of value.matchAll(/(-?\d*\.?\d+)(px|rem|em)\b/g)) {
    const amount = Number(length[1]);
    if (amount === 0) continue;
    const px = length[2] === 'px' ? Math.abs(amount) : Math.abs(amount) * 16;
    findings.push({ line: lineAt(m.index!), selector: selectorAt(m.index!), declaration: `${property}: ${raw.trim()}`, value: length[0],
      hint: scale.has(px) ? `on the scale, use ${token(px)}` : `off the scale, use ${nearest(px)}` });
  }
}
for (const m of text.matchAll(/var\(\s*--(space-\d+)/g)) {
  if (![...scale.values()].includes(m[1])) findings.push({ line: lineAt(m.index!), selector: selectorAt(m.index!), declaration: m[0] + ')', value: `--${m[1]}`, hint: 'token is not defined in :root' });
}
findings.sort((a, b) => a.line - b.line);

const offScale = findings.filter(f => f.hint.startsWith('off')).length;
const missing = findings.filter(f => f.hint.startsWith('token')).length;
if (!process.argv.includes('--summary')) {
  for (const f of findings) console.log(`style.css:${f.line}  ${f.selector}\n    ${f.declaration}\n    ${f.value}: ${f.hint}`);
  console.log();
}
const counts = new Map<string, number>();
for (const f of findings) if (f.hint.startsWith('off')) counts.set(f.value, (counts.get(f.value) ?? 0) + 1);
console.log(`Scale: ${steps.map(s => `${s}px`).join(' ')}`);
console.log(`${findings.length} spacing values bypass the scale: ${findings.length - offScale - missing} raw values that match a step, ${offScale} off the scale, ${missing} undefined tokens.`);
if (counts.size) console.log('Off-scale values: ' + [...counts].sort((a, b) => b[1] - a[1]).map(([v, n]) => `${v} ×${n}`).join(', '));
process.exit(findings.length ? 1 : 0);
