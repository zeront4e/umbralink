import { build } from 'esbuild';
import { mkdirSync, copyFileSync } from 'node:fs';
import { dirname, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = dirname(fileURLToPath(import.meta.url));
const outdir = resolve(root, 'dist');

mkdirSync(outdir, { recursive: true });

await build({
  absWorkingDir: root,
  entryPoints: {
    app: 'src/main.jsx',
    'app-theme': 'src/app-theme.js',
  },
  bundle: true,
  minify: true,
  sourcemap: false,
  format: 'iife',
  target: ['es2020'],
  jsx: 'automatic',
  jsxImportSource: 'preact',
  outdir,
  entryNames: '[name]',
  logLevel: 'info',
});

await build({
  absWorkingDir: root,
  entryPoints: ['src/styles/app.css'],
  bundle: true,
  minify: true,
  sourcemap: false,
  outdir,
  entryNames: 'app',
  logLevel: 'info',
});
