// Copyright 2025 VH & Co BV. Licensed under the Apache License, Version 2.0.
import './main.css';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { useCallback, useEffect, useState } from 'react';
import { createRoot } from 'react-dom/client';
import { DocsEnvironmentProvider, useDocsEnvironment, type DocsLinkProps, type DocsLocation, type DocsTheme } from 'vhcopress/renderer';
import { DocsIndex, DocsThemeSwitch, DocsViewer, type DocsCollection } from 'vhcopress/viewer';

const docs: DocsCollection = {
  id: 'docs', docsBase: '/docs', indexFile: '/docs-index.json', searchIndexFile: '/docs-search-index.json',
  title: 'Garage Terraform provider', description: 'Manage Garage with Terraform and OpenTofu.',
};
const basePath = import.meta.env.BASE_URL.slice(0, -1);
const repository = { url: 'https://github.com/vhco-pro/terraform-provider-garage' };

/** A minimal router on the History API. Any router can take its place. */
function useBrowserLocation() {
  const read = (): DocsLocation => ({ pathname: window.location.pathname.slice(basePath.length).replace(/\/$/, '') || '/docs/index', hash: window.location.hash, key: String(performance.now()) });
  const [location, setLocation] = useState(read);
  useEffect(() => {
    const update = () => { setLocation(read()); };
    window.addEventListener('popstate', update);
    return () => { window.removeEventListener('popstate', update); };
  }, []);
  const navigate = useCallback((to: string, options?: { replace?: boolean }) => {
    window.history[options?.replace ? 'replaceState' : 'pushState'](null, '', basePath + to);
    setLocation(read());
  }, []);
  return { location, navigate };
}

function Link({ to, onClick, ...props }: DocsLinkProps) {
  const { navigate } = useDocsEnvironment();
  return (
    <a {...props} href={basePath + to} onClick={event => {
      onClick?.(event);
      if (event.defaultPrevented || event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
      event.preventDefault();
      navigate(to);
    }} />
  );
}

function App() {
  const { location, navigate } = useBrowserLocation();
  const [theme, setTheme] = useState<DocsTheme>(() => new URLSearchParams(window.location.search).get('theme') === 'dark' ? 'dark' : 'light');
  useEffect(() => { document.documentElement.classList.toggle('dark', theme === 'dark'); }, [theme]);

  const scrollHeader = {
    title: 'Garage docs',
    home: '/docs/index',
    brand: <img src={import.meta.env.BASE_URL + 'brand/vhco.svg'} alt="" width={28} height={28} />,
    actions: <DocsThemeSwitch theme={theme} onThemeChange={setTheme} />,
  };
  const home = location.pathname === '/docs';
  return (
    <DocsEnvironmentProvider value={{ basePath, location, navigate, Link, theme, scrollHeader, repository }}>
      {home ? <DocsIndex collection={docs} /> : <DocsViewer collection={docs} />}
    </DocsEnvironmentProvider>
  );
}

const root = document.getElementById('root');
if (root) createRoot(root).render(<QueryClientProvider client={new QueryClient()}><App /></QueryClientProvider>);
