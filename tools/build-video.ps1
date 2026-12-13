# Build against the pinned MyGo version without changing the module cache.
param([string]$Output='OpenGV.exe', [string]$LinkFlags='-H windowsgui')
$ErrorActionPreference='Stop'
go mod download github.com/egoist/mygo
if ($LASTEXITCODE) { throw 'MyGo download failed' }
$module=go list -m -f '{{.Dir}}' github.com/egoist/mygo
if ($LASTEXITCODE) { throw 'MyGo unavailable' }
$temp=New-Item -ItemType Directory -Path (Join-Path $env:TEMP ('ogv-overlay-'+[guid]::NewGuid()))
$copy=Join-Path $temp.FullName 'mygo'
Copy-Item -LiteralPath $module -Destination $copy -Recurse
$module=$copy
$mod=Join-Path $temp.FullName 'video.mod'
Copy-Item go.mod $mod
Copy-Item go.sum (Join-Path $temp.FullName 'video.sum')
go mod edit "-modfile=$mod" "-replace=github.com/egoist/mygo=$copy"
if ($LASTEXITCODE) {throw 'Cannot configure temporary module'}
$files=@{}
function Add-VideoOverlay([string]$file,[string]$before,[string]$after) {
 $source=[IO.Path]::GetFullPath($file)
 $target=Join-Path $temp.FullName ([IO.Path]::GetFileName($file))
 $text=[IO.File]::ReadAllText($(if($files.ContainsKey($source)){$target}else{$source}))
 if (!$text.Contains($before)) {throw "Incompatible renderer in $file"}
 [IO.File]::WriteAllText($target,$text.Replace($before,$after))
 $files[$source]=$target
}
$d=Join-Path $module 'internal/gpu/d3d11'
Add-VideoOverlay "$module/internal/scene/surface.go" 'type Surface struct {' 'type Surface struct { VideoPresent func(bool);'
Add-VideoOverlay "$d/d3d11.go" 'type Renderer struct {' 'type Renderer struct { videoPresent func(bool);'
Add-VideoOverlay "$d/d3d11.go" 'drawn, err := r.drawFrame(s)' 'r.videoPresent=nil; drawn, err := r.drawFrame(s)'
Add-VideoOverlay "$d/video.go" 'surfaceView(img *scene.Image, s *scene.Surface) uintptr {' 'surfaceView(img *scene.Image, s *scene.Surface) (view uintptr) { if s.VideoPresent!=nil {defer func(){if view!=0 {r.videoPresent=s.VideoPresent} else {s.VideoPresent(false)}}()};'
foreach ($file in 'd3d11.go','uncapped.go') {
 Add-VideoOverlay "$d/$file" 'r.held = r.ctx1 != 0 && uint32(hr) != dxgiStatusOccluded' 'if r.videoPresent!=nil && hr==0 {r.videoPresent(true);r.videoPresent=nil};r.held = r.ctx1 != 0 && uint32(hr) != dxgiStatusOccluded'
}
Add-VideoOverlay "$PSScriptRoot/../internal/mygobridge/video_windows.go" '// Present callback' 's.VideoPresent = callback'
$overlay=Join-Path $temp.FullName 'overlay.json'
[IO.File]::WriteAllText($overlay,(@{Replace=$files}|ConvertTo-Json))
go build "-modfile=$mod" "-overlay=$overlay" -trimpath -ldflags $LinkFlags -o $Output ./cmd/opengv
if ($LASTEXITCODE) {throw 'OpenGV build failed'}
