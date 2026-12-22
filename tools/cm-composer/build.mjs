// npm ci && npm run build → web/vendor/cm-composer.js (window.CalicoCM).
// Versions come from package-lock.json; the license of every bundled package is
// prepended, since the minifier keeps no comments from the sources.
import { build } from 'esbuild';
import { readdirSync, readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';

process.chdir(import.meta.dirname);
const outfile = '../../web/vendor/cm-composer.js';

const result = await build({
  entryPoints: ['entry.mjs'],
  bundle: true,
  minify: true,
  format: 'iife',
  globalName: 'CalicoCM',
  target: 'es2020',
  legalComments: 'none',
  metafile: true,
  write: false,
  outfile,
});

const byLicense = new Map();
const used = Object.entries(Object.values(result.metafile.outputs)[0].inputs).filter(([, i]) => i.bytesInOutput > 0);
const names = new Set(used.map(([p]) => /node_modules\/((?:@[^/]+\/)?[^/]+)\//.exec(p)?.[1]));
for (const name of [...names].filter(Boolean).sort()) {
  const dir = join('node_modules', name);
  const { version } = JSON.parse(readFileSync(join(dir, 'package.json'), 'utf8'));
  const file = readdirSync(dir).find(f => /^licen[cs]e/i.test(f));
  if (!file) throw new Error(`no license file in ${dir}`);
  const text = readFileSync(join(dir, file), 'utf8').trim();
  byLicense.set(text, [...(byLicense.get(text) || []), `${name}@${version}`]);
}

let banner = '/*! Third-party code bundled by tools/cm-composer:\n';
for (const [text, pkgs] of byLicense) banner += `\n${pkgs.join(', ')}\n\n${text}\n`;
writeFileSync(outfile, `${banner}*/\n${result.outputFiles[0].text}`);
