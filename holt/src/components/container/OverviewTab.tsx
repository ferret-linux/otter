import Box from '@mui/material/Box';
import Card from '@mui/material/Card';
import CardContent from '@mui/material/CardContent';
import Typography from '@mui/material/Typography';
import type { InspectInfo } from '../../types';
import { stateLabel } from '../../containerState';

interface OverviewTabProps {
  info: InspectInfo;
}

const yesNo = (value: boolean): string => (value ? 'yes' : 'no');
const shared = (unshared: boolean): string => (unshared ? 'private' : 'shared with host');

export default function OverviewTab({ info }: OverviewTabProps) {
  const groups: { title: string; rows: [string, string][] }[] = [
    {
      title: 'General',
      rows: [
        ['Image', info.image],
        ['State', stateLabel(info.state)],
        ['Created', info.created.replace('T', ' ').replace(/\..*$/, '').replace(/Z$/, '')],
        ['Platform', info.platform],
        ['Hostname', info.hostname],
        ['Shell', info.shell || 'default'],
        ['Manager', info.manager],
        ['ID', info.id.slice(0, 12)],
      ],
    },
    {
      title: 'Home',
      rows: [
        ['Home directory', info.home],
        ['Custom home', yesNo(info.custom_home)],
        ['Desktop entry', info.entry ? 'pinned' : 'not pinned'],
        ['Locked', yesNo(info.locked)],
      ],
    },
    {
      title: 'Resources & features',
      rows: [
        ['Memory', info.memory || 'unlimited'],
        ['CPU threads', info.cpu_threads > 0 ? String(info.cpu_threads) : 'unlimited'],
        ['Init system', info.init ? 'enabled' : 'disabled'],
        ['GPU', info.gpu || 'none'],
      ],
    },
    {
      title: 'Isolation',
      rows: [
        ['IPC', shared(info.unshare_ipc)],
        ['Network', shared(info.unshare_netns)],
        ['Processes', shared(info.unshare_process)],
        ['Devices', shared(info.unshare_devsys)],
        ['Groups', shared(info.unshare_groups)],
        ['/tmp', shared(info.unshare_tmpfs)],
        ['Host root bridge', info.unshare_host_fs ? 'disabled' : 'enabled'],
        ['Userns size limit', info.userns_nolimit ? 'lifted' : 'default'],
      ],
    },
  ];

  return (
    <Box sx={{ display: 'grid', gap: 2, gridTemplateColumns: { xs: '1fr', md: '1fr 1fr' } }}>
      {groups.map((group) => (
        <Card key={group.title} variant="outlined">
          <CardContent>
            <Typography variant="subtitle1" sx={{ fontWeight: 600, mb: 1 }}>
              {group.title}
            </Typography>
            {group.rows.map(([label, value]) => (
              <Box key={label} sx={{ display: 'flex', gap: 2, py: 0.5 }}>
                <Typography color="text.secondary" variant="body2" sx={{ width: 150, flexShrink: 0 }}>
                  {label}
                </Typography>
                <Typography variant="body2" sx={{ wordBreak: 'break-all' }}>
                  {value}
                </Typography>
              </Box>
            ))}
          </CardContent>
        </Card>
      ))}
    </Box>
  );
}
