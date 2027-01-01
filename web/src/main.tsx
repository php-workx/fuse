import '@mantine/core/styles.css';
import '@mantine/charts/styles.css';
import { MantineProvider, createTheme, localStorageColorSchemeManager, type CSSVariablesResolver } from '@mantine/core';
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
// The default light palette's muted text and semantic chips fail WCAG contrast
// on light console surfaces. Keep the semantic hue but use darker foregrounds.
const contrastVariables: CSSVariablesResolver = () => ({
  variables: {}, dark: {}, light: {
    '--mantine-color-dimmed':'#536176',
    '--mantine-color-placeholder':'#536176',
    '--mantine-color-green-light-color':'#17652e',
    '--mantine-color-green-filled':'#17652e',
    '--mantine-color-yellow-light-color':'#805000',
    '--mantine-color-yellow-filled':'#805000',
    '--mantine-color-blue-light-color':'#125b9a',
    '--mantine-color-blue-filled':'#125b9a',
    '--mantine-color-red-light-color':'#a51d27',
    '--mantine-color-red-filled':'#a51d27',
    '--mantine-color-gray-light-color':'#44526a',
    '--mantine-color-gray-filled':'#44526a',
  },
});
const colorSchemeManager=localStorageColorSchemeManager({key:'fuse.console.theme'});
const queryClient = new QueryClient({ defaultOptions: { mutations: { retry: false } } });
const getStyleNonce = () => document.querySelector<HTMLMetaElement>('meta[name="fuse-csp-nonce"]')?.content ?? '';
// Mantine's dialog scroll-lock dependency uses get-nonce for its injected style.
setNonce(getStyleNonce());
const clearCache = () => queryClient.clear();
const target = document.getElementById('root');
if (!target) throw new Error('Fuse console root is missing');

export const consoleRoot = createRoot(target);
consoleRoot.render(
  <StrictMode>
    <MantineProvider theme={theme} defaultColorScheme="dark" colorSchemeManager={colorSchemeManager} cssVariablesResolver={contrastVariables} getStyleNonce={getStyleNonce}>
      <QueryClientProvider client={queryClient}>
        <HashRouter>
          <SessionProvider onClear={clearCache}><LiveProvider><App /></LiveProvider></SessionProvider>
        </HashRouter>
      </QueryClientProvider>
    </MantineProvider>
  </StrictMode>,
);
