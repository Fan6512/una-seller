import type { KeyboardEvent } from "react";

export const shortcutActions = ["basic", "images", "variants", "save", "translate"] as const;
export type ProductShortcutAction = typeof shortcutActions[number];
export type ProductShortcuts = Record<ProductShortcutAction,string>;
export const shortcutKeys = Array.from({length:12},(_,index)=>"F"+(index+1));
export const defaultProductShortcuts:Readonly<ProductShortcuts> = {basic:"F1",images:"F2",variants:"F3",save:"F5",translate:"F6"};

export function validProductShortcuts(value:unknown):value is ProductShortcuts {
  if(!value||typeof value!=="object")return false;
  const candidate=value as ProductShortcuts;
  const keys=shortcutActions.map(action=>candidate[action]);
  return keys.every(key=>shortcutKeys.includes(key))&&new Set(keys).size===shortcutActions.length;
}
const preferenceKey=(owner:string)=>JSON.stringify(["una.product-editor.shortcuts.v1",owner]);
export function readProductShortcuts(owner:string):ProductShortcuts {
  if(owner)try{
    const value=JSON.parse(localStorage.getItem(preferenceKey(owner))??"null");
    if(validProductShortcuts(value))return Object.fromEntries(shortcutActions.map(action=>[action,value[action]])) as ProductShortcuts;
  }catch{/* unavailable or invalid local preference keeps known defaults */}
  return {...defaultProductShortcuts};
}
export function saveProductShortcuts(owner:string,shortcuts:ProductShortcuts){
  if(!owner||!validProductShortcuts(shortcuts))throw new Error("快捷键无效或重复");
  localStorage.setItem(preferenceKey(owner),JSON.stringify(shortcuts));
}

// Consume assigned bare F-keys inside the focused product detail even if
// the operation is unavailable, so browser defaults cannot discard a draft.
// Only eligible real controls can dispatch; native Tab and modifiers are untouched.
export function handleProductShortcut(event:KeyboardEvent<HTMLElement>,shortcuts:ProductShortcuts,locked:boolean){
  if(event.defaultPrevented||event.ctrlKey||event.metaKey||event.altKey||event.shiftKey)return;
  const action=shortcutActions.find(action=>shortcuts[action]===event.key);
  if(!action||!(event.target instanceof Element)||!event.currentTarget.contains(event.target))return;
  event.preventDefault();
  if(locked||event.repeat||event.nativeEvent.isComposing||event.keyCode===229||
    event.target.closest("dialog,[role=dialog],[hidden],[inert]")||
    Array.from(document.querySelectorAll("dialog[open],[role=dialog][aria-modal=true]")).some(node=>node.getClientRects().length))return;
  const button=event.currentTarget.querySelector<HTMLButtonElement>(`button[data-product-shortcut="${action}"]`);
  if(!button||button.disabled||button.closest("[hidden],[inert]")||!button.getClientRects().length)return;
  button.click();
  if(action==="basic"||action==="images"||action==="variants")button.focus({preventScroll:true});
}
