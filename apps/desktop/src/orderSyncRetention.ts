import { useRef, useState } from "react";

export function useOrderSyncRetention(beginSync: () => (() => void) | undefined) {
  const [active, setActive] = useState(false);
  const inFlight = useRef(false);
  // Section navigation must not unmount an explicitly syncing order page.
  // Account/workspace teardown still unmounts it and aborts the request.
  const begin = () => {
    if (inFlight.current) return;
    const end = beginSync();
    if (!end) return;
    inFlight.current = true;
    setActive(true);
    let ended = false;
    return () => {
      if (ended) return;
      ended = true;
      inFlight.current = false;
      end();
      setActive(false);
    };
  };
  return { active, begin };
}
