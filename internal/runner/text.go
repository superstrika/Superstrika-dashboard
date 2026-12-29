package runner

import "regexp"

var escapes = regexp.MustCompile("\x1b\\[[0-?]*[ -/]*[@-~]|\x1b\\][^\x07\x1b]*(?:\x07|\x1b\\\\)|\x1b[()][A-Z0-9]|\x1b[=>78DEHM]|[\x00\x07]")

// PlainText removes colours and cursor movements from terminal output.
func PlainText(text []byte) []byte {
	return regexp.MustCompile("\r+\n").ReplaceAll(escapes.ReplaceAll(text, nil), []byte("\n"))
}
