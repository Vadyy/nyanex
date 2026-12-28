//go:build desktopbundle

package main

import _ "embed"

//go:embed desktop.zip
var bundledFiles []byte

func init() { desktopBundle = bundledFiles }
