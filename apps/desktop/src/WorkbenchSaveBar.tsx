import type { KeyboardEvent } from "react";
import { Button } from "./ui";

// Only the focused editor owns Ctrl/Cmd+S. No document listener, no publish
// side effect, no interception of IME or nested modal editing.
export function handleWorkbenchSaveKey(event:KeyboardEvent<HTMLElement>,save:()=>void,disabled:boolean) {
  if(event.defaultPrevented||event.nativeEvent.isComposing||event.keyCode===229||event.altKey||event.shiftKey||
      !(event.ctrlKey||event.metaKey)||event.key.toLowerCase()!=="s")return;
  event.preventDefault();
  if(event.target instanceof Element&&event.target.closest("dialog,[role=dialog]"))return;
  if(!disabled&&!event.repeat)save();
}
export function WorkbenchSaveBar({status,label,saving,disabled,onSave}:{
  status:string;label:string;saving:boolean;disabled:boolean;onSave:()=>void;
}) {
  return <div className="workbench-save-bar">
    <span role="status">{saving?"保存中…":status}</span>
    <Button size="standard" loading={saving} disabled={disabled} onClick={onSave}>{label}</Button>
  </div>;
}
