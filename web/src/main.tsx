import '@mantine/core/styles.css';
import { MantineProvider, createTheme } from '@mantine/core';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { StrictMode } from 'react';
import { createRoot } from 'react-dom/client';
import { HashRouter } from 'react-router-dom';
import { App } from './app/App';
import { SessionProvider } from './api/session';
import { LiveProvider } from './api/LiveProvider';

const theme = createTheme({
  primaryColor: 'indigo',
  defaultRadius: 'md',
  fontFamily: 'system-ui, -apple-system, BlinkMacSystemFont, sans-serif',
});
const queryClient = new QueryClient({ defaultOptions: { mutations: { retry: false } } });
const getStyleNonce = () => document.querySelector<HTMLMetaElement>('meta[name="fuse-csp-nonce"]')?.content ?? '';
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
