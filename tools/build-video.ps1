# Build against a pinned MyGo version without changing the module cache.
param([string]$Output, [string]$LinkFlags='-H windowsgui', [switch]$RetainedViewer, [switch]$TestRenderStall)
$ErrorActionPreference='Stop'
if ($TestRenderStall -and ($RetainedViewer -or $Output -notlike '*.test.exe')) {
 throw 'A render-stall fixture requires a separate main client output ending in .test.exe'
}
$temp=New-Item -ItemType Directory -Path (Join-Path $env:TEMP ('ogv-overlay-'+[guid]::NewGuid()))
try {
$mod=Join-Path $temp.FullName 'video.mod'
$sum=Join-Path $temp.FullName 'video.sum'
Copy-Item go.mod $mod
Copy-Item go.sum $sum
$targetPackage='./cmd/opengv'
$tags='opengv_video'
if ($RetainedViewer) {
 $targetPackage='./cmd/ogv-watch'
 $tags+=',mygo_retained'
 if (!$Output) { $Output='OpenGV-watch.exe' }
 # Use the same experimental pin as the isolated bridge, never the app's go.mod.
 $beta=go mod edit -json "-modfile=internal/mygobridge/beta13.mod" | ConvertFrom-Json
 $version=($beta.Require | Where-Object Path -eq 'github.com/egoist/mygo').Version
 if (!$version) { throw 'Missing experimental MyGo pin' }
 # The Windows viewer also links x/sys at the beta's transitive minimum.
 go mod edit "-modfile=$mod" "-require=github.com/egoist/mygo@$version" "-require=golang.org/x/sys@v0.50.0"
 if ($LASTEXITCODE) { throw 'Cannot configure retained viewer' }
 Get-Content internal/mygobridge/beta13.sum | Add-Content $sum -Encoding ascii
}
if (!$Output) { $Output='OpenGV.exe' }
go mod download "-modfile=$mod" github.com/egoist/mygo
if ($LASTEXITCODE) { throw 'MyGo download failed' }
$module=go list -m "-modfile=$mod" -f '{{.Dir}}' github.com/egoist/mygo
if ($LASTEXITCODE -or !$module) { throw 'MyGo unavailable' }
$copy=Join-Path $temp.FullName 'mygo'
Copy-Item -LiteralPath $module -Destination $copy -Recurse
$module=$copy
go mod edit "-modfile=$mod" "-replace=github.com/egoist/mygo=$copy"
if ($LASTEXITCODE) {throw 'Cannot configure temporary module'}
$files=@{}
if (!$RetainedViewer) {
 $files[[IO.Path]::GetFullPath("$module/ui/opengv_pointer_probe.go")]=[IO.Path]::GetFullPath("$PSScriptRoot/mygo/pointer_probe.go.txt")
 $files[[IO.Path]::GetFullPath("$module/ui/opengv_video.go")]=[IO.Path]::GetFullPath("$PSScriptRoot/mygo/video_repaint.go.txt")
}
function Add-VideoOverlay([string]$file,[string]$before,[string]$after) {
 $source=[IO.Path]::GetFullPath($file)
 $target=Join-Path $temp.FullName ([IO.Path]::GetFileName($file))
 $text=[IO.File]::ReadAllText($(if($files.ContainsKey($source)){$target}else{$source}))
 if (!$text.Contains($before)) {throw "Incompatible renderer in $file"}
 [IO.File]::WriteAllText($target,$text.Replace($before,$after))
 $files[$source]=$target
}
if (!$RetainedViewer) {
 # NewTray returns before Explorer accepts or refuses the icon. Read the
 # backend's last result on the UI thread, including TaskbarCreated retries.
 $files[[IO.Path]::GetFullPath("$module/opengv_tray_windows.go")]=[IO.Path]::GetFullPath("$PSScriptRoot/mygo/tray_status.go.txt")
 $trayBounds='func (t *tray) Bounds() platform.Rect {'
 Add-VideoOverlay "$module/internal/windows/tray.go" $trayBounds ("func (t *tray) OpenGVTrayRegistered() bool { return t.added }`n"+$trayBounds)
 # The stable runtime records every pointer event as input. Discharge only
 # a plain move on a video surface if it requested no view change. Real
 # input, hover changes and updates already queued keep their invalidation.
 Add-VideoOverlay "$module/ui/runtime.go" 'type engine struct {' 'type engine struct { videoSurface bool; videoPress videoPress;'
 $event='func (rt *engine) event(ev platform.SurfaceEvent) (taken bool) {'
 Add-VideoOverlay "$module/ui/input.go" $event ($event+' passiveVideoMove := rt.passiveVideoMove(ev);')
 # Mouse capture is opt-in for a single remote canvas. Menu and native
 # controls retain the original MyGo press semantics.
 Add-VideoOverlay "$module/ui/input.go" 'chain := rt.hitChain(x, y)' 'chain := rt.hitChain(x, y); if rt.videoPressOutside(chain) { return }'
 # A declined video press (black bars, disarmed secondary click) must not
 # become a MyGo button press and steal capture from another mouse button.
 $default='if button == 0 && clicks == 1 && target != nil && target.passClick {'
 Add-VideoOverlay "$module/ui/input.go" $default ('if h != nil && h.id == rt.videoPress.id && rt.pointerType == PointerMouse {rt.requestFrame(); return}; '+$default)
 $pressed='rt.pressed, rt.pressButton, rt.pressClicks = h, button, clicks'
 Add-VideoOverlay "$module/ui/input.go" $pressed ('rt.videoPressDown(h,button); '+$pressed)
 Add-VideoOverlay "$module/ui/input.go" 'if button == rt.pressButton {' 'if rt.videoPressUp(button,canceled) { return }; if button == rt.pressButton {'
 Add-VideoOverlay "$module/ui/input.go" 'rt.updateTextInput()' 'rt.updateTextInput(); if passiveVideoMove && !rt.buildAsked { rt.input = false }'
}
$d=Join-Path $module 'internal/gpu/d3d11'
Add-VideoOverlay "$module/internal/scene/scene.go" 'type Image struct {' 'type Image struct { VideoPresent func(bool);'
Add-VideoOverlay "$d/d3d11.go" 'type Renderer struct {' 'type Renderer struct { videoPresent func(bool);'
Add-VideoOverlay "$d/d3d11.go" 'drawn, err := r.drawFrame(s)' 'r.videoPresent=nil; drawn, err := r.drawFrame(s)'
Add-VideoOverlay "$d/video.go" 'surfaceView(img *scene.Image, s *scene.Surface) uintptr {' 'surfaceView(img *scene.Image, s *scene.Surface) (view uintptr) { if img.VideoPresent!=nil {defer func(){if view!=0 {r.videoPresent=img.VideoPresent} else {img.VideoPresent(false)}}()};'
if (!$RetainedViewer) {
 # Keep MyGo's frame latency token, resize and explicit uncapped paths.
 # With a busy GPU, waiting two refreshes after a successful video
 # present can halve the cadence. A high frame-cost estimate can also
 # switch video to sync interval 1 for many subsequent frames.
 $fast='if r.cost.fits() && r.lat.ready() {'
 $video=@'
if r.videoPresent != nil && r.lat.ready() {
    if err := r.present(0); err != nil { return err }
    period := r.cost.refreshPeriod()
    r.awaitDisplay(period/2, period)
    return nil
}
'@
 Add-VideoOverlay "$d/d3d11.go" $fast ($video+[Environment]::NewLine+$fast)
 # A pending frame already waited for its token. Wake the producer
 # normally, without asking DXGI to wait for a further vertical blank.
 $pending='if err := r.present(1); err != nil && r.failed == nil {'
 $resume=@'
if r.videoPresent != nil {
    if err := r.present(0); err != nil && r.failed == nil { r.failed = err }
    r.woke()
    return
}
'@
 Add-VideoOverlay "$d/d3d11.go" $pending ($resume+[Environment]::NewLine+$pending)
}
foreach ($file in 'd3d11.go','uncapped.go') {
 Add-VideoOverlay "$d/$file" 'r.held = r.ctx1 != 0 && uint32(hr) != dxgiStatusOccluded' 'if r.videoPresent!=nil && hr==0 {r.videoPresent(true);r.videoPresent=nil};r.held = r.ctx1 != 0 && uint32(hr) != dxgiStatusOccluded'
}
Add-VideoOverlay "$PSScriptRoot/../internal/mygobridge/video_windows.go" '// Present callback' 'img.VideoPresent = callback'
if ($TestRenderStall) {
 # Stall only the UI consumer, once, on an authorized loopback with
 # diagnostics enabled. Do not inject decoder output or force fallback.
 $window="$PSScriptRoot/../cmd/opengv/session_window.go"
 Add-VideoOverlay $window '"sync"' ('"sync"'+[Environment]::NewLine+'"time"')
 Add-VideoOverlay $window 'var pool bridge.Pool' 'var pool bridge.Pool; var stallOnce sync.Once'
 $hook='pool.OnPresented = next.mark.hook(onSharedPresented, true)'
 $stall='if next.mark != nil { stallOnce.Do(func(){ log.Print("OpenGV test render stall 420 ms"); time.Sleep(420*time.Millisecond) }) }'
 Add-VideoOverlay $window $hook ($stall+[Environment]::NewLine+$hook)
}
$overlay=Join-Path $temp.FullName 'overlay.json'
[IO.File]::WriteAllText($overlay,(@{Replace=$files}|ConvertTo-Json))
# Exercise the patched callback, not just the ordinary no-overlay Go build.
$check=@('github.com/egoist/mygo/opengvbridge')
if ($RetainedViewer) { $check+=$targetPackage }
$buildArgs=@("-modfile=$mod","-overlay=$overlay","-tags=$tags",'-mod=readonly')
go test @buildArgs -count=1 @check
if ($LASTEXITCODE) {throw 'MyGo video bridge verification failed'}
if (!$RetainedViewer) {
 go test "-modfile=$mod" "-overlay=$overlay" "-tags=$tags,opengv_input_test" -mod=readonly -count=1 -run '^Test(SessionPassivePointer|SessionDeactivate|SessionHUD|SessionFullscreenTransitions|SmartMouse)' ./internal/desktopui
 if ($LASTEXITCODE) { throw 'Session pointer invalidation check failed' }
}
go build @buildArgs -trimpath -ldflags $LinkFlags -o $Output $targetPackage
if ($LASTEXITCODE) {throw 'OpenGV build failed'}
} finally {
 $root=[IO.Path]::GetFullPath($env:TEMP).TrimEnd('\','/')
 if ($temp.Parent.FullName.TrimEnd('\','/') -eq $root -and $temp.Name -match '^ogv-overlay-[0-9a-f-]{36}$') {
  Remove-Item -LiteralPath $temp.FullName -Recurse -Force
 }
}
