// Module boundary: keep Go package discovery out of the npm dependency tree.
// The frontend has no Go source; embedded assets live in ../internal/webui.
module github.com/php-workx/fuse/web

go 1.25.8
