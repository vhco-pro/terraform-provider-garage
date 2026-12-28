// Copyright 2025 VH & Co BV. Licensed under the Apache License, Version 2.0.
export default {
  root: '../docs',
  output: 'public',
  filter: (path, kind) => kind === 'directory'
    ? ['resources', 'data-sources'].includes(path)
    : /^(index|(?:resources|data-sources)\/[a-z_]+)\.md$/.test(path),
  transform: text => text.replace(/^page_title:/m, 'title:'),
};
