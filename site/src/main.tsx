// Copyright 2025 VH & Co BV. Licensed under the Apache License, Version 2.0.
import './main.css';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { useCallback, useEffect, useRef, useState } from 'react';
import { createRoot } from 'react-dom/client';
import { DocsEnvironmentProvider, useDocsEnvironment, type DocsLinkProps, type DocsLocation, type DocsTheme } from 'vhcopress/renderer';
import { DocsIndex, DocsThemeSwitch, DocsViewer, GitHubIcon, type DocsCollection } from 'vhcopress/viewer';

const docs: DocsCollection = {
  id: 'docs', docsBase: '/docs', indexFile: '/docs-index.json', searchIndexFile: '/docs-search-index.json',
  title: 'Garage Terraform provider', description: 'Manage Garage with Terraform and OpenTofu.',
};
const basePath = import.meta.env.BASE_URL.slice(0, -1);
const companySite = 'https://vhco.pro';
const companyGitHub = 'https://github.com/vhco-pro';
const companyLinks = [
  { label: 'Home', path: '/' },
  { label: 'Projects', path: '/projects/' },
  { label: 'Blog', path: '/blog/' },
  { label: 'People', path: '/#people' },
  { label: 'Contact', path: '/#work-with-me' },
  { label: 'Private', path: '/private/' },
];
const navLink = 'rounded-sm px-3 py-2 text-sm font-medium hover:bg-muted focus-visible:outline-2 focus-visible:outline-ring';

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

function CompanyNavigation({ close }: { close?: () => void }) {
  return (
    <>
      {companyLinks.map(({ label, path }) => (
        <a key={path} className={navLink} href={companySite + path} onClick={close}>{label}</a>
      ))}
      <Link to="/docs/index" className={navLink} onClick={close}>Garage docs</Link>
    </>
  );
}

function App() {
  const { location, navigate } = useBrowserLocation();
  const [theme, setTheme] = useState<DocsTheme>(() => new URLSearchParams(window.location.search).get('theme') === 'dark' ? 'dark' : 'light');
  const [navigation, setNavigation] = useState<HTMLSpanElement | null>(null);
  const [contents, setContents] = useState<HTMLSpanElement | null>(null);
  const siteMenu = useRef<HTMLDetailsElement>(null);
  useEffect(() => { document.documentElement.classList.toggle('dark', theme === 'dark'); }, [theme]);

  const home = /^\/(?:docs\/?)?$/.test(location.pathname);
  const mobileNavigation = (close?: () => void) => (
    <nav aria-label="VH & Co website" className="flex flex-col">
      <CompanyNavigation close={close} />
      <div className="mt-1 flex min-h-11 items-center gap-2 border-t border-border px-3">
        <DocsThemeSwitch theme={theme} onThemeChange={setTheme} />
        <a href={companyGitHub} className={navLink} onClick={close}>GitHub</a>
      </div>
    </nav>
  );
  const header = (
    <header className="h-16 border-b border-border bg-background text-foreground">
      <div className="mx-auto flex h-full max-w-[90rem] items-center justify-between gap-2 px-4 sm:px-8">
        <a href={companySite + '/'} className="flex shrink-0 items-center gap-2 rounded-sm font-semibold focus-visible:outline-2 focus-visible:outline-ring">
          <img src={import.meta.env.BASE_URL + 'brand/vhco.svg'} alt="" width="24" height="24" />
          VH &amp; Co
        </a>
        <div className="flex items-center gap-2">
          <nav aria-label="VH & Co website" className="hidden items-center lg:flex">
            <CompanyNavigation />
            <div className="ml-1 border-x border-border px-2">
              <DocsThemeSwitch theme={theme} onThemeChange={setTheme} />
            </div>
            <a href={companyGitHub} aria-label="VH & Co on GitHub" className={navLink}>
              <GitHubIcon className="size-5" />
            </a>
          </nav>
          {home ? (
            <details ref={siteMenu} className="relative lg:hidden">
              <summary className={`${navLink} cursor-pointer list-none`}>Navigation</summary>
              <div className="absolute right-0 mt-2 w-52 rounded-md border border-border bg-background p-2 shadow-lg">
                {mobileNavigation(() => siteMenu.current?.removeAttribute('open'))}
              </div>
            </details>
          ) : (
            <div className="flex items-center gap-1">
              <span ref={setNavigation} />
              <span ref={setContents} />
            </div>
          )}
        </div>
      </div>
    </header>
  );

  return (
    <DocsEnvironmentProvider value={{
      basePath, location, navigate, Link, theme, header,
      headerPaneSlots: { navigation, contents, mobileNavigationContent: mobileNavigation },
    }}>
      <div data-docs-host-header>
        {home ? (
          <>
            <div className="sticky top-0 z-40">{header}</div>
            <DocsIndex collection={docs} />
          </>
        ) : <DocsViewer collection={docs} />}
      </div>
    </DocsEnvironmentProvider>
  );
}

const root = document.getElementById('root');
if (root) createRoot(root).render(<QueryClientProvider client={new QueryClient()}><App /></QueryClientProvider>);
