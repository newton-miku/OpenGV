# Both clients render with OpenGV's native swap chain in ordinary and release builds.
# The only MyGo adaptation here is Explorer tray registration status for the main UI.
param([string]$Output, [string]$LinkFlags='-H windowsgui', [switch]$RetainedViewer,
      [switch]$TestRenderStall, [switch]$TestUIStall)
$ErrorActionPreference='Stop'
if (($TestRenderStall -or $TestUIStall) -and ($RetainedViewer -or $Output -notlike '*.test.exe' -or ($TestRenderStall -and $TestUIStall))) {
    throw 'Choose one stall fixture and a main client output ending in .test.exe'
}
if ((go env CGO_ENABLED) -ne '1' -or (go env GOOS) -ne 'windows') {
    throw 'Windows video requires CGO and a Windows target'
}
go mod download github.com/egoist/mygo
if ($LASTEXITCODE) { throw 'MyGo download failed' }
go test -mod=readonly -count=1 ./internal/nativevideo
if ($LASTEXITCODE) { throw 'Native video tests failed' }

if ($RetainedViewer) {
    if (!$Output) { $Output='OpenGV-watch.exe' }
    go test -mod=readonly -tags mygo_retained -count=1 ./cmd/ogv-watch
    if ($LASTEXITCODE) { throw 'Viewer tests failed' }
    go build -mod=readonly -tags mygo_retained -trimpath -ldflags $LinkFlags -o $Output ./cmd/ogv-watch
    if ($LASTEXITCODE) { throw 'Viewer build failed' }
    return
}

if (!$Output) { $Output='OpenGV.exe' }
$temp=New-Item -ItemType Directory -Path (Join-Path $env:TEMP ('ogv-overlay-'+[guid]::NewGuid()))
try {
    $mod=Join-Path $temp.FullName 'ui.mod'
    Copy-Item go.mod $mod
    Copy-Item go.sum (Join-Path $temp.FullName 'ui.sum')
    $module=go list -m -mod=readonly -f '{{.Dir}}' github.com/egoist/mygo
    if ($LASTEXITCODE -or !$module) { throw 'MyGo unavailable' }
    $copy=Join-Path $temp.FullName 'mygo'
    Copy-Item -LiteralPath $module -Destination $copy -Recurse
    go mod edit "-modfile=$mod" "-replace=github.com/egoist/mygo=$copy"
    if ($LASTEXITCODE) { throw 'Cannot configure temporary module' }

    $files=@{}
    $files[[IO.Path]::GetFullPath("$copy/opengv_tray_windows.go")]=[IO.Path]::GetFullPath("$PSScriptRoot/mygo/tray_status.go.txt")
    $trayPath=[IO.Path]::GetFullPath("$copy/internal/windows/tray.go")
    $tray=[IO.File]::ReadAllText($trayPath)
    $bounds='func (t *tray) Bounds() platform.Rect {'
    if (!$tray.Contains($bounds)) { throw 'Incompatible MyGo tray API' }
    $patched=Join-Path $temp.FullName 'tray.go'
    [IO.File]::WriteAllText($patched,$tray.Replace($bounds,("func (t *tray) OpenGVTrayRegistered() bool { return t.added }"+[Environment]::NewLine+$bounds)))
    $files[$trayPath]=$patched

    if ($TestRenderStall -or $TestUIStall) {
        # Loopback telemetry exists only for the authorized local synthetic client.
        # Inject the pause into the temporary copy, never a production build.
        $window=[IO.Path]::GetFullPath("$PSScriptRoot/../cmd/opengv/session_window.go")
        $source=[IO.File]::ReadAllText($window)
        $hook='shared := next.handle != 0'
        $anchor='var p *livePresenter'
        if (!$source.Contains($hook) -or !$source.Contains($anchor)) { throw 'Stall fixture no longer matches session code' }
        $source=$source.Replace('"sync"',('"sync"'+[Environment]::NewLine+'"time"')).Replace($anchor,($anchor+'; var stallOnce sync.Once'))
        $stall='log.Print("OpenGV test render stall 420 ms"); time.Sleep(420*time.Millisecond)'
        if ($TestUIStall) {
            $stall='w.Update(func(){ before:=p.presented.Load(); time.Sleep(420*time.Millisecond); log.Printf("OpenGV test UI stall 420 ms: %d new DXGI frames",p.presented.Load()-before) })'
        }
        $inject='; if shared && next.mark != nil { stallOnce.Do(func(){'+$stall+'}) }'
        $testSource=Join-Path $temp.FullName 'session_window.go'
        [IO.File]::WriteAllText($testSource,$source.Replace($hook,($hook+$inject)))
        $files[$window]=$testSource
    }
    $overlay=Join-Path $temp.FullName 'overlay.json'
    [IO.File]::WriteAllText($overlay,(@{Replace=$files}|ConvertTo-Json))
    $buildArgs=@("-modfile=$mod","-overlay=$overlay",'-mod=readonly')
    go test @buildArgs -tags opengv_input_test -count=1 -run '^Test(SessionPassivePointer|SessionDeactivate|SessionHUD|SessionFullscreenTransitions|SmartMouse)' ./internal/desktopui
    if ($LASTEXITCODE) { throw 'Session input tests failed' }
    go build @buildArgs -trimpath -ldflags $LinkFlags -o $Output ./cmd/opengv
    if ($LASTEXITCODE) { throw 'OpenGV build failed' }
} finally {
    $root=[IO.Path]::GetFullPath($env:TEMP).TrimEnd('\','/')
    if ($temp.Parent.FullName.TrimEnd('\','/') -eq $root -and $temp.Name -match '^ogv-overlay-[0-9a-f-]{36}$') {
        Remove-Item -LiteralPath $temp.FullName -Recurse -Force
    }
}
