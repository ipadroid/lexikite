import './global.css';
import type { Metadata } from 'next';
import type { ReactNode } from 'react';
import { Provider } from '@/components/provider';
import { site } from '@/lib/site';

export const metadata: Metadata = {
  metadataBase: new URL(site.url),
  title: { default: 'LexiKite · 家庭英语学习', template: '%s | LexiKite' },
  description: site.description,
  applicationName: site.name,
  icons: { icon: '/lexikite.svg' },
  openGraph: { siteName: site.name, locale: 'zh_CN', type: 'website', images: ['/screenshots/practice.webp'] },
};

export default function Layout({ children }: { children: ReactNode }) {
  return <html lang="zh-CN"><body><Provider>{children}</Provider></body></html>;
}
