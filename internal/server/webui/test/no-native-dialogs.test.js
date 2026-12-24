import { describe, expect, it } from 'vitest';
import { readFileSync, readdirSync, statSync } from 'node:fs';
import { join, resolve } from 'node:path';

const srcDir = resolve(import.meta.dirname, '../src');

function files(dir) {
  const out = [];
  for (const name of readdirSync(dir)) {
    const full = join(dir, name);
    if (statSync(full).isDirectory()) out.push(...files(full));
    else if (/\.(jsx?|css)$/.test(name)) out.push(full);
  }
  return out;
}

describe('custom dialogs only', () => {
  it('does not call native alert/confirm/prompt anywhere in the UI source', () => {
    const offenders = [];
    for (const file of files(srcDir)) {
      const text = readFileSync(file, 'utf8');
      // Catch explicit window.* calls as well as bare global calls. Calls
      // through the custom dialog context are qualified with `dialogs.` and
      // are intentionally not matched.
      const native = /\bwindow\.(alert|confirm|prompt)\s*\(|(?<![.\w$])(alert|confirm|prompt)\s*\(/g;
      let m;
      while ((m = native.exec(text))) offenders.push(`${file}: ${m[0]}`);
    }
    expect(offenders).toEqual([]);
  });
});
