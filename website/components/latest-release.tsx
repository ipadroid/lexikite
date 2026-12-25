'use client';

import { useEffect, useState } from 'react';
import { ArrowUpRight, Download } from 'lucide-react';
import { latestReleaseAPI, parseLatestRelease, releasesUrl, type Release } from '@/lib/releases';

type Load = { status: 'loading' | 'empty' | 'error' } | { status: 'ready'; release: Release };

export function LatestRelease() {
  const [state, setState] = useState<Load>({ status: 'loading' });
  useEffect(() => {
    const controller = new AbortController();
    let active = true;
    const timer = setTimeout(() => controller.abort(), 8000);
    void (async () => {
      try {
        const response = await fetch(latestReleaseAPI, {
          signal: controller.signal, credentials: 'omit', headers: { Accept: 'application/vnd.github+json' },
        });
        if (response.status === 404) {
          if (active) setState({ status: 'empty' });
          return;
        }
        if (!response.ok) throw new Error('GitHub Release request failed');
        const release = parseLatestRelease(await response.json());
        if (active) setState(release ? { status: 'ready', release } : { status: 'empty' });
      } catch {
        if (active) setState({ status: 'error' });
      } finally {
        clearTimeout(timer);
      }
    })();
    return () => { active = false; clearTimeout(timer); controller.abort(); };
  }, []);
  return <section className="release-card" aria-labelledby="latest-title">
    <h2 id="latest-title">最新正式版</h2>
    <div aria-live="polite">
      {state.status === 'ready' ? <>
        <div className="release-version"><strong>{state.release.tag}</strong>{state.release.date && <span>{state.release.date}</span>}</div>
        {state.release.assets.length > 0 ? <ul className="release-assets">{state.release.assets.map(({ name, url }) =>
          <li key={name}><a href={url}><Download size={17} aria-hidden />{name}</a></li>)}</ul>
          : <p>这个版本没有单独上传下载包，请在 GitHub 查看详情。</p>}
        <a className="feat-more" href={state.release.url}>查看这个版本的发布说明 <ArrowUpRight size={15} aria-hidden /></a>
      </> : <p>{state.status === 'loading' ? '正在读取 GitHub 的正式版本…'
        : state.status === 'empty' ? '目前没有可显示的正式版本。'
          : '暂时无法读取最新版本，请直接到 GitHub 查看。'}</p>}
    </div>
    <div className="buttons release-actions">
      <a className="secondary" href={releasesUrl}>GitHub 发布记录 <ArrowUpRight size={15} aria-hidden /></a>
    </div>
  </section>;
}
