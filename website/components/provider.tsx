'use client';
import { RootProvider } from 'fumadocs-ui/provider/next';
import { zhCN } from '@fumadocs/language/zh-cn';
import type { ReactNode } from 'react';
import DocsSearch from './search';

export function Provider({ children }: { children: ReactNode }) {
  return (
    <RootProvider
      theme={{ enabled: false }}
      i18n={{ locale: 'zh', translations: zhCN().value }}
      search={{ SearchDialog: DocsSearch }}
    >
      {children}
    </RootProvider>
  );
}
