import {useEffect, useRef} from 'react';
const actions = new Set<() => void>();
const overlays = new Set<() => void>();
export function useBackAction(enabled: boolean, action: () => void,overlay=false) {
  const current = useRef(action); current.current = action;
  useEffect(() => {
    if (!enabled) return;
    const back = () => current.current(), collection=overlay?overlays:actions; collection.add(back);
    return () => { collection.delete(back); };
  }, [enabled,overlay]);
}
export function runOverlayBackAction(){const last=[...overlays].at(-1);if(!last)return false;last();return true;}
export function runBackAction() {
  const last = [...actions].at(-1);
  if (!last) return false;
  last(); return true;
}
