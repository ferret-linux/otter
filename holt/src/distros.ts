export const DISTRO_NAMES: Record<string, string> = {
  alma: 'AlmaLinux',
  'alma-nonfree': 'AlmaLinux (nonfree)',
  'alma-negativo17': 'AlmaLinux (negativo17)',
  arch: 'ArchLinux',
  guix: 'Guix',
  kali: 'Kali',
  'kali-edge': 'Kali Edge',
  'kali-nonfree': 'Kali (nonfree)',
  'kali-edge-nonfree': 'Kali Edge (nonfree)',
  rhel: 'RHEL',
  artix: 'Artix',
  rocky: 'Rocky Linux',
  'rocky-nonfree': 'Rocky Linux (nonfree)',
  'rocky-negativo17': 'Rocky Linux (negativo17)',
  wolfi: 'Wolfi',
  alpine: 'Alpine',
  'alpine-edge': 'Alpine Edge',
  centos: 'CentOS',
  'centos-nonfree': 'CentOS (nonfree)',
  'centos-negativo17': 'CentOS (negativo17)',
  debian: 'Debian',
  'debian-testing': 'Debian Testing',
  'debian-unstable': 'Debian Unstable',
  'debian-nonfree': 'Debian (nonfree)',
  'debian-testing-nonfree': 'Debian Testing (nonfree)',
  'debian-unstable-nonfree': 'Debian Unstable (nonfree)',
  devuan: 'Devuan',
  'devuan-testing': 'Devuan Testing',
  'devuan-unstable': 'Devuan Unstable',
  'devuan-nonfree': 'Devuan (nonfree)',
  'devuan-testing-nonfree': 'Devuan Testing (nonfree)',
  'devuan-unstable-nonfree': 'Devuan Unstable (nonfree)',
  fedora: 'Fedora',
  'fedora-rawhide': 'Fedora Rawhide',
  'fedora-nonfree': 'Fedora (nonfree)',
  'fedora-rawhide-nonfree': 'Fedora Rawhide (nonfree)',
  'fedora-negativo17': 'Fedora (negativo17)',
  gentoo: 'Gentoo',
  oracle: 'Oracle Linux',
  'oracle-nonfree': 'Oracle Linux (nonfree)',
  'oracle-negativo17': 'Oracle Linux (negativo17)',
  ubuntu: 'Ubuntu',
  'ubuntu-lts': 'Ubuntu LTS',
  'ubuntu-nonfree': 'Ubuntu (nonfree)',
  'ubuntu-lts-nonfree': 'Ubuntu LTS (nonfree)',
  chimera: 'Chimera',
  steamos: 'SteamOS',
  homebrew: 'Homebrew',
  blackarch: 'BlackArch',
  slackware: 'Slackware',
  'slackware-current': 'Slackware Current',
  'void-musl': 'Void (musl)',
  'void-glibc': 'Void (glibc)',
  'void-glibc-nonfree': 'Void (glibc, nonfree)',
  'void-musl-nonfree': 'Void (musl, nonfree)',
  amazonlinux: 'Amazon Linux',
  'opensuse-leap': 'openSUSE Leap',
  'opensuse-leap-nonfree': 'openSUSE Leap (nonfree)',
  'opensuse-tumbleweed': 'Tumbleweed',
  'opensuse-tumbleweed-nonfree': 'Tumbleweed (nonfree)',
};

export function prettyName(name: string): string {
  if (DISTRO_NAMES[name]) return DISTRO_NAMES[name];
  return name
    .split('-')
    .map((w) => w.charAt(0).toUpperCase() + w.slice(1))
    .join(' ');
}

export function imageBase(ref: string): string {
  return ref.split('/').pop() ?? ref;
}

const distroIcons = import.meta.glob<string>('../../otter/pkg/commands/assets/distros/*-box.svg', {
  eager: true,
  import: 'default',
  query: '?inline',
});

const distroIconNames = new Map(
  Object.entries(distroIcons).map(([path, icon]) => [imageBase(path).replace(/-box\.svg$/, ''), icon]),
);

const iconFamilies: Record<string, string> = {
  amzn: 'amazonlinux',
  cachyos: 'steamos',
  'opensuse-leap': 'leap',
  'opensuse-tumbleweed': 'tumbleweed',
  ol: 'oracle',
  rockylinux: 'rocky',
  almalinux: 'alma',
};

export function distroIcon(image: string): string | undefined {
  const source = image.split('@')[0] ?? '';
  const name = (imageBase(source).split(':')[0] ?? '').toLowerCase();
  const family = name.startsWith('opensuse-') ? name.split('-').slice(0, 2).join('-') : name.split('-')[0] ?? '';
  return distroIconNames.get(iconFamilies[family] ?? family);
}
