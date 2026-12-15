# Build against a pinned MyGo version without changing the module cache.
param([string]$Output, [string]$LinkFlags='-H windowsgui', [switch]$RetainedViewer)
$ErrorActionPreference='Stop'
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
$d=Join-Path $module 'internal/gpu/d3d11'
Add-VideoOverlay "$module/internal/scene/scene.go" 'type Image struct {' 'type Image struct { VideoPresent func(bool);'
Add-VideoOverlay "$d/d3d11.go" 'type Renderer struct {' 'type Renderer struct { videoPresent func(bool);'
Add-VideoOverlay "$d/d3d11.go" 'drawn, err := r.drawFrame(s)' 'r.videoPresent=nil; drawn, err := r.drawFrame(s)'
Add-VideoOverlay "$d/video.go" 'surfaceView(img *scene.Image, s *scene.Surface) uintptr {' 'surfaceView(img *scene.Image, s *scene.Surface) (view uintptr) { if img.VideoPresent!=nil {defer func(){if view!=0 {r.videoPresent=img.VideoPresent} else {img.VideoPresent(false)}}()};'
foreach ($file in 'd3d11.go','uncapped.go') {
 Add-VideoOverlay "$d/$file" 'r.held = r.ctx1 != 0 && uint32(hr) != dxgiStatusOccluded' 'if r.videoPresent!=nil && hr==0 {r.videoPresent(true);r.videoPresent=nil};r.held = r.ctx1 != 0 && uint32(hr) != dxgiStatusOccluded'
}
Add-VideoOverlay "$PSScriptRoot/../internal/mygobridge/video_windows.go" '// Present callback' 'img.VideoPresent = callback'
$overlay=Join-Path $temp.FullName 'overlay.json'
[IO.File]::WriteAllText($overlay,(@{Replace=$files}|ConvertTo-Json))
# Exercise the patched callback, not just the ordinary no-overlay Go build.
$check=@('github.com/egoist/mygo/opengvbridge')
if ($RetainedViewer) { $check+=$targetPackage }
$buildArgs=@("-modfile=$mod","-overlay=$overlay","-tags=$tags",'-mod=readonly')
go test @buildArgs -count=1 @check
if ($LASTEXITCODE) {throw 'MyGo video bridge verification failed'}
go build @buildArgs -trimpath -ldflags $LinkFlags -o $Output $targetPackage
if ($LASTEXITCODE) {throw 'OpenGV build failed'}
} finally {
 $root=[IO.Path]::GetFullPath($env:TEMP).TrimEnd('\','/')
 if ($temp.Parent.FullName.TrimEnd('\','/') -eq $root -and $temp.Name -match '^ogv-overlay-[0-9a-f-]{36}$') {
  Remove-Item -LiteralPath $temp.FullName -Recurse -Force
 }
}
