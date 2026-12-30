import * as React from 'react';
import { createRoot } from 'react-dom/client';
import '@/styles/globals.css';
import { TerminalApp } from '@/features/remote/TerminalApp';

createRoot(document.getElementById('root')!).render(
  <React.StrictMode>
    <TerminalApp />
  </React.StrictMode>,
);
