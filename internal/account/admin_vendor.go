package account

import (
	"embed"
	"io"
	"io/fs"
	"net/http"
	"path"
)

// These patterns deliberately exclude manifests, source maps and directories outside adminassets.
//
//go:embed adminassets/*.min.css adminassets/tabler-icons.svg adminassets/controls/*.svg adminassets/licenses/*.txt
var adminVendorFS embed.FS

func adminVendorAsset(w http.ResponseWriter, r *http.Request) {
	asset := r.PathValue("asset")
	mediaType := map[string]string{".css": "text/css; charset=utf-8", ".svg": "image/svg+xml", ".txt": "text/plain; charset=utf-8"}[path.Ext(asset)]
	if mediaType == "" || !fs.ValidPath(asset) {
		http.NotFound(w, r)
		return
	}
	f, err := adminVendorFS.Open("adminassets/" + asset)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	adminAssetHeaders(w, mediaType)
	_, _ = io.Copy(w, f)
}
