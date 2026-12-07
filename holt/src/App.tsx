import { lazy, useState } from 'react';
import { styled } from '@mui/material/styles';
import { RADIUS, selectedTint } from './theme';
import Box from '@mui/material/Box';
import CircularProgress from '@mui/material/CircularProgress';
import AppBar from '@mui/material/AppBar';
import Toolbar from '@mui/material/Toolbar';
import Typography from '@mui/material/Typography';
import Drawer from '@mui/material/Drawer';
import Divider from '@mui/material/Divider';
import List from '@mui/material/List';
import ListItem from '@mui/material/ListItem';
import ListItemButton from '@mui/material/ListItemButton';
import ListItemIcon from '@mui/material/ListItemIcon';
import ListItemText from '@mui/material/ListItemText';
import AddCircleOutlinedIcon from '@mui/icons-material/AddCircleOutlined';
import HomeIcon from '@mui/icons-material/Home';
import LayersIcon from '@mui/icons-material/Layers';
import SettingsIcon from '@mui/icons-material/Settings';
import UnarchiveOutlinedIcon from '@mui/icons-material/UnarchiveOutlined';
import DescriptionOutlinedIcon from '@mui/icons-material/DescriptionOutlined';
import CleaningServicesOutlinedIcon from '@mui/icons-material/CleaningServicesOutlined';
import TerminalOutlinedIcon from '@mui/icons-material/TerminalOutlined';
import ReceiptLongOutlinedIcon from '@mui/icons-material/ReceiptLongOutlined';
import SearchOutlinedIcon from '@mui/icons-material/SearchOutlined';
import ClearIcon from '@mui/icons-material/Clear';
import InputAdornment from '@mui/material/InputAdornment';
import TextField from '@mui/material/TextField';
import IconButton from '@mui/material/IconButton';
import { NavLink, Route, Routes, useLocation } from 'react-router-dom';
import KeepAliveRoutes from './KeepAlive';
import { NotificationProvider, NotificationToggle } from './notifications';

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

const DRAWER_WIDTH = 240;

