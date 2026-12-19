// Package chardetgo detects charsets with the Go detectors: saintfish/chardet (a port of ICU 4's CharsetDetector,
// 2023-01-01) and wlynxg/chardet v1.0.5 (a port of Python's chardet). Each gives a charset name; bench/compare
// judges it by the text it decodes the file to.
package chardetgo

import (
	saintfish "github.com/saintfish/chardet"
	wlynxg "github.com/wlynxg/chardet"
)

var text = saintfish.NewTextDetector()

func Saintfish(in any) any {
	b, _ := in.([]byte)
	r, err := text.DetectBest(b)
	if err != nil {
		return ""
	}
	return r.Charset
}

func Wlynxg(in any) any {
	b, _ := in.([]byte)
	return wlynxg.Detect(b).Encoding
}
