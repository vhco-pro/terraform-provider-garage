import { copyFileSync, mkdirSync, readFileSync } from 'node:fs';
import { join } from 'node:path';

const { flat: pages } = JSON.parse(readFileSync('dist/docs-index.json', 'utf8'));

for (const name of Object.keys(pages)) {
  if (!/^(?:[a-z-]+\/)?[a-z_]+\.md$/.test(name)) {
    throw new Error(`Invalid Pages route: ${name}`);
  }
  const directory = join('dist', 'docs', name.slice(0, -3));
  mkdirSync(directory, { recursive: true });
  copyFileSync('dist/index.html', join(directory, 'index.html'));
}
