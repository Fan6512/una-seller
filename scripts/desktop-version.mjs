#!/usr/bin/env node
// Single explicit version change per distributable candidate, never per CI retry.
// Usage: node scripts/desktop-version.mjs --check
//        node scripts/desktop-version.mjs 0.3
//        node scripts/desktop-version.mjs 1.0-beta.1  # prerelease
//        node scripts/desktop-version.mjs 1.0  # stable, only after release approval
// Package managers and Tauri store 0.3.0/1.0.0, while the product UI shows two parts.
import { readFileSync, writeFileSync } from "node:fs";
import { fileURLToPath } from "node:url";

const root=new URL("../",import.meta.url);
const path=(name)=>fileURLToPath(new URL(name,root));
const sources={
  packageJSON:"apps/desktop/package.json",
  npmLock:"apps/desktop/package-lock.json",
  tauri:"apps/desktop/src-tauri/tauri.conf.json",
  cargo:"apps/desktop/src-tauri/Cargo.toml",
  cargoLock:"apps/desktop/src-tauri/Cargo.lock",
};
const files=Object.fromEntries(Object.entries(sources).map(([k,v])=>[k,readFileSync(path(v),"utf8")]));
const pkg=JSON.parse(files.packageJSON);
const lock=JSON.parse(files.npmLock);
const tauri=JSON.parse(files.tauri);
const cargoVersion=/^version = "([^"]+)"$/m.exec(files.cargo)?.[1];
const cargoLockEntries=[...files.cargoLock.matchAll(/\[\[package\]\]\r?\nname = "una-seller"\r?\nversion = "([^"]+)"/g)];
const cargoLockVersion=cargoLockEntries[0]?.[1];
const versions=[pkg.version,lock.version,lock.packages[""].version,tauri.version,cargoVersion,cargoLockVersion];
const versionFormat=/^(0|[1-9]\d*)\.(0|[1-9]\d*)\.0(?:-beta\.([1-9]\d*))?$/;
function parseVersion(value) {
  if (typeof value !== "string") return null;
  const match=versionFormat.exec(value);
  if(!match || (match[1]==="0" && match[3])) return null;
  return [BigInt(match[1]), BigInt(match[2]), match[3] ? 0n : 1n, BigInt(match[3] ?? "0")];
}
if(!versions.every(x=>x===versions[0]&&parseVersion(x)!==null))
  throw new Error("Desktop version files must agree and use MAJOR.MINOR.0 or MAJOR.MINOR.0-beta.N (major >= 1): "+JSON.stringify(versions));
const current=versions[0];
if(process.argv[2]==="--check"&&process.argv.length===3){
  console.log("Desktop version files agree:",current);
  process.exit(0);
}
const userVersion=process.argv[2];
const publicFormat=/^(0|[1-9]\d*)\.(0|[1-9]\d*)(-beta\.[1-9]\d*)?$/;
const publicMatch=publicFormat.exec(userVersion ?? "");
if(process.argv.length!==3||!publicMatch)
  throw new Error("Usage: node scripts/desktop-version.mjs --check | MAJOR.MINOR[-beta.N]");
const target=publicMatch[1]+"."+publicMatch[2]+".0"+(publicMatch[3] ?? "");
const before=parseVersion(current), after=parseVersion(target);
if(!after)throw new Error("Invalid desktop version: "+target);
const firstDifference=after.findIndex((value,index)=>value!==before[index]);
if(firstDifference===-1||after[firstDifference]<before[firstDifference])
  throw new Error("Version must strictly increase: "+current+" -> "+target);
const changeJSON=(original,keys)=>{
  const copy=JSON.parse(original);
  for(const key of keys){
    let cursor=copy;
    for(const part of key.slice(0,-1))cursor=cursor[part];
    cursor[key[key.length-1]]=target;
  }
  return JSON.stringify(copy,null,2)+"\n";
};
const cargoName=files.cargo.replace(/^version = "[^"]+"$/m, 'version = "'+target+'"');
if(cargoLockEntries.length!==1)throw new Error("Cargo.lock project package not unique");
const oldLock=cargoLockEntries[0][0];
const cargoLocked=files.cargoLock.replace(oldLock,oldLock.replace(/version = "[^"]+"$/,'version = "'+target+'"'));
const edits={
  packageJSON:changeJSON(files.packageJSON,[["version"]]),
  npmLock:changeJSON(files.npmLock,[["version"],["packages","","version"]]),
  tauri:changeJSON(files.tauri,[["version"]]),
  cargo:cargoName,
  cargoLock:cargoLocked,
};
for(const [name,body] of Object.entries(edits))writeFileSync(path(sources[name]),body);
console.log("Desktop candidate version:",current,"->",target,"(display V"+publicMatch[1]+"."+publicMatch[2]+(publicMatch[3]?" 测试版":publicMatch[1]==="0"?" 测试版":" 正式版")+")");
