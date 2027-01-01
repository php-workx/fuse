import '@mantine/core/styles.css';
import '@mantine/charts/styles.css';
import { MantineProvider, createTheme } from '@mantine/core';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { StrictMode } from 'react';
import { createRoot } from 'react-dom/client';
import { setNonce } from 'get-nonce';
import { HashRouter } from 'react-router-dom';
import { App } from './app/App';
import { SessionProvider } from './api/session';
import { LiveProvider } from './api/LiveProvider';

const theme = createTheme({
  primaryColor: 'indigo',
  colors: {dark: ['#e6edf7','#bdc8d8','#a0aec0','#78879b','#526174','#3c485a','#303a49','#1c2633','#151b25','#10141b']},
  defaultRadius: 'md',
  fontFamily: 'system-ui, -apple-system, BlinkMacSystemFont, sans-serif',
});
const queryClient = new QueryClient({ defaultOptions: { mutations: { retry: false } } });
const getStyleNonce = () => document.querySelector<HTMLMetaElement>('meta[name="fuse-csp-nonce"]')?.content ?? '';
// Mantine's dialog scroll-lock dependency uses get-nonce for its injected style.
setNonce(getStyleNonce());
const clearCache = () => queryClient.clear();
const target = document.getElementById('root');
if (!target) throw new Error('Fuse console root is missing');

createRoot(target).render(
  <StrictMode>
    <MantineProvider theme={theme} defaultColorScheme="dark" getStyleNonce={getStyleNonce}>
      <QueryClientProvider client={queryClient}>
        <HashRouter>
          <SessionProvider onClear={clearCache}><LiveProvider><App /></LiveProvider></SessionProvider>
        </HashRouter>
      </QueryClientProvider>
    </MantineProvider>
  </StrictMode>,
);
