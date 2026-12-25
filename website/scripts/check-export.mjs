import assert from 'node:assert/strict';
import { readFile, readdir } from 'node:fs/promises';
import { resolve } from 'node:path';
import { parseLatestRelease, releasesUrl } from '../lib/releases.ts';

const published = {
  tag_name: 'v0.1.0', draft: false, prerelease: false, published_at: '2026-12-25T00:00:00Z',
  html_url: 'https://example.invalid/forged',
  assets: [
    { name: 'LexiKite-windows-amd64.zip', browser_download_url: releasesUrl + '/download/v0.1.0/LexiKite-windows-amd64.zip' },
    { name: 'unsafe.zip', browser_download_url: 'javascript:alert(1)' },
    { name: 'old.zip', browser_download_url: releasesUrl + '/download/v0.0.1/old.zip' },
  ],
};
const latest = parseLatestRelease(published);
assert.ok(latest);
assert.equal(latest.tag, 'v0.1.0');
assert.equal(latest.url, releasesUrl + '/tag/v0.1.0');
assert.deepEqual(latest.assets.map((asset) => asset.name), ['LexiKite-windows-amd64.zip']);
assert.equal(parseLatestRelease({ ...published, draft: true }), null);
assert.equal(parseLatestRelease({ ...published, prerelease: true }), null);
assert.equal(parseLatestRelease({ ...published, tag_name: 'v0.1.0-rc.1' }), null);
assert.equal(parseLatestRelease(null), null);

const root = resolve('out');
const pages = [
  ['', '把课本里的词句'],
  ['download', '下载与版本'],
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
    if (dest === '/download') await render('download');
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
const sitemap = await readFile(root + '/sitemap.xml', 'utf8');
assert.match(sitemap, /\/docs\/practice/);
assert.match(sitemap, /\/download\//);
const download = await render('download');
assert.ok(download.includes(releasesUrl));
assert.match(download, /v0\.1\.0 是核心包/);
assert.match(download, /不含 Kokoro 模型、原生语音库、离线词典或教材/);
assert.match(download, /href="https:\/\/github\.com\/ipadroid\/lexikite\/blob\/main\/README\.md#/);
assert.match(await render(''), /href="\/download\/"/);
const top = await readdir(root);
assert.ok(!top.includes('data') && !top.includes('src') && !top.includes('.git'));
console.log('中文首页、6 篇文档、下载页、发布数据校验、静态索引、sitemap 和截图均通过验证。');
