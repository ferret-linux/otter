import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from 'react';
import { keyframes } from '@emotion/react';
import { usePreferences } from './preferences';
import Box from '@mui/material/Box';
import Stack from '@mui/material/Stack';
import Paper from '@mui/material/Paper';
import Typography from '@mui/material/Typography';
import IconButton from '@mui/material/IconButton';
import Tooltip from '@mui/material/Tooltip';
import Badge from '@mui/material/Badge';
import ListItem from '@mui/material/ListItem';
import ListItemButton from '@mui/material/ListItemButton';
import ListItemIcon from '@mui/material/ListItemIcon';
import ListItemText from '@mui/material/ListItemText';
import NotificationsNoneOutlinedIcon from '@mui/icons-material/NotificationsNoneOutlined';
import CloseOutlinedIcon from '@mui/icons-material/CloseOutlined';
import DeleteSweepOutlinedIcon from '@mui/icons-material/DeleteSweepOutlined';
import InfoOutlinedIcon from '@mui/icons-material/InfoOutlined';
import CheckCircleOutlinedIcon from '@mui/icons-material/CheckCircleOutlined';
import WarningAmberOutlinedIcon from '@mui/icons-material/WarningAmberOutlined';
import ErrorOutlineOutlinedIcon from '@mui/icons-material/ErrorOutlineOutlined';

export type NotifKind = 'info' | 'success' | 'warning' | 'error';

export interface OtterNotif {
  id: number;
  kind: NotifKind;
  title: string;
  message?: string;
  ts: number;
  read: boolean;
}

const TOAST_MS = 4000;
const FADE_MS = 200;

const riseIn = keyframes`
  from { opacity: 0; transform: translateY(12px); }
  to { opacity: 1; transform: translateY(0); }
`;

function kindIcon(kind: NotifKind): ReactNode {
  const sx = { fontSize: 20 };
  switch (kind) {
    case 'info':
      return <InfoOutlinedIcon sx={{ ...sx, color: 'primary.main' }} />;
    case 'success':
      return <CheckCircleOutlinedIcon sx={{ ...sx, color: 'success.main' }} />;
    case 'warning':
      return <WarningAmberOutlinedIcon sx={{ ...sx, color: 'warning.main' }} />;
    case 'error':
      return <ErrorOutlineOutlinedIcon sx={{ ...sx, color: 'error.main' }} />;
  }
}

function formatTime(ts: number): string {
  return new Date(ts).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' });
}

interface NotifContextValue {
  notify: (kind: NotifKind, title: string, message?: string) => void;
  markRead: (id: number) => void;
  remove: (id: number) => void;
  clearAll: () => void;
  notifs: OtterNotif[];
  unread: number;
  panelOpen: boolean;
  setPanelOpen: (open: boolean) => void;
}

const NotificationContext = createContext<NotifContextValue | null>(null);

export function useNotifications(): NotifContextValue {
  const ctx = useContext(NotificationContext);
  if (!ctx) throw new Error('useNotifications must be used within NotificationProvider');
  return ctx;
}

let notifId = 1;

export function NotificationProvider({ children }: { children: ReactNode }) {
  const [notifs, setNotifs] = useState<OtterNotif[]>([]);
  // Toasts off: notifications only collect in the panel. Read through a ref
  // so notify keeps one identity: pages kept alive re-run effects that
  // depend on it.
  const { toasts } = usePreferences().prefs;
  const showToasts = useRef(toasts);
  useEffect(() => {
    showToasts.current = toasts;
  }, [toasts]);
  // One toast at a time: a new notification replaces the one showing, and
  // the panel keeps every earlier one.
  const [toast, setToast] = useState<OtterNotif | null>(null);
  const [panelOpen, setPanelOpen] = useState(false);

  const notify = useCallback((kind: NotifKind, title: string, message?: string) => {
    const n: OtterNotif = { id: notifId++, kind, title, message, ts: Date.now(), read: false };
    setNotifs((prev) => [n, ...prev]);
    if (showToasts.current) setToast(n);
  }, []);

  const markRead = useCallback((id: number) => {
    setNotifs((prev) => prev.map((n) => (n.id === id ? { ...n, read: true } : n)));
  }, []);

  const dismissToast = useCallback((id: number) => {
    setToast((current) => (current?.id === id ? null : current));
  }, []);

  const remove = useCallback((id: number) => {
    setNotifs((prev) => prev.filter((n) => n.id !== id));
    dismissToast(id);
  }, [dismissToast]);

  const clearAll = useCallback(() => {
    setNotifs([]);
    setToast(null);
  }, []);

  const unread = useMemo(() => notifs.filter((n) => !n.read).length, [notifs]);

  const value = useMemo(
    () => ({ notify, markRead, remove, clearAll, notifs, unread, panelOpen, setPanelOpen }),
    [notify, markRead, remove, clearAll, notifs, unread, panelOpen],
  );

  return (
    <NotificationContext.Provider value={value}>
      {children}

      {toast && (
        <Toast
          key={toast.id}
          notif={toast}
          onDone={dismissToast}
          onRead={() => {
            markRead(toast.id);
            dismissToast(toast.id);
          }}
        />
      )}

      {panelOpen && <NotificationPanel />}
    </NotificationContext.Provider>
  );
}

