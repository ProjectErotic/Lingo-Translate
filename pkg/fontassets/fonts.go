// Package fontassets embeds the Thai fonts shared by Lingo's deployers.
package fontassets

import _ "embed"

//go:embed assets/IBMPlexSansThai-Light.otf
var ThaiLight []byte

//go:embed assets/IBMPlexSansThai-Medium.otf
var ThaiMedium []byte

// ThaiLightCompact is IBMPlexSansThai-Light with compact line metrics
// (hhea/OS2 ascender 930, descender -345 per 1000 upem instead of 1116/-534).
// GameMaker lays out text widgets from string_height: the stock 1.65em line
// height pushes dialogue choice labels below the text box, while the game's own
// default font is ~1.02em. 930/-345 is the tightest window that still contains
// every Thai glyph (tallest mark 930, deepest vowel -344).
//
//go:embed assets/IBMPlexSansThai-Light.compact.otf
var ThaiLightCompact []byte
