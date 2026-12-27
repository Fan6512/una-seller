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
function Need($pattern,$button=$false) {
  for ($i=0;$i -lt 24;$i++) {
    $all=Controls
    foreach($c in $all){
      if ((!$button -or $c.Current.ControlType.ProgrammaticName -eq "ControlType.Button") -and $c.Current.Name -match $pattern -and $c.Current.IsEnabled -and ($pattern -ne '^查看' -or $c.Current.ControlType.ProgrammaticName -eq 'ControlType.ComboBox')) {Write-Host "PASS $pattern";return $c}
    }
    Start-Sleep -Milliseconds 300
  }
  $all | ForEach-Object { $_.Current.Name } | Select-Object -Unique -Last 60 | Out-Host
  throw "Missing $pattern"
}
function Keys($s){[System.Windows.Forms.SendKeys]::SendWait($s);Start-Sleep -Milliseconds 600}
function Hit($pattern){
  $c=Need $pattern $true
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
  Hit '^订单管理$'
  Hit '^采购$'
  $cost=Need '^人民币采购总金额'
  $cost.SetFocus();Keys '16.50'
  $tracking=Need '^国内采购运单号'
  $tracking.SetFocus();Keys 'QA778899'
  Capture purchase
  Hit '^保存采购关联$'
  Hit '^编辑采购$'
  foreach($pair in @(@('人民币采购总金额','16.50'),@('国内采购运单号','QA778899'))){
    $field=Need $pair[0]
    if($field.GetCurrentPattern([System.Windows.Automation.ValuePattern]::Pattern).Current.Value -ne $pair[1]){throw 'Readback mismatch'}
  }
  Capture readback
  Hit '^关闭采购关联$'
  Hit '^已刊登商品$'
  Hit 'QA Mango'
  Hit '^复制到产品库$'
  Hit '^确认复制$'
  $null=Need '^核实原请求'
  Capture pending
  Keys '%{F4}'
  if(!$app.WaitForExit(12000)){throw 'Client did not exit'}
  $app=Start-Process $client -PassThru
  Attach
  Hit '^已刊登商品$'
  Hit 'QA Mango'
  Hit '^查看复制服务状态$'
  $null=Need '当前不能接收'
  Hit '^核实原请求'
  if(Controls | Where-Object {$_.Current.Name -match '^继续提交原请求'}){throw '503 exposed retry'}
  Capture uncertain
  Hit '^核实原请求'
  Hit '^继续提交原请求'
  $null=Need '^确认继续提交$'
  Capture confirmation
  New-Item -ItemType File evidence/explicit-confirmation.flag | Out-Null
  Hit '^确认继续提交$'
  $null=Need '^取消任务$'
  Capture resumed
} catch {
  if($root){try{Capture failure}catch{}}
  throw
} finally {
  Get-Process una-seller -ErrorAction SilentlyContinue | Stop-Process -Force
}
