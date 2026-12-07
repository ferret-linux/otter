import type { ReactNode } from 'react';
import { NavLink } from 'react-router-dom';
import { styled } from '@mui/material/styles';
import Box from '@mui/material/Box';
import Divider from '@mui/material/Divider';
import Drawer from '@mui/material/Drawer';
import List from '@mui/material/List';
import ListItem from '@mui/material/ListItem';
import ListItemButton from '@mui/material/ListItemButton';
import ListItemIcon from '@mui/material/ListItemIcon';
import ListItemText from '@mui/material/ListItemText';
import Tooltip from '@mui/material/Tooltip';
import AddCircleOutlinedIcon from '@mui/icons-material/AddCircleOutlined';
import CleaningServicesOutlinedIcon from '@mui/icons-material/CleaningServicesOutlined';
import DescriptionOutlinedIcon from '@mui/icons-material/DescriptionOutlined';
import HomeIcon from '@mui/icons-material/Home';
import LayersIcon from '@mui/icons-material/Layers';
import ReceiptLongOutlinedIcon from '@mui/icons-material/ReceiptLongOutlined';
import SettingsIcon from '@mui/icons-material/Settings';
import TerminalOutlinedIcon from '@mui/icons-material/TerminalOutlined';
import UnarchiveOutlinedIcon from '@mui/icons-material/UnarchiveOutlined';
import { NotificationToggle } from '../notifications';
import { selectedTint } from '../theme';

export const SIDEBAR_WIDTH = 240;
/** Collapsed to icons only; each icon stays where it sits in the full sidebar. */
export const SIDEBAR_RAIL = 72;

interface Item {
  to: string;
  label: string;
  icon: ReactNode;
  end?: boolean;
}

const TOP: Item[] = [
  { to: '/', label: 'Home', icon: <HomeIcon />, end: true },
  { to: '/create', label: 'Create', icon: <AddCircleOutlinedIcon /> },
  { to: '/console', label: 'Console', icon: <TerminalOutlinedIcon /> },
  { to: '/registry', label: 'Registry', icon: <LayersIcon /> },
  { to: '/assemble', label: 'Assemble', icon: <DescriptionOutlinedIcon /> },
  { to: '/restore', label: 'Restore', icon: <UnarchiveOutlinedIcon /> },
];

const BOTTOM: Item[] = [
  { to: '/cleanup', label: 'Cleanup', icon: <CleaningServicesOutlinedIcon /> },
  { to: '/verbose', label: 'Verbose', icon: <ReceiptLongOutlinedIcon /> },
  { to: '/settings', label: 'Settings', icon: <SettingsIcon /> },
];

const StyledNavLink = styled(NavLink)(({ theme }) => ({
  textDecoration: 'none',
  color: theme.palette.text.primary,
  '&.active .MuiListItemButton-root': {
    backgroundColor: selectedTint,
    color: theme.palette.primary.main,
  },
  '&.active .MuiListItemIcon-root': { color: theme.palette.primary.main },
}));

interface SidebarEntryProps {
  label: string;
  icon: ReactNode;
  collapsed: boolean;
}

/**
 * One row's contents: the icon, and the label unless collapsed, when the
 * label shows as a tooltip instead.
 */
function SidebarEntry({ label, icon, collapsed }: SidebarEntryProps) {
  return (
    <>
      <ListItemIcon sx={{ minWidth: collapsed ? 0 : 56 }}>{icon}</ListItemIcon>
      {!collapsed && <ListItemText primary={label} sx={{ whiteSpace: 'nowrap' }} />}
    </>
  );
}

function NavItem({ item, collapsed }: { item: Item; collapsed: boolean }) {
  return (
    <StyledNavLink to={item.to} end={item.end}>
      <ListItem disablePadding>
        <Tooltip title={collapsed ? item.label : ''} placement="right">
          <ListItemButton aria-label={collapsed ? item.label : undefined}>
            <SidebarEntry label={item.label} icon={item.icon} collapsed={collapsed} />
          </ListItemButton>
        </Tooltip>
      </ListItem>
    </StyledNavLink>
  );
}

export default function Sidebar({ collapsed }: { collapsed: boolean }) {
  const width = collapsed ? SIDEBAR_RAIL : SIDEBAR_WIDTH;
  return (
    <Drawer
      variant="permanent"
      sx={(theme) => {
        const transition = theme.transitions.create('width', { duration: theme.transitions.duration.shorter });
        return {
          width,
          flexShrink: 0,
          transition,
          '& .MuiDrawer-paper': { width, boxSizing: 'border-box', mt: '64px', borderRight: 0, overflowX: 'hidden', transition },
          // Navigation items are inset, rounded pills (Material You drawer).
          // A fixed height, so rows keep their place without their labels.
          '& .MuiListItemButton-root': { mx: 1.5, my: 0.25, px: 1.5, minHeight: 48 },
        };
      }}
    >
      <Box sx={{ display: 'flex', flexDirection: 'column', height: 'calc(100% - 64px)', overflowY: 'auto', overflowX: 'hidden' }}>
        <List>
          {TOP.map((item) => (
            <NavItem key={item.to} item={item} collapsed={collapsed} />
          ))}
        </List>
        <Box sx={{ mt: 'auto', pb: 1 }}>
          <NotificationToggle collapsed={collapsed} />
          <Divider sx={{ mx: 2, mb: 1 }} />
          {BOTTOM.map((item) => (
            <NavItem key={item.to} item={item} collapsed={collapsed} />
          ))}
        </Box>
      </Box>
    </Drawer>
  );
}
