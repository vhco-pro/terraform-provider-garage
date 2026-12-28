import { copyFileSync, mkdirSync, readFileSync } from 'node:fs';
import { dirname, join } from 'node:path';

const { flat: pages } = JSON.parse(readFileSync('dist/docs-index.json', 'utf8'));
const routes = new Set(['.']);

for (const name of Object.keys(pages)) {
  if (!/^(?:[a-z-]+\/)?[a-z_]+\.md$/.test(name)) {
    throw new Error(`Invalid Pages route: ${name}`);
  }
  const route = name.slice(0, -3);
  routes.add(route);
  routes.add(dirname(route));
}

for (const route of routes) {
  const directory = join('dist', 'docs', route);
  mkdirSync(directory, { recursive: true });
  copyFileSync('dist/index.html', join(directory, 'index.html'));
}
