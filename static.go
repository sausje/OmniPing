package main

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"
)

// contentTypes are the types of the page's files, spelled out because Go
// asks the system for some of them, and Windows can have them wrong.
var contentTypes = map[string]string{
	".html": "text/html; charset=utf-8", ".js": "text/javascript; charset=utf-8", ".css": "text/css; charset=utf-8",
	".svg": "image/svg+xml", ".png": "image/png", ".woff2": "font/woff2", ".webmanifest": "application/manifest+json",
	".txt": "text/plain; charset=utf-8",
}

// pageFile is one of the page's own files, ready to send.
type pageFile struct {
	data, zipped []byte // zipped is nil when compressing doesn't help
	kind, etag   string
}

// pageFiles serves the page that is built into the program. Every file goes
// out compressed, with a tag of its contents: browsers ask whether it
// changed (so an update shows at once) and only download what did.
func pageFiles(files fs.FS) (http.Handler, error) {
	all := map[string]*pageFile{}
	err := fs.WalkDir(files, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(files, name)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(b)
		f := &pageFile{data: b, kind: contentTypes[path.Ext(name)], etag: hex.EncodeToString(sum[:8])}
		if f.kind == "" {
			f.kind = mime.TypeByExtension(path.Ext(name))
		}
		if strings.HasPrefix(f.kind, "text/") || path.Ext(name) == ".svg" || path.Ext(name) == ".webmanifest" {
			var z bytes.Buffer
			w, _ := gzip.NewWriterLevel(&z, gzip.BestCompression)
			w.Write(b)
			w.Close()
			if z.Len() < len(b)*9/10 {
				f.zipped = z.Bytes()
			}
		}
		all["/"+name] = f
		return nil
	})
	if err != nil {
		return nil, err
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := r.URL.Path
		if name == "/" {
			name = "/index.html"
		}
		f := all[name]
		if f == nil {
			http.NotFound(w, r)
			return
		}
		h := w.Header()
		h.Set("Cache-Control", "no-cache")
		h.Set("Content-Type", f.kind)
		data, tag := f.data, f.etag
		if f.zipped != nil {
			h.Set("Vary", "Accept-Encoding")
			if takesGzip(r) {
				h.Set("Content-Encoding", "gzip")
				data, tag = f.zipped, tag+"-gz"
			}
		}
		h.Set("ETag", `"`+tag+`"`)
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
	}), nil
}

func takesGzip(r *http.Request) bool {
	for _, e := range strings.Split(r.Header.Get("Accept-Encoding"), ",") {
		name, q, _ := strings.Cut(strings.TrimSpace(e), ";")
		if name == "gzip" {
			q = strings.ReplaceAll(q, " ", "")
			return q != "q=0" && !strings.HasPrefix(q, "q=0.000")
		}
	}
	return false
}

// securityHeaders are the same for every answer. The page only ever loads
// its own files, so anything else that ends up in it doesn't run. Other
// pages may still show OmniPing in a frame, like a home dashboard does.
func securityHeaders(h http.Header) {
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "same-origin")
	h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; object-src 'none'; base-uri 'none'; form-action 'self'")
}

var gzipWriters = sync.Pool{New: func() any {
	w, _ := gzip.NewWriterLevel(nil, gzip.BestSpeed)
	return w
}}

// zipJSON compresses the big answers of the API: half an hour of samples of
// twenty targets is most of a megabyte, which a phone on a VPN notices.
func zipJSON(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add("Vary", "Accept-Encoding")
		if !takesGzip(r) {
			h(w, r)
			return
		}
		z := gzipWriters.Get().(*gzip.Writer)
		z.Reset(w)
		w.Header().Set("Content-Encoding", "gzip")
		h(zipResponse{w, z}, r)
		z.Close()
		gzipWriters.Put(z)
	}
}

type zipResponse struct {
	http.ResponseWriter
	z *gzip.Writer
}

func (w zipResponse) Write(b []byte) (int, error) { return w.z.Write(b) }
