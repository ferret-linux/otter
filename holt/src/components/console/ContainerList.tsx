import { useState } from 'react';
import type { DragEvent } from 'react';
import Box from '@mui/material/Box';
import Button from '@mui/material/Button';
import Dialog from '@mui/material/Dialog';
import DialogActions from '@mui/material/DialogActions';
import DialogContent from '@mui/material/DialogContent';
import DialogTitle from '@mui/material/DialogTitle';
import IconButton from '@mui/material/IconButton';
import ListItemButton from '@mui/material/ListItemButton';
import Menu from '@mui/material/Menu';
import MenuItem from '@mui/material/MenuItem';
import Stack from '@mui/material/Stack';
import TextField from '@mui/material/TextField';
import ToggleButton from '@mui/material/ToggleButton';
import ToggleButtonGroup from '@mui/material/ToggleButtonGroup';
import Tooltip from '@mui/material/Tooltip';
import Typography from '@mui/material/Typography';
import ChevronRightIcon from '@mui/icons-material/ChevronRight';
import CreateNewFolderOutlinedIcon from '@mui/icons-material/CreateNewFolderOutlined';
import ExpandMoreIcon from '@mui/icons-material/ExpandMore';
import MoreVertIcon from '@mui/icons-material/MoreVert';
import TerminalOutlinedIcon from '@mui/icons-material/TerminalOutlined';
import type { ConsoleLayout, ContainerState, DataContainer } from '../../types';
import { stateColor, stateLabel } from '../../containerState';
import { addGroup, deleteGroup, moveContainer, renameGroup, toggleGroup } from '../../consoleLayout';
import type { Drop } from '../../consoleLayout';

interface ContainerListProps {
  /** stale: last-known, while its engine failed or the stream is away. */
  containers: (DataContainer & { stale?: boolean })[];
  /** Already reconciled with `containers`. */
  layout: ConsoleLayout;
  onChange: (layout: ConsoleLayout) => void;
  selected: string | null;
  onSelect: (name: string) => void;
  /** Open sessions per container. */
  liveSessions: Map<string, number>;
}

const DRAG_TYPE = 'application/x-holt-container';

// Sort by state: usable containers first, then the ones that need attention.
const STATE_ORDER: ContainerState[] = [
  'running', 'starting', 'restarting', 'stopping', 'paused', 'created', 'stopped', 'removing', 'broken',
];

type NameDialog = { mode: 'new' } | { mode: 'rename'; id: string; name: string } | null;

