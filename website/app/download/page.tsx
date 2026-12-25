import Link from 'next/link';
import type { Metadata } from 'next';
import { ArrowUpRight, Download } from 'lucide-react';
import { LatestRelease } from '@/components/latest-release';
import { site } from '@/lib/site';

export const metadata: Metadata = {
  title: '下载与版本',
  description: '查看 LexiKite 的最新正式版本、下载文件和 GitHub 发布记录。',
  alternates: { canonical: '/download/' },
};

export default function DownloadPage() {
  return <>
    <header className="mast"><div className="frame mast-inner">
      <Link href="/" className="brand"><img src="/lexikite.svg" alt="" width={35} height={35} />LexiKite</Link>
      <nav aria-label="站点导航">
        <Link href="/docs/">用户手册</Link>
        <a href={site.app}>打开应用 <ArrowUpRight size={15} aria-hidden /></a>
      </nav>
    </div></header>
    <main className="frame release-page">
      <p className="eyebrow"><Download size={17} aria-hidden />LexiKite 版本发布</p>
      <h1>下载与版本</h1>
      <p className="release-intro">这里只显示 GitHub 的最新正式版本，不展示草稿或预览版本。选择适合你的系统的文件，安装步骤和兼容性以该版本的发布说明为准。</p>
      <aside className="release-notice" aria-labelledby="core-package-title">
        <h2 id="core-package-title">v0.1.0 是核心包</h2>
        <p>可以直接运行网页和 API，但不含 Kokoro 模型、原生语音库、离线词典或教材。生成新发音及依赖新音频的听写需要另外配置语音。<a href="https://github.com/ipadroid/lexikite/blob/main/README.md#快速开始本地开发">查看官方 README 配置说明 <ArrowUpRight size={15} aria-hidden /></a></p>
      </aside>
      <LatestRelease />
      <p className="release-intro">只想先体验？可以 <a href={site.app}>在线打开 LexiKite</a>，不用下载。</p>
    </main>
    <footer className="frame foot"><Link href="/">返回 LexiKite 首页</Link><a href="https://nexdev.work/">NexDev <ArrowUpRight size={14} aria-hidden /></a></footer>
  </>;
}
