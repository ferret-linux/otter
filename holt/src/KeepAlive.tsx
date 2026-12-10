import { createContext, Suspense, useContext, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import { matchPath, Navigate, useLocation, type Location } from 'react-router-dom';

// Pages kept alive at once. The fixed pages are fewer than this, so the rest
// goes to container pages; the least recently shown page is dropped first.
const MAX_PAGES = 12;

interface KeepAliveValue {
  /**
   * Forget a kept page, e.g. the page of a container that was just removed.
   * Call it together with a navigation away; until then the path shows nothing.
   */
  drop: (pathname: string) => void;
}

const KeepAliveContext = createContext<KeepAliveValue>({ drop: () => undefined });

export const useKeepAlive = (): KeepAliveValue => useContext(KeepAliveContext);

interface KeepAliveRoutesProps {
  /** Route patterns that are kept alive; any other path redirects to `/`. */
  patterns: string[];
  fallback: ReactNode;
  /**
   * The element the pages scroll in; each page keeps its own position there.
   * An element rather than a ref: a parent's ref is set only after this
   * component's layout effects have run.
   */
  scroller: HTMLElement | null;
  /** Renders the routes for one kept page, resolved against its own location. */
  render: (location: Location) => ReactNode;
}

/**
 * Keeps every visited page mounted and only hides the inactive ones, so a
 * page keeps its state (inputs, results, running operations, scroll position)
 * when you navigate away and back, the way a desktop app's views do.
 */
export default function KeepAliveRoutes({ patterns, fallback, scroller, render }: KeepAliveRoutesProps) {
  const location = useLocation();
  const current = location.pathname;
  const known = patterns.some((pattern) => matchPath(pattern, current) !== null);

  // Render order stays stable (moving kept DOM around is wasted work);
  // recency is tracked separately for eviction.
  const [pages, setPages] = useState<Location[]>([]);
  const recent = useRef<string[]>([]);
  const scroll = useRef(new Map<string, number>());

  // A dropped page must not come straight back: drop() usually runs just
  // before a navigation away that the router applies a render later, and
  // re-adding the page in between would keep its old instance (and any open
  // dialog, which portals outside the hidden wrapper) alive.
  const dropped = useRef(new Set<string>());
  for (const path of dropped.current) if (path !== current) dropped.current.delete(path);

  const index = pages.findIndex((page) => page.pathname === current);
  if (known && !dropped.current.has(current) && (index === -1 || pages[index].key !== location.key)) {
    recent.current = [...recent.current.filter((path) => path !== current), current];
    const evicted = new Set(recent.current.slice(0, Math.max(0, recent.current.length - MAX_PAGES)));
    recent.current = recent.current.filter((path) => !evicted.has(path));
    const next = index === -1 ? [...pages, location] : pages.map((page, i) => (i === index ? location : page));
    setPages(next.filter((page) => !evicted.has(page.pathname)));
  }

  // Each page remembers its own scroll position.
  const shown = useRef(current);
  useLayoutEffect(() => {
    shown.current = current;
    scroller?.scrollTo(0, scroll.current.get(current) ?? 0);
  }, [current, scroller]);
  useLayoutEffect(() => {
    if (!scroller) return undefined;
    const save = () => scroll.current.set(shown.current, scroller.scrollTop);
    scroller.addEventListener('scroll', save, { passive: true });
    return () => scroller.removeEventListener('scroll', save);
  }, [scroller]);

  const value = useMemo<KeepAliveValue>(
    () => ({
      drop: (pathname) => {
        dropped.current.add(pathname);
        recent.current = recent.current.filter((path) => path !== pathname);
        scroll.current.delete(pathname);
        setPages((list) => list.filter((page) => page.pathname !== pathname));
      },
    }),
    [],
  );

  return (
    <KeepAliveContext.Provider value={value}>
      {!known && <Navigate to="/" replace />}
      {pages.map((page) => (
        // holt-page (global.css) fades the page in each time it is shown.
        <div key={page.pathname} className="holt-page" style={page.pathname === current ? undefined : { display: 'none' }}>
          <Suspense fallback={fallback}>{render(page)}</Suspense>
        </div>
      ))}
    </KeepAliveContext.Provider>
  );
}
