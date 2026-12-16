param(
    [Parameter(Mandatory)][ValidateRange(1,2147483647)][int]$SessionProcessId,
    [string]$ExpectedDeviceId, [string]$ExpectedVersion, [string]$ExpectedOS,
    [string]$ExpectedCodec, [string]$ExpectedResolution, [string]$ExpectedIPVersion,
    [string]$ExpectedEncryption, [string]$ExpectedTransport, [string]$ExpectedICEPair,
    [string]$ExpectedICEPolicy, [string]$ExpectedPathEvidence,
    [string]$ExpectedInitialDisplay, [string]$ExpectedNextDisplay,
    [string]$ExpectedNextResolution, [switch]$ExpectWatch,
    [switch]$ExpectNoCandidates, [switch]$ExpectReceiverDisconnect,
    [switch]$ExpectFirstFrameTimeout, [switch]$ExpectMediaSetupFailure,
    [switch]$CheckPresentation, [switch]$CheckDisplayModes
)
$ErrorActionPreference = 'Stop'
[Console]::OutputEncoding = [Text.UTF8Encoding]::new($false)
Add-Type -AssemblyName UIAutomationClient, UIAutomationTypes
$process = Get-Process -Id $SessionProcessId
$timer = [Diagnostics.Stopwatch]::StartNew()
$cache = [Windows.Automation.CacheRequest]::new()
$cache.Add([Windows.Automation.AutomationElement]::NameProperty)
$cache.Add([Windows.Automation.AutomationElement]::ControlTypeProperty)
function Read-Window {
    # Popup transitions can invalidate an entire UIA snapshot. Retry reads only.
    for ($attempt = 0; ; $attempt++) {
        try { return Get-Snapshot }
        catch [Windows.Automation.ElementNotAvailableException] {
            if ($attempt -ge 5 -or $timer.ElapsedMilliseconds -ge 41000) { throw }
            Start-Sleep -Milliseconds 80
        }
    }
}

function Get-Root {
    $process.Refresh()
    if ($process.HasExited) { throw 'Test process exited' }
    $handle = $process.MainWindowHandle
    if (!$handle) { throw 'No test window' }
    $root = [Windows.Automation.AutomationElement]::FromHandle($handle)
    if ($root.Current.ProcessId -ne $SessionProcessId) { throw 'Wrong window PID' }
    return $root
}

function Get-Snapshot {
    $root = Get-Root
    $scope = $cache.Activate()
    try {
        $nodes = $root.FindAll([Windows.Automation.TreeScope]::Descendants,
            [Windows.Automation.Condition]::TrueCondition)
    } finally { $scope.Dispose() }
    $map = [hashtable]::new([StringComparer]::Ordinal)
    foreach ($node in $nodes) {
        $name = $node.Cached.Name
        if ($name -and (!$map.ContainsKey($name) -or $node.Cached.ControlType -eq [Windows.Automation.ControlType]::Button)) { $map[$name] = $node }
    }
    return $map
}
function Wait-Names([string[]]$names) {
    $end = [Math]::Min(41000, [int]$timer.ElapsedMilliseconds + 7000)
    do {
        $ui = Read-Window
        $missing = @($names | Where-Object { !$ui.ContainsKey($_) })
        if (!$missing.Count) { return $ui }
        Start-Sleep -Milliseconds 100
    } while ($timer.ElapsedMilliseconds -lt $end)
    throw "Missing: $($missing -join ', '); found: $($ui.Keys -join '|')"
}

function Find-Name([string]$name) {
    $condition = [Windows.Automation.PropertyCondition]::new([Windows.Automation.AutomationElement]::NameProperty, $name)
    return (Get-Root).FindFirst([Windows.Automation.TreeScope]::Descendants, $condition)
}

function Press-Button($name) {
    # A panel heading can have the same name as its trigger.
    $label = [Windows.Automation.PropertyCondition]::new([Windows.Automation.AutomationElement]::NameProperty, $name)
    $role = [Windows.Automation.PropertyCondition]::new([Windows.Automation.AutomationElement]::ControlTypeProperty, [Windows.Automation.ControlType]::Button)
    $button = (Get-Root).FindFirst([Windows.Automation.TreeScope]::Descendants, [Windows.Automation.AndCondition]::new($label, $role))
    if (!$button -or $button.Current.ProcessId -ne $SessionProcessId -or $process.HasExited) { throw "Missing PID-scoped button: $name" }
    $button.GetCurrentPattern([Windows.Automation.InvokePattern]::Pattern).Invoke()
    Start-Sleep -Milliseconds 120
}

function Check-Source($ui, [int]$hz, [string]$target) {
    $modes = @($ui.Keys | Where-Object { $_ -cmatch "^本机 [1-9][0-9]+ Hz / 对端 $hz Hz$" })
    if ($modes.Count -ne 1) { throw "Expected one matched display mode for $hz Hz" }
    Write-Output "Display modes: $($modes[0]); target: $target"
}

function Close-Info {
    if (!(Find-Name '设备 ID')) { throw 'Connection panel already closed' }
    Press-Button '连接信息'
    for ($i = 0; $i -lt 30; $i++) {
        if (!(Find-Name '设备 ID')) { return }
        Start-Sleep -Milliseconds 50
    }
    $ui = Read-Window
    if ($ui.ContainsKey('设备 ID')) { throw "Connection panel did not close: $($ui.Keys -join '|')" }
}

