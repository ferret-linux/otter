import React from 'react';
import ReactDOM from 'react-dom/client';
// Roboto ships with Holt, not from the system, so Material's weights render
// the same on every machine (MUI's theme already names it first).
import '@fontsource/roboto/400.css';
import '@fontsource/roboto/500.css';
import '@fontsource/roboto/700.css';
import './global.css';
import { ThemeProvider } from '@mui/material/styles';
import CssBaseline from '@mui/material/CssBaseline';
import { HashRouter } from 'react-router-dom';
import { buildTheme } from './theme';
import { DEFAULT_PREFERENCES } from '../electron/preferences';
import App from './App';

ReactDOM.createRoot(document.getElementById('root')!).render(
  <React.StrictMode>
    <ThemeProvider theme={buildTheme(DEFAULT_PREFERENCES, 'dark')}>
      <CssBaseline />
      <HashRouter>
        <App />
      </HashRouter>
    </ThemeProvider>
  </React.StrictMode>,
);