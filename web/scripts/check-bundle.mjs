// Bundle gate (#133): 3D stays a lazy chunk and the main bundle stays lean.
// Run after `vite build`; exits non-zero when the guard is violated.
import { readFileSync, readdirSync } from 'node:fs';
import { gzipSync } from 'node:zlib';
import { join } from 'node:path';

const dist = join(process.cwd(), 'dist');
const assets = readdirSync(join(dist, 'assets'));
const js = assets.filter((f) => f.endsWith('.js'));
const main = js.find((f) => /^index-.*\.js$/.test(f));
const three = js.find((f) => /^FlowGraph3D-.*\.js$/.test(f));
const fail = (msg) => { console.error('bundle gate failed: ' + msg); process.exit(1); };
if (!main) fail('main index-*.js not found');
if (!three) fail('FlowGraph3D lazy chunk missing (3D must be code-split)');
const html = readFileSync(join(dist, 'index.html'), 'utf8');
if (html.includes(three)) fail('FlowGraph3D chunk must not be preloaded by index.html');
const gz = (f) => gzipSync(readFileSync(join(dist, 'assets', f))).length;
const mainGz = gz(main);
const mainLimit = 170 * 1024; // gzip; 3D must never inflate the main bundle
if (mainGz > mainLimit) fail(`main bundle gzip ${(mainGz / 1024).toFixed(1)}KB exceeds ${(mainLimit / 1024).toFixed(0)}KB`);
const mainSrc = readFileSync(join(dist, 'assets', main), 'utf8');
if (mainSrc.includes('WebGLRenderer')) fail('three.js renderer leaked into the main bundle');
console.log(`bundle gate ok: main ${(mainGz / 1024).toFixed(1)}KB gz, 3D lazy chunk ${(gz(three) / 1024).toFixed(1)}KB gz`);
