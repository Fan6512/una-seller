import {spawn,spawnSync} from 'node:child_process';
import {mkdirSync,writeFileSync} from 'node:fs';
import {setTimeout as sleep} from 'node:timers/promises';
import assert from 'node:assert/strict';

const fs=await import('node:fs');
const installed=fs.readFileSync(process.argv[2]);
const original=fs.readFileSync(process.argv[3] || 'candidate/una-seller.exe');
const offset=10066808;
assert.equal(original.toString('ascii',offset,offset+3),'UNK');
original.write('NSS',offset);
assert(installed.equals(original),'unexpected standalone difference');
console.log('PASS exact UNK to NSS delta');
mkdirSync('evidence',{recursive:true});
const app=spawn(process.argv[2],[],{stdio:'ignore'});
try {
  await sleep(4500);
  const script=String.raw`$ErrorActionPreference='Stop'
Add-Type -AssemblyName UIAutomationClient,UIAutomationTypes,System.Windows.Forms,System.Drawing
$target = Get-Process una-seller | Select-Object -First 1
$root = [System.Windows.Automation.AutomationElement]::FromHandle($target.MainWindowHandle)
function ReadControls {
  $root.FindAll([System.Windows.Automation.TreeScope]::Descendants,[System.Windows.Automation.Condition]::TrueCondition) | ForEach-Object { if ($_.Current.ControlType.ProgrammaticName -in 'ControlType.Button','ControlType.Edit','ControlType.Text') { "$($_.Current.AutomationId) $($_.Current.Name) $($_.Current.IsEnabled)" } }
}
Start-Sleep 3
$bounds=$root.Current.BoundingRectangle
$bmp=New-Object Drawing.Bitmap ([int]$bounds.Width),([int]$bounds.Height)
$graphics=[Drawing.Graphics]::FromImage($bmp)
function Capture($name) {
  $graphics.CopyFromScreen([int]$bounds.Left,[int]$bounds.Top,0,0,$bmp.Size)
  $bmp.Save("$pwd\evidence\$name.png",[Drawing.Imaging.ImageFormat]::Png)
}
function RequireControl($pattern) {
  for ($i=0;$i -lt 30;$i++) {
    if (ReadControls | Where-Object { $_ -match $pattern }) { Write-Output "PASS $pattern";return }
    Start-Sleep -Milliseconds 300
  }
  ReadControls
  throw "Missing control $pattern"
}
RequireControl '^ 登录 False
$sh=New-Object -ComObject WScript.Shell
$null=$sh.AppActivate($target.Id)
Start-Sleep 1
[System.Windows.Forms.SendKeys]::SendWait('qa@example.invalid{TAB}offline-fixture')
Start-Sleep 1
ReadControls

Capture filled
if (-not (ReadControls | Where-Object { $_ -match 'login-password' })) {throw 'Missing password input'}
[System.Windows.Forms.SendKeys]::SendWait('{TAB}{SPACE}')
Start-Sleep 1
ReadControls
Capture toggled
`;
  const r=spawnSync('powershell',['-NoProfile','-EncodedCommand',Buffer.from(script,'utf16le').toString('base64')],{stdio:'inherit',timeout:45000});
  assert.equal(r.status,0);
}finally{
  if(app.pid)spawnSync('taskkill',['/pid',String(app.pid),'/t','/f']);
}

Capture login
$sh=New-Object -ComObject WScript.Shell
$null=$sh.AppActivate($target.Id)
Start-Sleep 1
[System.Windows.Forms.SendKeys]::SendWait('qa@example.invalid{TAB}offline-fixture')
Start-Sleep 1
ReadControls

Capture filled
if (-not (ReadControls | Where-Object { $_ -match 'login-password' })) {throw 'Missing password input'}
[System.Windows.Forms.SendKeys]::SendWait('{TAB}{SPACE}')
Start-Sleep 1
ReadControls
Capture toggled
`;
  const r=spawnSync('powershell',['-NoProfile','-EncodedCommand',Buffer.from(script,'utf16le').toString('base64')],{stdio:'inherit',timeout:45000});
  assert.equal(r.status,0);
}finally{
  if(app.pid)spawnSync('taskkill',['/pid',String(app.pid),'/t','/f']);
}
