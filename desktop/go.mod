module github.com/jose00735/koriot/desktop

go 1.24

require (
	github.com/jchv/go-webview2 v0.0.0-20260205173254-56598839c808
	github.com/jose00735/koriot/core v0.0.0
	github.com/jose00735/koriot/lab v0.0.0
	github.com/jose00735/koriot/plugins v0.0.0
)

require (
	github.com/jchv/go-winloader v0.0.0-20250406163304-c1995be93bd1 // indirect
	golang.org/x/sys v0.0.0-20210218145245-beda7e5e158e // indirect
)

replace (
	github.com/jose00735/koriot/core => ../core
	github.com/jose00735/koriot/lab => ../lab
	github.com/jose00735/koriot/plugins => ../plugins
	// golang.org/x/sys is fetched from its GitHub mirror (same code, same module path).
	golang.org/x/sys => github.com/golang/sys v0.30.0
)
