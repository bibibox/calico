package web

import "bytes"

// LegacyName identifies data written before the rename. New keys use calico.
const LegacyName = "collie"

// The Hub fills in the previous app name when serving index.html, so the
// browser migrates keys left on its origin before the rename.
func migrateBrowserKeys(out []byte) []byte {
	return bytes.Replace(out, []byte(`data-previous-app=""`), []byte(`data-previous-app="`+LegacyName+`"`), 1)
}
