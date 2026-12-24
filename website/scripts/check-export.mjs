import assert from 'node:assert/strict';
import { readFile, readdir } from 'node:fs/promises';
import { resolve } from 'node:path';

const root = resolve('out');
const pages = [
  ['', '把课本里的词句'],
  ['docs', '用户手册'],
  ['docs/getting-started', '快速开始'],
  ['docs/family', '家长指南'],
  ['docs/practice', '练习与复习'],
  ['docs/audio-offline', '语音、离线与数据'],
  ['docs/faq', '常见问题'],
];
async function render(path) {
  for (const f of [path + '.html', path + '/index.html']) {
    try { return await readFile(root + '/' + f, 'utf8'); } catch(e) { if (e.code !== 'ENOENT') throw e; }
  }
  throw new Error('缺少静态页面: ' + path);
}
for (const [path, title] of pages) {
  const html = await render(path);
  assert.match(html, /lang="zh-CN"/);
  assert.ok(html.includes(title), path + ' 缺少内容');
  assert.doesNotMatch(html, /fleetkite|voxkite/i);
  for (const [, url] of html.matchAll(/(?:href|src)="(\/(?!\/)[^"#?]+)(?:[^"]*)"/g)) {
    const dest = decodeURIComponent(url).replace(/\/$/, '');
    if (!dest || dest.startsWith('/_next/')) continue;
    if (dest.startsWith('/docs')) await render(dest.slice(1));
    if (dest.startsWith('/screenshots/')) {
      const asset = await readFile(root + dest);
      assert.ok(asset.length > 1000);
    }
  }
}
const search = await readFile(root + '/api/search', 'utf8');
assert.doesNotThrow(() => JSON.parse(search));
assert.match(search, /教材/);
assert.match(await readFile(root + '/sitemap.xml', 'utf8'), /\/docs\/practice/);
const top = await readdir(root);
assert.ok(!top.includes('data') && !top.includes('src') && !top.includes('.git'));
console.log('中文首页、6 篇文档、静态索引、sitemap 和截图均通过静态产物验证。');
