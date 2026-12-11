import React from 'react';
import ReactDOM from 'react-dom/client';
// Holt's built-in fonts (src/fonts.ts) ship with it, not from the system,
// so they render the same on every machine.
import '@fontsource/roboto/400.css';
import '@fontsource/roboto/500.css';
import '@fontsource/roboto/700.css';
import '@fontsource/fira-code/400.css';
import '@fontsource/cascadia-code/400.css';
import './global.css';
import { HashRouter } from 'react-router-dom';
import { PreferencesProvider } from './preferences';
import App from './App';

ReactDOM.createRoot(document.getElementById('root')!).render(
  <React.StrictMode>
    <PreferencesProvider>
      <HashRouter>
        <App />
      </HashRouter>
    </PreferencesProvider>
  </React.StrictMode>,
);