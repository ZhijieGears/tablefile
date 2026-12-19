package main

import (
	"github.com/ZhijieGears/tablefile/bench/adapt/chardetgo"
	"github.com/ZhijieGears/tablefile/bench/adapt/own"
	"github.com/ZhijieGears/tablefile/bench/footprint/measure"
)

func main() { measure.Run("字符集探测", own.PrepareBytes, chardetgo.Wlynxg) }
