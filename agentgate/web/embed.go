// Package web 把打包好的前端（dist 目录）嵌入 Go 二进制，部署时只需要一个文件。
package web

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var dist embed.FS

// Dist 返回前端文件系统，根目录就是 dist/ 的内容。
func Dist() fs.FS {
	sub, err := fs.Sub(dist, "dist")
	if err != nil {
		panic(err)
	}
	return sub
}
