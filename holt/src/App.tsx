import { lazy, useCallback, useEffect, useRef, useState } from 'react';
import { styled } from '@mui/material/styles';
import { RADIUS } from './theme';
import Box from '@mui/material/Box';
import Alert from '@mui/material/Alert';
import Button from '@mui/material/Button';
import Stack from '@mui/material/Stack';
import CircularProgress from '@mui/material/CircularProgress';
import AppBar from '@mui/material/AppBar';
import Toolbar from '@mui/material/Toolbar';
import Typography from '@mui/material/Typography';
import SearchOutlinedIcon from '@mui/icons-material/SearchOutlined';
import ClearIcon from '@mui/icons-material/Clear';
import InputAdornment from '@mui/material/InputAdornment';
import TextField from '@mui/material/TextField';
import IconButton from '@mui/material/IconButton';
import Tooltip from '@mui/material/Tooltip';
import MenuOutlinedIcon from '@mui/icons-material/MenuOutlined';
import MenuOpenOutlinedIcon from '@mui/icons-material/MenuOpenOutlined';
import { Link, Route, Routes, useLocation } from 'react-router-dom';
import KeepAliveRoutes from './KeepAlive';
import { NotificationProvider } from './notifications';
import Sidebar, { SIDEBAR_RAIL, SIDEBAR_WIDTH } from './components/Sidebar';
import { checkStartup } from './startup';
import type { StartupResult } from './startup';
import { isManager } from './boxScope';

const Home = lazy(() => import('./pages/Home'));
const Container = lazy(() => import('./pages/Container'));
const Restore = lazy(() => import('./pages/Restore'));
const Assemble = lazy(() => import('./pages/Assemble'));
const Cleanup = lazy(() => import('./pages/Cleanup'));
const Create = lazy(() => import('./pages/Create'));
const Console = lazy(() => import('./pages/Console'));
const Registry = lazy(() => import('./pages/Registry'));
const Settings = lazy(() => import('./pages/Settings'));
const Verbose = lazy(() => import('./pages/Verbose'));

// Every page in the router below; each stays alive once visited (KeepAlive.tsx).
const PAGE_PATTERNS = [
  '/',
  '/container/:name',
  '/container/:manager/:name',
  '/restore',
  '/assemble',
  '/cleanup',
  '/create',
  '/console',
  '/registry',
  '/settings',
  '/verbose',
];

const StyledToolbar = styled(Toolbar)(({ theme }) => ({
  fontWeight: 700,
  letterSpacing: 0.5,
  color: theme.palette.text.primary,
}));


const COLLAPSED_KEY = 'holt.sidebarCollapsed';

/**
 * Whether the sidebar is collapsed to icons, remembered across restarts. It
 * also sets --holt-sidebar-width, which panels placed beside it use.
 */
function useSidebarCollapsed(): [boolean, (collapsed: boolean) => void] {
  const [collapsed, setCollapsed] = useState(() => localStorage.getItem(COLLAPSED_KEY) === 'true');
  useEffect(() => {
    localStorage.setItem(COLLAPSED_KEY, String(collapsed));
    document.documentElement.style.setProperty('--holt-sidebar-width', `${collapsed ? SIDEBAR_RAIL : SIDEBAR_WIDTH}px`);
  }, [collapsed]);
  return [collapsed, setCollapsed];
}