$endModes = @(@($ExpectNoCandidates, $ExpectReceiverDisconnect, $ExpectFirstFrameTimeout, $ExpectMediaSetupFailure) | Where-Object { $_.IsPresent })
if ($endModes.Count -gt 1) { throw 'Conflicting end states' }
if ($endModes.Count) {
    $notice = '请关闭会话窗口后，从首页重试'
    if ($ExpectNoCandidates) { $notice = '本机未收集到公网连接所需的网络地址，请检查网络或中继服务后重试。' }
    if ($ExpectFirstFrameTimeout) { $notice = '等待首帧超时，请检查对端屏幕采集和网络。' }
    if ($ExpectMediaSetupFailure) { $notice = '公网链路已建立，但桌面媒体协商未完成，请检查被控端的屏幕采集。' }
    $null = Wait-Names @($notice, '请关闭会话窗口后，从首页重试')
    Press-Button '连接信息'
    $ended = Wait-Names @('统计已停止', '已停止')
    if ($ExpectReceiverDisconnect -and !$ended.ContainsKey('链路已断开')) { throw 'Missing disconnect state' }
    Close-Info
    Press-Button '关闭'
    return
}

if (!$ExpectedDeviceId -or !$ExpectedResolution) { throw 'Expected device and resolution required' }
$tabs = @('切换到显示屏 1', '切换到显示屏 2')
$displays = @($ExpectedInitialDisplay, $ExpectedNextDisplay)
$sizes = @($ExpectedResolution, $ExpectedNextResolution)
$required = @('连接信息', '控制中心', '关闭')
if ($ExpectWatch) { $required += '观看模式' }
if ($ExpectedInitialDisplay) {
    if (!$ExpectedNextDisplay -or !$ExpectedNextResolution) { throw 'Incomplete switch expectations' }
    $required += $tabs
}
$ui = Wait-Names $required
if ($ui.ContainsKey('远控选项') -or $ui.ContainsKey('切换显示屏')) { throw 'Unexpected floating session toolbar' }
if ($ui.ContainsKey('观看模式') -ne $ExpectWatch.IsPresent) { throw 'Wrong watch mode' }
if ($ExpectedInitialDisplay) {
    for ($i = 0; $i -lt 2; $i++) {
        $help = $ui[$tabs[$i]].Current.HelpText
        if ($help -cne $displays[$i]) { throw "Unexpected display tooltip: $help" }
    }
} elseif ($ui.ContainsKey($tabs[1])) { throw 'Unexpected display switch' }

$fields = [ordered]@{
    '设备 ID' = $ExpectedDeviceId; '版本' = $ExpectedVersion; '系统' = $ExpectedOS
    '加密方式' = $ExpectedEncryption; '传输方式' = $ExpectedTransport
    'IP 版本' = $ExpectedIPVersion; 'ICE 候选' = $ExpectedICEPair
    '连接策略' = $ExpectedICEPolicy; '路径证据' = $ExpectedPathEvidence
}
if (!$ExpectedTransport) { $fields['传输方式'] = 'LAN P2P' }
if (!$ExpectedEncryption) { $fields['加密方式'] = '无' }
$checks = @('实时统计', '解码帧率', '分辨率', $ExpectedResolution)
foreach ($field in $fields.Keys) {
    if ($fields[$field]) { $checks += @($field, $fields[$field]) }
}
if ($ExpectedCodec) { $checks += $ExpectedCodec }
Press-Button '连接信息'
if ($CheckDisplayModes) { $checks += @('屏幕刷新率', '编码目标', '3.75 Mbps · 60 FPS') }
$info = Wait-Names $checks
Write-Output "连接信息 OK: $ExpectedResolution; watch=$($ExpectWatch.IsPresent)"
if ($CheckDisplayModes) { Check-Source $info 60 '3.75 Mbps · 60 FPS' }
if ($CheckPresentation) {
    # Only check the labels here. A long measurement must not depend on
    # focus: the session intentionally dismisses its controls on blur.
    $null = Wait-Names @('呈现帧率','DXGI 呈现帧率','呈现间隔 P95','最长呈现间隔','待提交帧替换')
}
Close-Info

if ($ExpectedInitialDisplay) {
    # A selected tab has no OnClick. The resolution comes from the presenter,
    # not the requested mode. Never retry an Invoke (exactly four requests).
    $notices = @('被控端未切换显示屏，已保留原画面', '切换失败，已恢复原显示屏')
    for ($step = 0; $step -lt 4; $step++) {
        $target = @(1, 1, 1, 0)[$step]
        $index = @(0, 0, 1, 0)[$step]
        Press-Button $tabs[$target]
        if ($step -lt 2) {
            $null = Wait-Names @($notices[$step])
            Write-Output $notices[$step]
        }
        Press-Button '连接信息'
        $checks = @('分辨率', $sizes[$index])
        if ($CheckDisplayModes) {
            $mode = @(60, 30)[$index]
            $targetText = @('3.75 Mbps · 60 FPS', '2.5 Mbps · 30 FPS')[[int]($step -ge 2)]
            $checks += @('屏幕刷新率', '编码目标', $targetText)
        }
        $info = Wait-Names $checks
        if ($CheckDisplayModes) { Check-Source $info $mode $targetText }
        Write-Output "$($displays[$index]) OK: $($sizes[$index])"
        Close-Info
    }
}
Press-Button '关闭'