/** The toast in the bottom right: a flat snackbar that clears itself. */
function Toast({
  notif,
  onDone,
  onRead,
}: {
  notif: OtterNotif;
  onDone: (id: number) => void;
  onRead: () => void;
}) {
  const [closing, setClosing] = useState(false);

  useEffect(() => {
    const t = window.setTimeout(() => setClosing(true), TOAST_MS);
    return () => window.clearTimeout(t);
  }, []);

  useEffect(() => {
    if (!closing) return;
    const t = window.setTimeout(() => onDone(notif.id), FADE_MS);
    return () => window.clearTimeout(t);
  }, [closing, notif.id, onDone]);

  return (
    <Paper
      role="status"
      onClick={onRead}
      sx={{
        position: 'fixed',
        right: 16,
        bottom: 16,
        zIndex: 2000,
        width: 360,
        maxWidth: 'calc(100vw - 32px)',
        cursor: 'pointer',
        display: 'flex',
        alignItems: 'flex-start',
        gap: 1.5,
        py: 1.5,
        pl: 2,
        pr: 1,
        bgcolor: 'surface.highest',
        boxShadow: (theme) => theme.palette.surface.shadow,
        animation: `${riseIn} ${FADE_MS}ms ease-out`,
        opacity: closing ? 0 : 1,
        transform: closing ? 'translateY(12px)' : 'none',
        transition: `opacity ${FADE_MS}ms ease-in, transform ${FADE_MS}ms ease-in`,
      }}
    >
      <Box sx={{ display: 'flex', pt: 0.25 }}>{kindIcon(notif.kind)}</Box>
      <Box sx={{ flex: 1, minWidth: 0, py: 0.25 }}>
        <Typography variant="body2" sx={{ fontWeight: 500 }}>
          {notif.title}
        </Typography>
        {notif.message && (
          <Typography
            variant="body2"
            color="text.secondary"
            sx={{ mt: 0.25, overflowWrap: 'anywhere', display: '-webkit-box', WebkitLineClamp: 4, WebkitBoxOrient: 'vertical', overflow: 'hidden' }}
          >
            {notif.message}
          </Typography>
        )}
      </Box>
      <IconButton
        size="small"
        aria-label="Dismiss notification"
        onClick={(e) => {
          e.stopPropagation();
          setClosing(true);
        }}
      >
        <CloseOutlinedIcon fontSize="small" />
      </IconButton>
    </Paper>
  );
}

/** The sidebar's Notifications row; collapsed, only its icon shows. */
export function NotificationToggle({ collapsed = false }: { collapsed?: boolean }) {
  const { unread, panelOpen, setPanelOpen } = useNotifications();
  return (
    <ListItem disablePadding>
      <Tooltip title={collapsed ? 'Notifications' : ''} placement="right">
        <ListItemButton
          aria-label="Notifications"
          onClick={() => setPanelOpen(!panelOpen)}
          selected={panelOpen}
          sx={{
            '&.Mui-selected, &.Mui-selected:hover': (theme) => ({
              backgroundColor: theme.palette.surface.selected,
              color: theme.palette.primary.main,
            }),
            '&.Mui-selected .MuiListItemIcon-root': { color: 'primary.main' },
          }}
        >
          <ListItemIcon sx={{ minWidth: collapsed ? 0 : 56 }}>
            <Badge badgeContent={unread} color="primary" max={99}>
              <NotificationsNoneOutlinedIcon />
            </Badge>
          </ListItemIcon>
          {!collapsed && <ListItemText primary="Notifications" sx={{ whiteSpace: 'nowrap' }} />}
        </ListItemButton>
      </Tooltip>
    </ListItem>
  );
}

