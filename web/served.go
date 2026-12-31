package web

import (
	"crypto/sha256"
	"io/fs"
	"log"
	"strings"
	"sync"

	"github.com/evanw/esbuild/pkg/api"
)

// minified holds each script once minified, by the hash of what it was: func() []byte, which does it on the first call.
var minified sync.Map

// ReadServed reads a file as pages get it: the page's own scripts minified, anything else as fsys has it. BundleFS does
// not do that itself: what checks the bundles as source reads them there, by the names they have.
func ReadServed(fsys fs.FS, name string) ([]byte, error) {
	src, err := fs.ReadFile(fsys, name)
	if err != nil || !Minifies(name) {
		return src, err
	}
	once, _ := minified.LoadOrStore(sha256.Sum256(src), sync.OnceValue(func() []byte {
		out, err := minifyJS(src)
		if err != "" {
			log.Printf("minify %s: %s; served as it is", name, err)
			return src
		}
		return out
	}))
	return once.(func() []byte)(), nil
}

// Minifies reports whether ReadServed changes name. The vendor files are minified as they come.
func Minifies(name string) bool {
	return strings.HasSuffix(name, ".js") && !strings.HasPrefix(name, "vendor/")
}

func minifyJS(src []byte) (out []byte, problem string) {
	r := api.Transform(string(src), api.TransformOptions{
		Loader: api.LoaderJS, Target: api.ESNext, Charset: api.CharsetUTF8, LegalComments: api.LegalCommentsNone,
		MinifyWhitespace: true, MinifyIdentifiers: true, MinifySyntax: true,
	})
	if len(r.Errors) > 0 {
		return nil, r.Errors[0].Text
	}
	return r.Code, ""
}
