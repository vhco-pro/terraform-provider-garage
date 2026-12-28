// Copyright 2025 VH & Co BV. Licensed under the Apache License, Version 2.0.
import tailwindcss from '@tailwindcss/vite';
import react from '@vitejs/plugin-react';
import { defineConfig } from 'vite';

// A strict policy: no WebAssembly and no inline scripts.
const headers = { 'Content-Security-Policy': "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:" };

export default defineConfig({ base: '/terraform-provider-garage/', plugins: [react(), tailwindcss()], preview: { headers } });
