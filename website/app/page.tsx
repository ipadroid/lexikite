import Link from 'next/link';
import type { Metadata } from 'next';
import { ArrowUpRight, AudioLines, BookOpen, CalendarCheck, ChevronRight, Layers, NotebookTabs, Sparkles } from 'lucide-react';
import { site } from '@/lib/site';

export const metadata: Metadata = { alternates: { canonical: '/' } };

const features = [
  { icon: BookOpen, title: '按教材掌握词句', text: '用教材、册次和单元组织卡片，知道哪些词已经练过，哪些还要再练。', href: '/docs/family/' },
  { icon: Layers, title: '换题型，练到会用', text: '中译英、英译中、听写、排序和填空，在识记、拼写与句子应用间切换。', href: '/docs/practice/' },
  { icon: CalendarCheck, title: '今天练什么，一眼就懂', text: '今日复习和家庭任务都有入口，按学习档案分别记录孩子的练习进度。', href: '/docs/family/' },
  { icon: AudioLines, title: '词句可以直接听', text: '支持正常和慢速播放，按需下载语音；已下载录音可以离线播放。', href: '/docs/audio-offline/' },
] as const;

export default function Home() {
  return <>
    <header className="mast">
      <div className="frame mast-inner">
        <Link href="/" className="brand"><img src="/lexikite.svg" alt="" width={35} height={35} />LexiKite</Link>
        <nav aria-label="站点导航"><Link href="/docs/">用户手册</Link><a href={site.app}>打开应用 <ArrowUpRight size={15} aria-hidden /></a></nav>
      </div>
    </header>
    <main className="frame">
      <section className="hero" aria-labelledby="hero-title">
        <div className="hero-copy">
          <div className="eyebrow"><Sparkles size={16} aria-hidden />家庭英语学习</div>
          <h1 id="hero-title">把课本里的词句，<br />练成自己的。</h1>
          <p>按教材学习，听读词句，一次练一点。孩子知道下一步学什么，家长也看得见练到哪里。</p>
          <div className="buttons">
            <a className="primary" href={site.app}>打开 LexiKite <ArrowUpRight size={18} aria-hidden /></a>
            <Link href="/docs/getting-started/" className="secondary">快速开始 <ChevronRight size={17} aria-hidden /></Link>
          </div>
        </div>
        <figure className="preview">
          <div className="preview-top"><i /><i /><i /><span>LexiKite · 练习</span></div>
          <a href="/screenshots/practice.webp" aria-label="查看完整练习界面截图">
            <img src="/screenshots/practice.webp" alt="LexiKite 草莓花园主题的练习页面，展示切换单元和专项题型选择" width={1420} height={673} fetchPriority="high" />
          </a>
          <figcaption>真实界面 · 草莓花园主题 · 演示账号</figcaption>
        </figure>
      </section>
      <section className="features" aria-labelledby="features-title">
        <div className="section-top"><p className="eyebrow"><NotebookTabs size={17} aria-hidden />从课本到复习</p><h2 id="features-title">一次学习的四个环节</h2></div>
        <div className="feature-grid">{features.map(({icon: Icon, title, text, href}) => <Link href={href} key={title} className="feature">
          <Icon className="feat-icon" size={21} aria-hidden />
          <h3>{title}</h3><p>{text}</p><span className="feat-more">查看用法 <ChevronRight size={15} aria-hidden /></span>
        </Link>)}</div>
      </section>
      <section className="end-note"><div><h2>第一次用，从一个单元开始。</h2><p>选教材、挑档案、做完一轮练习，再看学习记录。</p></div><Link className="secondary" href="/docs/getting-started/">查看图文指南 <ChevronRight size={17} aria-hidden /></Link></section>
    </main>
    <footer className="frame foot"><span>LexiKite · 学习、探索、快乐成长</span><a href="https://nexdev.work/">NexDev <ArrowUpRight size={14} aria-hidden /></a></footer>
  </>;
}
