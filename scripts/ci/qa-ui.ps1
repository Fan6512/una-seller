$ErrorActionPreference='Stop'
Add-Type -AssemblyName UIAutomationClient,UIAutomationTypes,System.Windows.Forms,System.Drawing
$client="$env:RUNNER_TEMP\UnaQA\una-seller.exe"
$sh=New-Object -ComObject WScript.Shell
function Attach {
  for($i=0;$i -lt 100;$i++){
    $p=Get-Process una-seller -ErrorAction SilentlyContinue | Where-Object { $_.MainWindowHandle -ne [IntPtr]::Zero -and $_.Path -eq $client } | Select-Object -First 1
    if($p){
      $script:root=[System.Windows.Automation.AutomationElement]::FromHandle($p.MainWindowHandle)
      $null=$sh.AppActivate($p.Id)
      Start-Sleep 2
      return
    }
    Start-Sleep -Milliseconds 500
  }
  throw 'No packaged client window'
}
function Controls {
  $root.FindAll([System.Windows.Automation.TreeScope]::Descendants,[System.Windows.Automation.Condition]::TrueCondition)
}
function Need($pattern) {
  for ($i=0;$i -lt 24;$i++) {
    $all=Controls
    foreach($c in $all){
      if ($c.Current.Name -match $pattern -and $c.Current.IsEnabled -and ($pattern -ne '^查看' -or $c.Current.ControlType.ProgrammaticName -eq 'ControlType.ComboBox')) {Write-Host "PASS $pattern";return $c}
    }
    Start-Sleep -Milliseconds 300
  }
  $all | ForEach-Object { $_.Current.Name } | Select-Object -Unique -Last 60 | Out-Host
  throw "Missing $pattern"
}
function Keys($s){[System.Windows.Forms.SendKeys]::SendWait($s);Start-Sleep -Milliseconds 600}
function Hit($pattern){
  $c=Need $pattern
  $c.SetFocus()
  Keys '{ENTER}'
}
function Capture($name) {
  $bounds=$root.Current.BoundingRectangle
  $bmp=New-Object Drawing.Bitmap ([int]$bounds.Width),([int]$bounds.Height)
  $graphics=[Drawing.Graphics]::FromImage($bmp)
  $graphics.CopyFromScreen([int]$bounds.Left,[int]$bounds.Top,0,0,$bmp.Size)
  $bmp.Save("$pwd\evidence\$name.png",[Drawing.Imaging.ImageFormat]::Png)
  $graphics.Dispose();$bmp.Dispose()
}
try {
  $app=Start-Process $client -PassThru
  Attach
  $null=Need '^欢迎回来$'
  Keys 'qa@example.invalid{TAB}offline-fixture{ENTER}'
  $null=Need '^工作台$'
  Capture signedin
  Hit '^设置'
  Hit '^客户端与更新$'
  $null=Need '^当前版本'
  Capture versions
  Hit '^下载更新$'
  $null=Need '^安装并重启$'
  Capture verified
  Hit '^安装并重启$'
  if(!$app.WaitForExit(40000)){throw 'Old process still active'}
  Start-Sleep 5
  Attach
  $null=Need '^工作台$'
  if((Get-FileHash $client).Hash -ne (Get-FileHash extracted/una-seller.exe).Hash){throw 'Upgrade binary mismatch'}
  Write-Host 'PASS exact installed candidate after updater restart'
  Hit '^工作台$'
  Hit '^产品箱$'
  Hit '^打开产品箱商品 QA Orange$'
  Hit '^复制编号$'
  if((Get-Clipboard -Raw).Trim() -ne '96001234'){throw 'Clipboard product number mismatch'}
  Capture active
  Hit '^移入回收站$'
  Keys '{ENTER}'
  $null=Need '已移入回收站'
  $combo=Need '^查看'
  $combo.SetFocus();Keys '{END}'
  Hit '^打开产品箱商品 QA Orange$'
  $null=Need '此商品已移入回收站'
  $null=Need '96001234'
  Capture archived
  Hit '^恢复原商品$'
  Keys '{ENTER}'
  $null=Need '已恢复'
  $combo=Need '^查看'
  $combo.SetFocus();Keys '{HOME}'
  Hit '^打开产品箱商品 QA Orange$'
  Set-Clipboard -Value 'reset'
  Hit '^复制编号
  Capture restored
} catch {
  if($root){try{Capture failure}catch{}}
  throw
} finally {
  Get-Process una-seller -ErrorAction SilentlyContinue | Stop-Process -Force
}

  if((Get-Clipboard -Raw).Trim() -ne '96001234'){throw 'Restored number mismatch'}
  Write-Host 'PASS original product number retained'
  Capture restored
} catch {
  if($root){try{Capture failure}catch{}}
  throw
} finally {
  Get-Process una-seller -ErrorAction SilentlyContinue | Stop-Process -Force
}
