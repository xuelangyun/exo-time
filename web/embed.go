package web

import "embed"

// StaticFS 内嵌 Web 可视化看板的全部静态资源文件
//
//go:embed static/*
var StaticFS embed.FS
