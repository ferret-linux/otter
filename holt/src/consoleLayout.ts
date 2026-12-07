import type { ConsoleGroup, ConsoleLayout } from './types';

export const emptyLayout = (): ConsoleLayout => ({ groups: [], ungrouped: [], sort: 'manual' });

/**
 * Fits a saved layout to the containers that exist now: names that are gone
 * drop out, a name listed twice keeps its first place (groups before
 * Ungrouped), and containers the layout has never seen join Ungrouped at
 * the end, in the order given.
 */
export function reconcileLayout(layout: ConsoleLayout, names: string[]): ConsoleLayout {
  const exists = new Set(names);
  const placed = new Set<string>();
  const keep = (list: string[]) =>
    list.filter((name) => {
      if (!exists.has(name) || placed.has(name)) return false;
      placed.add(name);
      return true;
    });
  const groups = layout.groups.map((group) => ({ ...group, members: keep(group.members) }));
  const ungrouped = keep(layout.ungrouped);
  for (const name of names) {
    if (!placed.has(name)) {
      placed.add(name);
      ungrouped.push(name);
    }
  }
  return { groups, ungrouped, sort: layout.sort };
}

/** Where a container goes: a group (null for Ungrouped) and a position in it. */
export interface Drop {
  groupId: string | null;
  index: number;
}

/** Moves a container to a group and position (the index counts the list without it). */
export function moveContainer(layout: ConsoleLayout, name: string, to: Drop): ConsoleLayout {
  const without = (list: string[]) => list.filter((item) => item !== name);
  const insert = (list: string[]) => {
    const next = without(list);
    next.splice(Math.max(0, Math.min(to.index, next.length)), 0, name);
    return next;
  };
  return {
    ...layout,
    groups: layout.groups.map((group) => ({
      ...group,
      members: group.id === to.groupId ? insert(group.members) : without(group.members),
    })),
    ungrouped: to.groupId === null ? insert(layout.ungrouped) : without(layout.ungrouped),
  };
}

export function addGroup(layout: ConsoleLayout, name: string): ConsoleLayout {
  const group: ConsoleGroup = { id: `g${Date.now().toString(36)}${Math.random().toString(36).slice(2, 6)}`, name, collapsed: false, members: [] };
  return { ...layout, groups: [...layout.groups, group] };
}

export function renameGroup(layout: ConsoleLayout, id: string, name: string): ConsoleLayout {
  return { ...layout, groups: layout.groups.map((group) => (group.id === id ? { ...group, name } : group)) };
}

/** Deletes a group; its containers move to the end of Ungrouped. */
export function deleteGroup(layout: ConsoleLayout, id: string): ConsoleLayout {
  const removed = layout.groups.find((group) => group.id === id);
  return {
    ...layout,
    groups: layout.groups.filter((group) => group.id !== id),
    ungrouped: [...layout.ungrouped, ...(removed?.members ?? [])],
  };
}

export function toggleGroup(layout: ConsoleLayout, id: string): ConsoleLayout {
  return {
    ...layout,
    groups: layout.groups.map((group) => (group.id === id ? { ...group, collapsed: !group.collapsed } : group)),
  };
}
