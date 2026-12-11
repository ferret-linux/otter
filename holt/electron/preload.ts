import { contextBridge, ipcRenderer } from 'electron';
import type { Preferences, WindowColors } from './preferences';
import type { SystemFont } from './fonts';

const subscribe = <T extends unknown[]>(channel: string, callback: (...args: T) => void) => {
  const listener = (_event: unknown, ...args: unknown[]) => callback(...(args as T));
  ipcRenderer.on(channel, listener);
  return () => {
    ipcRenderer.removeListener(channel, listener);
  };
};

const api = {
  copyText: (text: string) => ipcRenderer.invoke('holt:copy-text', text),
  fetchManifest: (url: string) => ipcRenderer.invoke('holt:fetch-manifest', url),
  exec: (args: string[], input?: string) => ipcRenderer.invoke('otter:exec', args, input),
  stream: (args: string[]) => ipcRenderer.invoke('otter:stream', args),
  stopStream: (id: number) => ipcRenderer.invoke('otter:stream-stop', id),
  onStreamLine: (callback: (id: number, line: string) => void) =>
    subscribe<[number, string]>('otter:stream-line', callback),
  onStreamEnd: (callback: (id: number, code: number | null) => void) =>
    subscribe<[number, number | null]>('otter:stream-end', callback),
  live: {
    get: () => ipcRenderer.invoke('live:get'),
    onState: (callback: (state: unknown) => void) => subscribe<[unknown]>('live:state', callback),
  },
  term: {
    spawn: (name: string, cols: number, rows: number, manager?: string) => ipcRenderer.invoke('term:spawn', name, cols, rows, manager),
    attach: (id: number) => ipcRenderer.invoke('term:attach', id),
    write: (id: number, data: string) => ipcRenderer.invoke('term:write', id, data),
    resize: (id: number, cols: number, rows: number) => ipcRenderer.invoke('term:resize', id, cols, rows),
    kill: (id: number) => ipcRenderer.invoke('term:kill', id),
    killFor: (name: string, manager?: string) => ipcRenderer.invoke('term:kill-for', name, manager),
    list: (manager?: string) => ipcRenderer.invoke('term:list', manager),
    onData: (callback: (id: number, data: string) => void) => subscribe<[number, string]>('term:data', callback),
    onExit: (callback: (id: number, code: number) => void) => subscribe<[number, number]>('term:exit', callback),
  },
  pickFile: (options: {
    title: string;
    save?: boolean;
    defaultPath?: string;
    filters?: { name: string; extensions: string[] }[];
  }) => ipcRenderer.invoke('holt:pick-file', options),
  windowColors: (colors: WindowColors) => ipcRenderer.invoke('holt:window-colors:set', colors),
  fonts: (): Promise<SystemFont[]> => ipcRenderer.invoke('holt:fonts'),
  preferences: {
    initial: ipcRenderer.sendSync('holt:preferences:get-sync') as Preferences,
    set: (value: Preferences) => ipcRenderer.invoke('holt:preferences:set', value),
  },
  layout: {
    get: (manager?: string) => ipcRenderer.invoke('holt:layout:get', manager),
    set: (layout: unknown, manager?: string) => ipcRenderer.invoke('holt:layout:set', layout, manager),
  },
  run: (command: string, args: string[], input?: string) =>
    ipcRenderer.invoke('otter:run', command, args, input),
  runStream: (command: string, args: string[], input?: string) =>
    ipcRenderer.invoke('otter:run-stream', command, args, input),
  onRunStep: (callback: (message: string | null) => void) => {
    const listener = (_event: unknown, message: string | null) => callback(message);
    ipcRenderer.on('otter:run-step', listener);
    return () => {
      ipcRenderer.removeListener('otter:run-step', listener);
    };
  },
  getLog: () => ipcRenderer.invoke('otter:log:get'),
  expandEnv: (value: string) => ipcRenderer.invoke('otter:expand-env', value),
  clearLog: () => ipcRenderer.invoke('otter:log:clear'),
  onLog: (callback: (entry: unknown) => void) => {
    const listener = (_event: unknown, entry: unknown) => callback(entry);
    ipcRenderer.on('otter:log', listener);
    return () => {
      ipcRenderer.removeListener('otter:log', listener);
    };
  },
  onLogDrop: (callback: (ids: number[]) => void) => {
    const listener = (_event: unknown, ids: number[]) => callback(ids);
    ipcRenderer.on('otter:log:drop', listener);
    return () => {
      ipcRenderer.removeListener('otter:log:drop', listener);
    };
  },
};

contextBridge.exposeInMainWorld('otter', api);
