import * as React from 'react';
import { createRoot } from 'react-dom/client';
import '@/styles/globals.css';
import { SftpApp } from '@/features/remote/SftpApp';

createRoot(document.getElementById('root')!).render(
  <React.StrictMode>
    <SftpApp />
  </React.StrictMode>,
);
