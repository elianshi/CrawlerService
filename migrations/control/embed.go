// Package control 嵌入 control schema 迁移文件（golang-migrate 格式
// NNNNNN_<name>.up.sql / .down.sql）。已发布迁移不可修改；新变更追加序号文件。
//
// 由 control-api/cmd/migrate 经 go.work/replace 引用（架构约定 §1.2）。
package control

import "embed"

// FS 是 control/ 目录的嵌入文件系统（含 *.up.sql / *.down.sql）。
//
//go:embed *.sql
var FS embed.FS
