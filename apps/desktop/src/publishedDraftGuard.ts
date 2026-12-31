import { useConfirmation } from "./uiInteractions";
import { useCallback, useRef } from "react";

// The parent owns one dirty flag. A cancelled navigation must not clear it.
export function usePublishedDraftGuard() {
  const ask = useConfirmation();
  const dirty = useRef(false);
  const onDirtyChange = useCallback((value: boolean) => { dirty.current = value; }, []);
  const confirmDiscard = useCallback(async () => {
    if (dirty.current && !await ask("当前商品草稿有未保存修改，确定放弃修改并离开？", "放弃修改", true)) return false;
    return true;
  }, [ask]);
  const discard = useCallback(() => {
    dirty.current = false;
    return true;
  }, []);
  const allowDiscard = useCallback(async () => await confirmDiscard() && discard(), [confirmDiscard, discard]);
  const hasUnsaved = useCallback(() => dirty.current, []);
  return { confirmDiscard, discard, onDirtyChange, allowDiscard, hasUnsaved };
}
