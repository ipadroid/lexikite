import type { BaseLayoutProps } from 'fumadocs-ui/layouts/shared';

export const site = {
  name: 'LexiKite',
  url: 'https://lexikite.pages.dev',
  app: 'https://120.78.137.202/',
  description: '面向家庭的英语闪卡工具。按教材练习词句，让孩子有事做，让家长看得见进度。',
};

export const navigation: BaseLayoutProps = {
  nav: {
    title: <><img src="/lexikite.svg" alt="" width={28} height={28} /><span className="font-semibold tracking-tight">LexiKite</span></>,
    url: '/',
  },
  themeSwitch: { enabled: false },
  links: [
    { type: 'main', text: '下载与版本', url: '/download/' },
    { type: 'main', text: '打开应用', url: site.app, external: true },
  ],
};