// Every page in the router below; each stays alive once visited (KeepAlive.tsx).
const PAGE_PATTERNS = [
  '/',
  '/container/:name',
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

const StyledNavLink = styled(NavLink)(({ theme }) => ({
  textDecoration: 'none',
  color: theme.palette.text.primary,
  '&.active .MuiListItemButton-root': {
    backgroundColor: selectedTint,
    color: theme.palette.primary.main,
  },
  '&.active .MuiListItemIcon-root': { color: theme.palette.primary.main },
}));

export default function App() {
  const location = useLocation();
  const [query, setQuery] = useState('');
  const [main, setMain] = useState<HTMLElement | null>(null);
  const showTools = location.pathname === '/' || location.pathname === '/registry';

  const nav = (
    <List>
      <StyledNavLink to="/" end>
        <ListItem disablePadding>
          <ListItemButton>
            <ListItemIcon>
              <HomeIcon />
            </ListItemIcon>
            <ListItemText primary="Home" />
          </ListItemButton>
        </ListItem>
      </StyledNavLink>
      <StyledNavLink to="/create">
        <ListItem disablePadding>
          <ListItemButton>
            <ListItemIcon>
              <AddCircleOutlinedIcon />
            </ListItemIcon>
            <ListItemText primary="Create" />
          </ListItemButton>
        </ListItem>
      </StyledNavLink>
      <StyledNavLink to="/console">
        <ListItem disablePadding>
          <ListItemButton>
            <ListItemIcon>
              <TerminalOutlinedIcon />
            </ListItemIcon>
            <ListItemText primary="Console" />
          </ListItemButton>
        </ListItem>
      </StyledNavLink>
      <StyledNavLink to="/registry">
        <ListItem disablePadding>
          <ListItemButton>
            <ListItemIcon>
              <LayersIcon />
            </ListItemIcon>
            <ListItemText primary="Registry" />
          </ListItemButton>
        </ListItem>
      </StyledNavLink>
      <StyledNavLink to="/assemble">
        <ListItem disablePadding>
          <ListItemButton>
            <ListItemIcon>
              <DescriptionOutlinedIcon />
            </ListItemIcon>
            <ListItemText primary="Assemble" />
          </ListItemButton>
        </ListItem>
      </StyledNavLink>
      <StyledNavLink to="/restore">
        <ListItem disablePadding>
          <ListItemButton>
            <ListItemIcon>
              <UnarchiveOutlinedIcon />
            </ListItemIcon>
            <ListItemText primary="Restore" />
          </ListItemButton>
        </ListItem>
      </StyledNavLink>
    </List>
  );

  const bottomNav = (
    <Box sx={{ mt: 'auto', pb: 1 }}>
      <NotificationToggle />
      <Divider sx={{ mx: 2, mb: 1 }} />
      <StyledNavLink to="/cleanup">
        <ListItem disablePadding>
          <ListItemButton>
            <ListItemIcon>
              <CleaningServicesOutlinedIcon />
            </ListItemIcon>
            <ListItemText primary="Cleanup" />
          </ListItemButton>
        </ListItem>
      </StyledNavLink>
      <StyledNavLink to="/verbose">
        <ListItem disablePadding>
          <ListItemButton>
            <ListItemIcon>
              <ReceiptLongOutlinedIcon />
            </ListItemIcon>
            <ListItemText primary="Verbose" />
          </ListItemButton>
        </ListItem>
      </StyledNavLink>
      <StyledNavLink to="/settings">
        <ListItem disablePadding>
          <ListItemButton>
            <ListItemIcon>
              <SettingsIcon />
            </ListItemIcon>
            <ListItemText primary="Settings" />
          </ListItemButton>
        </ListItem>
      </StyledNavLink>
    </Box>
  );

  return (
    <NotificationProvider>
      {/* The app bar and sidebar form one frame; the page sits in it as a
          panel with a rounded corner, and scrolls inside it. */}
      <Box sx={{ display: 'flex', height: '100vh', overflow: 'hidden', bgcolor: 'background.paper' }}>
      <AppBar position="fixed" elevation={0} color="default">
        <StyledToolbar sx={{ pl: 2, pr: 2 }}>
          <Typography variant="h6" component="div" sx={{ fontWeight: 700 }}>
            Holt
          </Typography>
          <Box sx={{ ml: 'auto', display: 'flex', alignItems: 'center', gap: 1.5 }}>
            {showTools && (
              <TextField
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

      <Drawer
        variant="permanent"
        sx={{
          width: DRAWER_WIDTH,
          flexShrink: 0,
          [`& .MuiDrawer-paper`]: {
            width: DRAWER_WIDTH,
            boxSizing: 'border-box',
            mt: '64px',
            borderRight: 0,
          },
          // Navigation items are inset, rounded pills (Material You drawer).
          '& .MuiListItemButton-root': { mx: 1.5, my: 0.25, px: 1.5 },
        }}
      >
        <Box sx={{ display: 'flex', flexDirection: 'column', height: 'calc(100% - 64px)', overflow: 'auto' }}>
          {nav}
          {bottomNav}
        </Box>
      </Drawer>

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
          width: { sm: `calc(100% - ${DRAWER_WIDTH}px)` },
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
          render={(page) => (
            <Routes location={page}>
              <Route path="/" element={<Home search={query} />} />
              <Route path="/container/:name" element={<Container />} />
              <Route path="/restore" element={<Restore />} />
              <Route path="/assemble" element={<Assemble />} />
              <Route path="/cleanup" element={<Cleanup />} />
              <Route path="/create" element={<Create />} />
              <Route path="/console" element={<Console />} />
              <Route path="/registry" element={<Registry search={query} />} />
              <Route path="/settings" element={<Settings />} />
              <Route path="/verbose" element={<Verbose />} />
            </Routes>
          )}
        />
      </Box>
    </Box>
    </NotificationProvider>
  );
}