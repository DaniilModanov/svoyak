// Package web встраивает веб-клиент в бинарник сервера.
package web

import (
	"embed"
	"io/fs"
)

//go:embed static
var files embed.FS

// Static — содержимое папки web/static.
func Static() fs.FS {
	sub, err := fs.Sub(files, "static")
	if err != nil {
		panic(err)
	}
	return sub
}
