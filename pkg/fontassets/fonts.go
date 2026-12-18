// Package fontassets embeds the Thai fonts shared by Lingo's deployers.
package fontassets

import _ "embed"

//go:embed assets/IBMPlexSansThai-Light.otf
var ThaiLight []byte

//go:embed assets/IBMPlexSansThai-Medium.otf
var ThaiMedium []byte