function NotificationPanel() {
  const { notifs, markRead, remove, clearAll, setPanelOpen } = useNotifications();
  return (
    <Paper
      sx={{
        position: 'fixed',
        // Beside the sidebar, whatever its width (App sets the variable).
        left: 'calc(var(--holt-sidebar-width, 240px) + 8px)',
        bottom: 16,
        zIndex: 2000,
        width: 360,
        maxWidth: 'calc(100vw - var(--holt-sidebar-width, 240px) - 24px)',
        height: 'min(480px, calc(100vh - 120px))',
        display: 'flex',
        flexDirection: 'column',
        overflow: 'hidden',
        bgcolor: 'surface.highest',
        boxShadow: (theme) => theme.palette.surface.shadow,
        transformOrigin: 'bottom left',
        animation: `${riseIn} ${FADE_MS}ms ease-out`,
      }}
    >
      <Stack direction="row" sx={{ alignItems: 'center', pl: 2, pr: 1, py: 1, gap: 1 }}>
        <Typography variant="subtitle1" sx={{ fontWeight: 500 }}>
          Notifications
        </Typography>
        {notifs.length > 0 && (
          <Typography variant="caption" color="text.secondary">
            {notifs.filter((n) => !n.read).length} unread
          </Typography>
        )}
        <Box sx={{ flex: 1 }} />
        <Tooltip title="Clear all">
          <span>
            <IconButton
              size="small"
              aria-label="Clear all notifications"
              onClick={clearAll}
              disabled={notifs.length === 0}
            >
              <DeleteSweepOutlinedIcon fontSize="small" />
            </IconButton>
          </span>
        </Tooltip>
        <IconButton aria-label="Close notifications" size="small" onClick={() => setPanelOpen(false)}>
          <CloseOutlinedIcon fontSize="small" />
        </IconButton>
      </Stack>
      <Box sx={{ flex: 1, overflow: 'auto', minHeight: 60, px: 1, pb: 1 }}>
        {notifs.length === 0 ? (
          <Typography variant="body2" color="text.secondary" sx={{ textAlign: 'center', py: 4, px: 2 }}>
            No notifications yet.
          </Typography>
        ) : (
          notifs.map((n) => (
            <Stack
              key={n.id}
              direction="row"
              spacing={1.5}
              sx={{
                pl: 1.5,
                pr: 0.5,
                py: 1,
                mb: 0.5,
                borderRadius: 1,
                alignItems: 'flex-start',
                cursor: 'pointer',
                transition: 'background-color 150ms',
                '&:hover': { bgcolor: 'action.hover' },
              }}
              onClick={() => markRead(n.id)}
            >
              {kindIcon(n.kind)}
              <Box sx={{ flex: 1, minWidth: 0 }}>
                <Stack direction="row" spacing={1} sx={{ alignItems: 'center' }}>
                  <Typography variant="body2" sx={{ fontWeight: n.read ? 400 : 500 }}>
                    {n.title}
                  </Typography>
                  {!n.read && (
                    <Box sx={{ width: 8, height: 8, borderRadius: '50%', bgcolor: 'primary.main', flexShrink: 0 }} />
                  )}
                  <Typography variant="caption" color="text.secondary" sx={{ ml: 'auto', flexShrink: 0 }}>
                    {formatTime(n.ts)}
                  </Typography>
                </Stack>
                {n.message && (
                  <Typography variant="body2" color="text.secondary" sx={{ overflowWrap: 'anywhere' }}>
                    {n.message}
                  </Typography>
                )}
              </Box>
              <IconButton
                size="small"
                aria-label={`Remove notification: ${n.title}`}
                onClick={(e) => {
                  e.stopPropagation();
                  remove(n.id);
                }}
              >
                <CloseOutlinedIcon fontSize="small" />
              </IconButton>
            </Stack>
          ))
        )}
      </Box>
    </Paper>
  );
}