export default function App() {
  const location = useLocation();
  const [query, setQuery] = useState('');
  const [main, setMain] = useState<HTMLElement | null>(null);
  const [collapsed, setCollapsed] = useSidebarCollapsed();
  const [attempt, setAttempt] = useState(0);
  const [startup, setStartup] = useState<StartupResult | null>(null);
  const pending = useRef<Promise<StartupResult> | null>(null);
  const usedStartup = useRef<StartupResult | null>(null);
  const showTools = location.pathname === '/' || location.pathname === '/registry';

  useEffect(() => {
    let active = true;
    pending.current ??= checkStartup();
    void pending.current.then((result) => {
      if (active) setStartup(result);
    });
    return () => { active = false; };
  }, [attempt]);

  const retry = () => {
    pending.current = null;
    setStartup(null);
    setAttempt((value) => value + 1);
  };

  const takeStartup = useCallback(() => {
    if (usedStartup.current === startup) return null;
    usedStartup.current = startup;
    return startup;
  }, [startup]);

  return (
    <NotificationProvider>
      {/* The app bar and sidebar form one frame; the page sits in it as a
          panel with a rounded corner, and scrolls inside it. */}
      <Box sx={{ display: 'flex', height: '100vh', overflow: 'hidden', bgcolor: 'background.paper' }}>
      <AppBar position="fixed" elevation={0} color="default">
        {/* No gutters: MUI's are 24px on wider windows, which would set the
            menu icon off the line of the sidebar icons below it. */}
        <StyledToolbar disableGutters sx={{ pl: 2, pr: 3, gap: 1 }}>
          <Tooltip title={collapsed ? 'Expand sidebar' : 'Collapse sidebar'}>
            <IconButton aria-label={collapsed ? 'Expand sidebar' : 'Collapse sidebar'} onClick={() => setCollapsed(!collapsed)}>
              {collapsed ? <MenuOutlinedIcon /> : <MenuOpenOutlinedIcon />}
            </IconButton>
          </Tooltip>
          <Typography variant="h6" component="div" sx={{ fontWeight: 700 }}>
            Holt
          </Typography>
          <Box sx={{ ml: 'auto', display: 'flex', alignItems: 'center', gap: 1.5 }}>
            {showTools && (
              <TextField
                hiddenLabel
                size="small"
                value={query}
                onChange={(e) => setQuery(e.target.value)}
                placeholder="Search…"
                sx={{ width: 240 }}
                slotProps={{
                  input: {
                    startAdornment: (
                      <InputAdornment position="start">
                        <SearchOutlinedIcon fontSize="small" sx={{ color: 'text.secondary' }} />
                      </InputAdornment>
                    ),
                    endAdornment: query ? (
                      <InputAdornment position="end">
                        <IconButton
                          aria-label="Clear search"
                          size="small"
                          edge="end"
                          onClick={() => setQuery('')}
                        >
                          <ClearIcon fontSize="small" />
                        </IconButton>
                      </InputAdornment>
                    ) : undefined,
                  },
                }}
              />
            )}
          </Box>
        </StyledToolbar>
      </AppBar>

      <Sidebar collapsed={collapsed} />

      <Box
        component="main"
        ref={setMain}
        sx={{
          flexGrow: 1,
          minWidth: 0,
          p: 3,
          mt: '64px',
          height: 'calc(100vh - 64px)',
          overflow: 'auto',
          bgcolor: 'background.default',
          borderTopLeftRadius: `${RADIUS}px`,
        }}
      >
        <KeepAliveRoutes
          patterns={PAGE_PATTERNS}
          scroller={main}
          fallback={
            <Box sx={{ display: 'flex', justifyContent: 'center', py: 12 }}>
              <CircularProgress />
            </Box>
          }
          render={(page) => {
            const isVerbose = page.pathname === '/verbose';
            const consoleManager = new URLSearchParams(page.search).get('manager');
            const scoped = /^\/container\/(podman|docker|nerdctl)\//.test(page.pathname) ||
              (page.pathname === '/console' && isManager(consoleManager));
            const troubleshooting = page.pathname === '/settings' || page.pathname === '/' || scoped;
            const allowed = isVerbose || startup?.status === 'ready' || (startup?.status === 'engine' && troubleshooting);
            return (
              <>
                {!startup && !isVerbose && <CircularProgress aria-label="Checking Otter" />}
                {startup && startup.status !== 'ready' && !isVerbose && (
                  <Alert severity="error" sx={{ mb: 2, whiteSpace: 'pre-wrap' }}>
                    <Typography sx={{ fontWeight: 600 }} gutterBottom>
                      {startup.status === 'cli' ? 'Holt could not start Otter' : 'Holt could not list containers using the configured engine'}
                    </Typography>
                    <Typography variant="body2">{startup.detail}</Typography>
                    <Stack direction="row" sx={{ gap: 1, mt: 1 }}>
                      <Button color="error" onClick={retry}>Try again</Button>
                      {startup.status === 'engine' && page.pathname !== '/settings' && (
                        <Button component={Link} to="/settings">Settings</Button>
                      )}
                    </Stack>
                  </Alert>
                )}
                {allowed && (
                  <Routes location={page}>
                    <Route path="/" element={<Home search={query} takeStartup={takeStartup} />} />
                    <Route path="/container/:name" element={<Container />} />
                    <Route path="/container/:manager/:name" element={<Container />} />
                    <Route path="/restore" element={<Restore />} />
                    <Route path="/assemble" element={<Assemble />} />
                    <Route path="/cleanup" element={<Cleanup />} />
                    <Route path="/create" element={<Create />} />
                    <Route path="/console" element={<Console key={consoleManager} manager={isManager(consoleManager) ? consoleManager : undefined} />} />
                    <Route path="/registry" element={<Registry search={query} />} />
                    <Route path="/settings" element={<Settings version={startup && startup.status !== 'cli' ? startup.version : ''} />} />
                    <Route path="/verbose" element={<Verbose />} />
                  </Routes>
                )}
              </>
            );
          }}
        />
      </Box>
    </Box>
    </NotificationProvider>
  );
}