export default function ContainerList({ containers, layout, onChange, selected, onSelect, liveSessions }: ContainerListProps) {
  const [dragging, setDragging] = useState<string | null>(null);
  const [target, setTarget] = useState<Drop | null>(null);
  const [menu, setMenu] = useState<{ anchor: HTMLElement; id: string } | null>(null);
  const [dialog, setDialog] = useState<NameDialog>(null);
  const [draftName, setDraftName] = useState('');

  const byName = new Map(containers.map((c) => [c.name, c]));
  const manual = layout.sort === 'manual';

  const ordered = (names: string[]): string[] => {
    if (manual) return names;
    const sorted = [...names].sort((a, b) => a.localeCompare(b));
    if (layout.sort === 'state') {
      const rank = (name: string) => STATE_ORDER.indexOf(byName.get(name)?.state ?? 'stopped');
      sorted.sort((a, b) => rank(a) - rank(b));
    }
    return sorted;
  };

  const hasDrag = (event: DragEvent) => event.dataTransfer.types.includes(DRAG_TYPE);

  // Over an item: drop before or after it, by which half the pointer is in.
  // In a sorted view only the group matters, so the drop goes to the end.
  const overItem = (event: DragEvent<HTMLElement>, groupId: string | null, index: number, length: number) => {
    if (!hasDrag(event)) return;
    event.preventDefault();
    event.stopPropagation();
    const rect = event.currentTarget.getBoundingClientRect();
    const after = event.clientY > rect.top + rect.height / 2;
    setTarget({ groupId, index: manual ? index + (after ? 1 : 0) : length });
  };

  const overSection = (event: DragEvent<HTMLElement>, groupId: string | null, length: number) => {
    if (!hasDrag(event)) return;
    event.preventDefault();
    if (target?.groupId !== groupId) setTarget({ groupId, index: length });
  };

  const drop = (event: DragEvent) => {
    if (!hasDrag(event) || !target) return;
    event.preventDefault();
    const name = event.dataTransfer.getData(DRAG_TYPE);
    const list = target.groupId === null ? layout.ungrouped : layout.groups.find((g) => g.id === target.groupId)?.members ?? [];
    const from = list.indexOf(name);
    // moveContainer counts positions without the moved container.
    const index = from !== -1 && from < target.index ? target.index - 1 : target.index;
    onChange(moveContainer(layout, name, { groupId: target.groupId, index }));
    setTarget(null);
    setDragging(null);
  };

  const indicator = <Box sx={{ height: 2, mx: 1, bgcolor: 'primary.main', borderRadius: 1 }} />;

  const renderItems = (names: string[], groupId: string | null) => {
    const shown = ordered(names);
    const showAt = (index: number) => dragging !== null && target?.groupId === groupId && target.index === index;
    return (
      <Box
        onDragOver={(event) => overSection(event, groupId, names.length)}
        onDrop={drop}
        sx={{ minHeight: 8, pb: 0.5 }}
      >
        {shown.map((name, index) => {
          const c = byName.get(name);
          if (!c) return null;
          const color = stateColor(c.state);
          const live = liveSessions.get(name) ?? 0;
          return (
            <Box key={name}>
              {showAt(index) && indicator}
              <ListItemButton
                draggable
                selected={name === selected}
                onClick={() => onSelect(name)}
                onDragStart={(event) => {
                  event.dataTransfer.setData(DRAG_TYPE, name);
                  event.dataTransfer.effectAllowed = 'move';
                  setDragging(name);
                }}
                onDragEnd={() => {
                  setDragging(null);
                  setTarget(null);
                }}
                onDragOver={(event) => overItem(event, groupId, index, names.length)}
                onDrop={drop}
                sx={{ mx: 0.5, py: 0.75, gap: 1.25, opacity: dragging === name ? 0.4 : c.stale ? 0.6 : 1 }}
              >
                <Box
                  sx={{ width: 9, height: 9, borderRadius: '50%', flexShrink: 0, bgcolor: color === 'default' ? 'grey.500' : `${color}.main` }}
                />
                <Box sx={{ minWidth: 0, flexGrow: 1 }}>
                  <Typography noWrap sx={{ fontWeight: 500, lineHeight: 1.3 }}>
                    {name}
                  </Typography>
                  <Typography noWrap variant="caption" color={color === 'default' ? 'text.secondary' : `${color}.main`}>
                    {stateLabel(c.state)}
                  </Typography>
                </Box>
                {live > 0 && (
                  <Tooltip title={`${live} open session${live === 1 ? '' : 's'}`}>
                    <Stack sx={{ flexDirection: 'row', alignItems: 'center', gap: 0.25, color: 'text.secondary' }}>
                      <TerminalOutlinedIcon sx={{ fontSize: 16 }} />
                      <Typography variant="caption">{live}</Typography>
                    </Stack>
                  </Tooltip>
                )}
              </ListItemButton>
            </Box>
          );
        })}
        {showAt(names.length) && indicator}
      </Box>
    );
  };

  const submitName = () => {
    const name = draftName.trim();
    if (!name || !dialog) return;
    onChange(dialog.mode === 'new' ? addGroup(layout, name) : renameGroup(layout, dialog.id, name));
    setDialog(null);
  };

  const sectionTitle = (text: string, count: number) => (
    <Typography variant="subtitle2" color="primary" noWrap sx={{ flexGrow: 1, lineHeight: 2.25, fontWeight: 500 }}>
      {text} · {count}
    </Typography>
  );

  return (
    <Box sx={{ display: 'flex', flexDirection: 'column', height: '100%' }}>
      <Stack sx={{ flexDirection: 'row', alignItems: 'center', gap: 1, p: 1.5, pb: 1 }}>
        <ToggleButtonGroup
          size="small"
          exclusive
          value={layout.sort}
          onChange={(_event, sort: ConsoleLayout['sort'] | null) => sort && onChange({ ...layout, sort })}
          sx={{ flexGrow: 1, '& .MuiToggleButton-root': { flexGrow: 1, py: 0.25, textTransform: 'none' } }}
        >
          <ToggleButton value="manual">Manual</ToggleButton>
          <ToggleButton value="name">Name</ToggleButton>
          <ToggleButton value="state">State</ToggleButton>
        </ToggleButtonGroup>
        <Tooltip title="New group">
          <IconButton
            aria-label="New group"
            onClick={() => {
              setDraftName('');
              setDialog({ mode: 'new' });
            }}
          >
            <CreateNewFolderOutlinedIcon />
          </IconButton>
        </Tooltip>
      </Stack>

      <Box sx={{ flexGrow: 1, overflow: 'auto', pb: 1 }}>
        {containers.length === 0 && (
          <Typography color="text.secondary" sx={{ px: 2, py: 3, textAlign: 'center' }}>
            No containers yet.
          </Typography>
        )}
        {layout.groups.map((group) => (
          <Box key={group.id}>
            <Stack
              sx={{ flexDirection: 'row', alignItems: 'center', pl: 0.5, pr: 0.5 }}
              onDragOver={(event) => {
                if (!hasDrag(event)) return;
                event.preventDefault();
                setTarget({ groupId: group.id, index: group.members.length });
              }}
              onDrop={drop}
            >
              <IconButton size="small" aria-label={group.collapsed ? 'Expand group' : 'Collapse group'} onClick={() => onChange(toggleGroup(layout, group.id))}>
                {group.collapsed ? <ChevronRightIcon fontSize="small" /> : <ExpandMoreIcon fontSize="small" />}
              </IconButton>
              {sectionTitle(group.name, group.members.length)}
              <IconButton size="small" aria-label={`Group ${group.name} options`} onClick={(event) => setMenu({ anchor: event.currentTarget, id: group.id })}>
                <MoreVertIcon fontSize="small" />
              </IconButton>
            </Stack>
            {!group.collapsed && renderItems(group.members, group.id)}
          </Box>
        ))}
        {layout.groups.length > 0 && (
          <Stack sx={{ flexDirection: 'row', alignItems: 'center', pl: 2, pr: 1 }}>{sectionTitle('Ungrouped', layout.ungrouped.length)}</Stack>
        )}
        {renderItems(layout.ungrouped, null)}
      </Box>

      <Menu anchorEl={menu?.anchor} open={menu !== null} onClose={() => setMenu(null)}>
        <MenuItem
          onClick={() => {
            const group = layout.groups.find((g) => g.id === menu?.id);
            if (group) {
              setDraftName(group.name);
              setDialog({ mode: 'rename', id: group.id, name: group.name });
            }
            setMenu(null);
          }}
        >
          Rename
        </MenuItem>
        <MenuItem
          onClick={() => {
            if (menu) onChange(deleteGroup(layout, menu.id));
            setMenu(null);
          }}
        >
          Delete group
        </MenuItem>
      </Menu>

      <Dialog open={dialog !== null} onClose={() => setDialog(null)} fullWidth maxWidth="xs">
        <DialogTitle>{dialog?.mode === 'rename' ? 'Rename group' : 'New group'}</DialogTitle>
        <DialogContent>
          <TextField
            autoFocus
            fullWidth
            margin="dense"
            label="Group name"
            value={draftName}
            onChange={(event) => setDraftName(event.target.value)}
            onKeyDown={(event) => {
              if (event.key === 'Enter') submitName();
            }}
          />
          {dialog?.mode === 'new' && (
            <Typography variant="body2" color="text.secondary" sx={{ mt: 1 }}>
              Drag containers into it. Deleting a group keeps its containers.
            </Typography>
          )}
        </DialogContent>
        <DialogActions>
          <Button color="inherit" onClick={() => setDialog(null)}>Cancel</Button>
          <Button variant="contained" onClick={submitName} disabled={!draftName.trim()}>
            {dialog?.mode === 'rename' ? 'Rename' : 'Create'}
          </Button>
        </DialogActions>
      </Dialog>
    </Box>
  );
}
